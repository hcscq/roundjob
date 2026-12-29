// Package scheduler fires due jobs from every replica.
//
// Anti-double-fire is two independent checks, not a leader election:
//  1. SET lock:trigger:{jobId}:{fireTimeMs} NX EX
//  2. UNIQUE (job_id, trigger_time_ms) in PostgreSQL
//
// The loser of either check skips that fire slot. Missed seconds are not
// replayed (misfire DO_NOTHING).
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/roundjob/roundjob/internal/cronexpr"
	"github.com/roundjob/roundjob/internal/job"
	"github.com/roundjob/roundjob/internal/metrics"
	"github.com/roundjob/roundjob/internal/protocol/xxl"
	"github.com/roundjob/roundjob/internal/router"
	"github.com/roundjob/roundjob/internal/store"
	"github.com/roundjob/roundjob/pkg/plugin"
	"github.com/roundjob/roundjob/pkg/schema"
)

// Executor is the legacy XXL client subset retained for backward-compatible callers/tests.
type Executor interface {
	Beat(ctx context.Context, addr string) error
	Run(ctx context.Context, addr string, p xxl.TriggerParam) (int, string, error)
	Kill(ctx context.Context, addr string, jobID int64) (int, string, error)
	FetchLog(ctx context.Context, addr string, p xxl.LogParam) (xxl.LogResult, error)
}

// Locks is the Redis NX trigger lock.
type Locks interface {
	TryLock(ctx context.Context, jobID, fireTimeMs int64, ttl time.Duration) (bool, error)
}

// ConcurrencyLocker is optionally implemented by Locks to serialize maxConcurrency slot checks.
type ConcurrencyLocker interface {
	AcquireJobConcurrencyLock(ctx context.Context, jobID int64, ttl time.Duration) (token string, acquired bool, err error)
	ReleaseJobConcurrencyLock(ctx context.Context, jobID int64, token string) error
}

// Cursors is Redis INCR for round-robin.
type Cursors interface {
	Incr(ctx context.Context, key string) (int64, error)
}

// Directory lists live auto-registered addresses. They must already exclude expired TTLs.
type Directory interface {
	Addresses(ctx context.Context, app string) ([]string, error)
}

// FireResult is the outcome of one slot.
type FireResult struct {
	Skipped bool
	Reason  string
	Log     store.JobLog
}

// Scheduler is safe to run on every replica.
type Scheduler struct {
	repo       store.Repository
	locks      Locks
	cursors    Cursors
	executors  *plugin.ExecutorRegistry
	metrics    *metrics.Metrics
	log        *slog.Logger
	loc        *time.Location
	lockTTL    time.Duration
	instanceID string
	parallel   int
}

// Options wires a scheduler.
type Options struct {
	Repo       store.Repository
	Locks      Locks
	Cursors    Cursors
	Directory  Directory
	Exec       Executor
	Executors  *plugin.ExecutorRegistry
	Metrics    *metrics.Metrics
	Logger     *slog.Logger
	Location   *time.Location
	LockTTL    time.Duration
	InstanceID string
}

// New constructs a scheduler. Nil logger and metrics are tolerated.
func New(o Options) *Scheduler {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Location == nil {
		o.Location = time.UTC
	}
	if o.LockTTL <= 0 {
		o.LockTTL = 60 * time.Second
	}
	executors := o.Executors
	if executors == nil {
		executors = plugin.NewExecutorRegistry()
	}
	if _, exists := executors.Get("xxl"); !exists && o.Exec != nil {
		_ = executors.Register("xxl", &legacyXXLExecutor{exec: o.Exec, dir: o.Directory})
	}
	return &Scheduler{
		repo: o.Repo, locks: o.Locks, cursors: o.Cursors, executors: executors,
		metrics: o.Metrics, log: o.Logger, loc: o.Location,
		lockTTL: o.LockTTL, instanceID: o.InstanceID, parallel: 64,
	}
}

// Executors returns the underlying ExecutorRegistry.
func (s *Scheduler) Executors() *plugin.ExecutorRegistry {
	return s.executors
}

// Run aligns to the next second and ticks until ctx is cancelled.
// A tick that overruns a second does not backfill; that second is a misfire.
func (s *Scheduler) Run(ctx context.Context) {
	timer := time.NewTimer(time.Until(nextBoundary(time.Now())))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			s.Tick(ctx, time.Now())
			timer.Reset(time.Until(nextBoundary(time.Now())))
		}
	}
}

func nextBoundary(now time.Time) time.Time {
	return now.Truncate(time.Second).Add(time.Second)
}

// SweepLoop marks timed-out executions and interrupted triggers.
func (s *Scheduler) SweepLoop(ctx context.Context) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	s.SweepOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.SweepOnce(ctx)
		}
	}
}

// SweepOnce applies timeout and stale-trigger updates.
func (s *Scheduler) SweepOnce(ctx context.Context) {
	now := time.Now()
	handleN, staleN, err := s.repo.MarkTimeouts(ctx, now, now.Add(-s.lockTTL))
	if err != nil {
		s.log.Error("sweep timeouts", "err", err, "instance", s.instanceID)
		return
	}
	if handleN > 0 || staleN > 0 {
		s.log.Info("sweep timeouts", "handleTimeouts", handleN, "staleTriggers", staleN, "instance", s.instanceID)
	}
}

// Tick fires every enabled job whose cron matches the truncated second.
func (s *Scheduler) Tick(ctx context.Context, now time.Time) {
	start := time.Now()
	defer func() {
		if s.metrics != nil {
			s.metrics.TickDuration.Observe(time.Since(start).Seconds())
		}
	}()
	slot := now.In(s.loc).Truncate(time.Second)
	jobs, err := s.repo.ListEnabledJobs(ctx)
	if err != nil {
		s.log.Error("list enabled jobs", "err", err, "instance", s.instanceID)
		return
	}
	if s.metrics != nil {
		s.metrics.EnabledJobs.Set(float64(len(jobs)))
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, s.parallel)
	for _, j := range jobs {
		expr, err := cronexpr.Parse(j.Cron)
		if err != nil {
			s.log.Error("invalid cron on enabled job", "jobId", j.ID, "err", err)
			continue
		}
		if !expr.Match(slot) {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(job store.Job) {
			defer wg.Done()
			defer func() { <-sem }()
			if _, err := s.Fire(ctx, job, slot, false, nil); err != nil {
				s.log.Error("fire", "jobId", job.ID, "err", err, "instance", s.instanceID)
			}
		}(j)
	}
	wg.Wait()
}

// Trigger loads a job and fires it once, even when it is disabled.
func (s *Scheduler) Trigger(ctx context.Context, jobID int64, paramOverride *string) (FireResult, error) {
	return s.TriggerWithActor(ctx, jobID, paramOverride, "manual")
}

// TriggerWithActor loads a job and fires it once, recording triggeredBy in job_logs.
func (s *Scheduler) TriggerWithActor(ctx context.Context, jobID int64, paramOverride *string, triggeredBy string) (FireResult, error) {
	j, err := s.repo.GetJob(ctx, jobID)
	if err != nil {
		return FireResult{}, err
	}
	if strings.TrimSpace(triggeredBy) == "" {
		triggeredBy = "manual"
	}
	return s.fireWithActor(ctx, j, time.Now().UTC(), true, paramOverride, triggeredBy)
}

// Fire executes one slot.
// manual uses a millisecond timestamp and may nudge it forward on unique conflicts.
// Scheduled fires abort on lock loss or unique conflicts so the slot runs once.
func (s *Scheduler) Fire(ctx context.Context, j store.Job, fireAt time.Time, manual bool, paramOverride *string) (FireResult, error) {
	actor := "scheduler"
	if manual {
		actor = "manual"
	}
	return s.fireWithActor(ctx, j, fireAt, manual, paramOverride, actor)
}

func (s *Scheduler) fireWithActor(ctx context.Context, j store.Job, fireAt time.Time, manual bool, paramOverride *string, triggeredBy string) (FireResult, error) {
	started := time.Now().UTC()
	param := j.ExecutorParam
	if paramOverride != nil {
		param = *paramOverride
	}
	attempts := 1
	if manual {
		attempts = 5
	}
	var lastConflict error
	for n := 0; n < attempts; n++ {
		at := fireAt.UTC()
		if manual && n > 0 {
			at = fireAt.UTC().Add(time.Duration(n) * time.Millisecond)
		}
		res, err := s.fireAt(ctx, j, at, manual, param, triggeredBy, started)
		if manual && errors.Is(err, store.ErrConflict) {
			lastConflict = err
			continue
		}
		return res, err
	}
	s.observe("duplicate", started, false)
	return FireResult{Skipped: true, Reason: "duplicate"}, lastConflict
}

func (s *Scheduler) fireAt(ctx context.Context, j store.Job, fireAt time.Time, manual bool, param, triggeredBy string, started time.Time) (FireResult, error) {
	fireMs := fireAt.UnixMilli()
	if !manual {
		ok, err := s.locks.TryLock(ctx, j.ID, fireMs, s.lockTTL)
		if err != nil {
			return FireResult{}, err
		}
		if !ok {
			s.observe("lock_conflict", started, false)
			s.log.Info("skip fire, lock held", "jobId", j.ID, "fireTimeMs", fireMs, "instance", s.instanceID)
			return FireResult{Skipped: true, Reason: "lock"}, nil
		}
	} else {
		ok, err := s.locks.TryLock(ctx, j.ID, fireMs, s.lockTTL)
		if err != nil {
			return FireResult{}, err
		}
		if !ok {
			return FireResult{}, store.ErrConflict
		}
	}

	pol, err := schema.ParseJobPolicy(j.PolicyJSON)
	if err != nil {
		return FireResult{}, err
	}

	execType := store.EffectiveExecutorType(j.ExecutorType)
	row, concSkipped, err := s.insertLogWithConcurrencyGuard(ctx, j, execType, triggeredBy, param, fireAt, fireMs, pol.MaxConcurrency)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			if manual {
				return FireResult{}, err
			}
			s.observe("duplicate", started, false)
			s.log.Info("skip fire, unique log conflict", "jobId", j.ID, "fireTimeMs", fireMs, "instance", s.instanceID)
			return FireResult{Skipped: true, Reason: "duplicate"}, nil
		}
		return FireResult{}, err
	}
	if concSkipped {
		s.observe("concurrency_limit", started, false)
		return FireResult{Skipped: true, Reason: "concurrency_limit"}, nil
	}

	code, addr, msg, dispErr := s.dispatch(ctx, j, row, param)
	if err := s.repo.UpdateTriggerResult(ctx, row.ID, addr, code, msg); err != nil {
		return FireResult{}, err
	}
	row.ExecutorAddress = addr
	row.TriggerCode = code
	row.TriggerMsg = msg
	result := "success"
	switch {
	case code == xxl.CodeSuccess:
		result = "success"
	case strings.Contains(msg, "no live executor"):
		result = "no_executor"
	default:
		result = "failure"
	}
	s.observe(result, started, true)
	s.log.Info("triggered", "jobId", j.ID, "logId", row.ID, "app", j.AppName, "executorType", execType, "addr", addr, "code", code, "strategy", j.RouteStrategy, "instance", s.instanceID)
	if errors.Is(dispErr, plugin.ErrForbidden) {
		return FireResult{Log: row}, dispErr
	}
	return FireResult{Log: row}, nil
}

func (s *Scheduler) insertLogWithConcurrencyGuard(
	ctx context.Context,
	j store.Job,
	execType, triggeredBy, param string,
	fireAt time.Time,
	fireMs int64,
	maxConcurrency int,
) (store.JobLog, bool, error) {
	if maxConcurrency > 0 {
		if cl, ok := s.locks.(ConcurrencyLocker); ok {
			deadline := time.Now().Add(2 * time.Second)
			var lockTok string
			for {
				var acquired bool
				var err error
				lockTok, acquired, err = cl.AcquireJobConcurrencyLock(ctx, j.ID, 5*time.Second)
				if err != nil {
					return store.JobLog{}, false, err
				}
				if acquired {
					break
				}
				if time.Now().After(deadline) {
					s.log.Info("skip fire, concurrency lock contention", "jobId", j.ID, "maxConcurrency", maxConcurrency, "instance", s.instanceID)
					return store.JobLog{}, true, nil
				}
				select {
				case <-ctx.Done():
					return store.JobLog{}, false, ctx.Err()
				case <-time.After(15 * time.Millisecond):
				}
			}
			defer func() {
				relCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = cl.ReleaseJobConcurrencyLock(relCtx, j.ID, lockTok)
			}()
		}

		active, err := s.repo.CountActiveJobLogs(ctx, j.ID)
		if err != nil {
			return store.JobLog{}, false, err
		}
		if active >= maxConcurrency {
			s.log.Info("skip fire, concurrency limit reached", "jobId", j.ID, "active", active, "maxConcurrency", maxConcurrency, "instance", s.instanceID)
			return store.JobLog{}, true, nil
		}
	}

	row, err := s.repo.InsertLog(ctx, store.JobLog{
		JobID:           j.ID,
		AppName:         j.AppName,
		ExecutorType:    execType,
		TriggeredBy:     triggeredBy,
		ExecutorHandler: j.ExecutorHandler,
		ExecutorParam:   param,
		ExecutorTimeout: j.ExecutorTimeout,
		TriggerTime:     fireAt,
		TriggerTimeMs:   fireMs,
		RouteStrategy:   j.RouteStrategy,
		Attempt:         1,
	})
	return row, false, err
}

func (s *Scheduler) dispatch(ctx context.Context, j store.Job, row store.JobLog, param string) (code int, addr, msg string, dispErr error) {
	execType := store.EffectiveExecutorType(j.ExecutorType)
	ep, ok := s.executors.Get(execType)
	if !ok {
		return xxl.CodeFail, "", fmt.Sprintf("instance=%s strategy=%s\nattempt 1: executor type %q is not registered", s.instanceID, j.RouteStrategy, execType), nil
	}
	tries := 1 + j.FailRetryCount
	var lines []string
	for attempt := 1; attempt <= tries; attempt++ {
		addrs, err := s.addresses(ctx, ep, j, param)
		if err != nil {
			lines = append(lines, fmt.Sprintf("attempt %d: address lookup: %s", attempt, err.Error()))
			if errors.Is(err, plugin.ErrForbidden) {
				code = http.StatusForbidden
				dispErr = err
				break
			}
			code = xxl.CodeFail
			continue
		}
		if len(addrs) == 0 {
			lines = append(lines, fmt.Sprintf("attempt %d: no live executor", attempt))
			code = xxl.CodeFail
			continue
		}
		chosen, detail, err := s.choose(ctx, ep, j, addrs)
		if detail != "" {
			lines = append(lines, strings.TrimSpace(detail))
		}
		if err != nil || chosen == "" {
			if err == nil {
				err = router.ErrNoExecutor
			}
			lines = append(lines, fmt.Sprintf("attempt %d: %s", attempt, err.Error()))
			code = xxl.CodeFail
			continue
		}
		addr = chosen
		res, runErr := ep.Dispatch(ctx, plugin.DispatchRequest{
			JobID:          j.ID,
			LogID:          row.ID,
			AppName:        j.AppName,
			Target:         chosen,
			Handler:        j.ExecutorHandler,
			Params:         param,
			BlockStrategy:  j.BlockStrategy,
			TimeoutSeconds: j.ExecutorTimeout,
			TriggerTimeMs:  row.TriggerTimeMs,
			GlueType:       j.GlueType,
			GlueUpdateMs:   j.UpdatedAt.UnixMilli(),
			PolicyJSON:     j.PolicyJSON,
		})
		if runErr != nil {
			lines = append(lines, fmt.Sprintf("attempt %d: %s %s", attempt, chosen, runErr.Error()))
			if errors.Is(runErr, plugin.ErrForbidden) {
				code = res.Code
				if code == 0 {
					code = http.StatusForbidden
				}
				dispErr = runErr
				break
			}
			code = xxl.CodeFail
			continue
		}
		code = res.Code
		runMsg := res.Message
		if runMsg == "" {
			runMsg = fmt.Sprintf("executor code %d", res.Code)
		}
		lines = append(lines, fmt.Sprintf("attempt %d: %s %s", attempt, chosen, runMsg))
		if res.Code == xxl.CodeSuccess {
			break
		}
	}
	lines = append([]string{fmt.Sprintf("instance=%s strategy=%s", s.instanceID, j.RouteStrategy)}, lines...)
	msg = clip(strings.Join(lines, "\n"), 4000)
	if code == 0 {
		code = xxl.CodeFail
	}
	return code, addr, msg, dispErr
}

func (s *Scheduler) choose(ctx context.Context, ep plugin.ExecutorProvider, j store.Job, addrs []string) (string, string, error) {
	if j.RouteStrategy == job.RouteFailover {
		var b strings.Builder
		for _, addr := range addrs {
			if err := ep.Beat(ctx, addr); err != nil {
				fmt.Fprintf(&b, "%s beat failed: %s\n", addr, err.Error())
				continue
			}
			fmt.Fprintf(&b, "%s beat ok\n", addr)
			return addr, b.String(), nil
		}
		return "", b.String(), fmt.Errorf("no live executor (failover)")
	}
	addr, cursor, err := router.Pick(ctx, s.cursors, j.RouteStrategy, j.AppName, j.ID, addrs)
	if err != nil {
		return "", "", err
	}
	return addr, fmt.Sprintf("cursor=%d address=%s", cursor, addr), nil
}

func (s *Scheduler) addresses(ctx context.Context, ep plugin.ExecutorProvider, j store.Job, param string) ([]string, error) {
	app, err := s.repo.GetApp(ctx, j.AppName)
	if err != nil {
		return nil, err
	}
	targets, err := ep.ResolveTargets(ctx, plugin.TargetRequest{
		AppName:         j.AppName,
		AddressType:     app.AddressType,
		ManualList:      app.AddressList,
		Job:             toJobSnapshot(j),
		EffectiveParams: param,
		PolicyJSON:      j.PolicyJSON,
	})
	if err != nil {
		return nil, err
	}
	addrs := make([]string, 0, len(targets))
	for _, t := range targets {
		if t.Address != "" {
			addrs = append(addrs, t.Address)
		}
	}
	return router.SortAddresses(addrs), nil
}

// ResolveTargets resolves live or manual targets for an app using its configured ExecutorProvider.
func (s *Scheduler) ResolveTargets(ctx context.Context, app store.App) ([]plugin.TargetInstance, error) {
	execType := store.EffectiveExecutorType(app.ExecutorType)
	ep, ok := s.executors.Get(execType)
	if !ok {
		return nil, fmt.Errorf("executor type %q is not registered", execType)
	}
	return ep.ResolveTargets(ctx, plugin.TargetRequest{
		AppName:     app.AppName,
		AddressType: app.AddressType,
		ManualList:  app.AddressList,
	})
}

// ReportExecutionResult records a single execution completion and updates metrics.
func (s *Scheduler) ReportExecutionResult(ctx context.Context, res plugin.ExecutionResult) error {
	when := res.FinishedAt
	if when.IsZero() {
		when = time.Now().UTC()
	}
	if err := s.repo.UpdateHandleResult(ctx, res.LogID, res.HandleCode, clip(res.HandleMsg, 4000), when); err != nil {
		return err
	}
	if s.metrics != nil {
		s.metrics.ObserveCallback(res.HandleCode)
	}
	return nil
}

// OnCallback records executor handle results. Unknown log ids fail the call
// so the executor can retry the batch.
func (s *Scheduler) OnCallback(ctx context.Context, items []xxl.HandleCallback) error {
	var missing []string
	now := time.Now()
	for _, it := range items {
		err := s.repo.UpdateHandleResult(ctx, it.LogID, it.HandleCode, clip(it.HandleMsg, 4000), now)
		if errors.Is(err, store.ErrNotFound) {
			missing = append(missing, fmt.Sprintf("%d", it.LogID))
			continue
		}
		if err != nil {
			return err
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("log item not found: %s", strings.Join(missing, ","))
	}
	return nil
}

// Kill forwards kill to the ExecutorProvider that ran the log.
func (s *Scheduler) Kill(ctx context.Context, logID int64) (int, string, error) {
	row, err := s.repo.GetLog(ctx, logID)
	if err != nil {
		return 0, "", err
	}
	if row.ExecutorAddress == "" {
		return xxl.CodeFail, "log has no executor address", nil
	}
	ep, ok := s.executorForLog(ctx, row)
	if !ok {
		return xxl.CodeFail, fmt.Sprintf("executor type %q is not registered", store.EffectiveExecutorType(row.ExecutorType)), nil
	}
	res, err := ep.Kill(ctx, plugin.KillRequest{
		LogID:   row.ID,
		JobID:   row.JobID,
		AppName: row.AppName,
		Target:  row.ExecutorAddress,
	})
	if err != nil {
		return 0, "", err
	}
	return res.Code, res.Message, nil
}

// FetchLog fetches execution logs using the registered ExecutorProvider.
func (s *Scheduler) FetchLog(ctx context.Context, logID int64, fromLineNum int) (plugin.LogChunk, error) {
	row, err := s.repo.GetLog(ctx, logID)
	if err != nil {
		return plugin.LogChunk{}, err
	}
	if row.ExecutorAddress == "" {
		return plugin.LogChunk{}, fmt.Errorf("log has no executor address")
	}
	if fromLineNum <= 0 {
		fromLineNum = 1
	}
	ep, ok := s.executorForLog(ctx, row)
	if !ok {
		return plugin.LogChunk{}, fmt.Errorf("executor type %q is not registered", store.EffectiveExecutorType(row.ExecutorType))
	}
	return ep.FetchLog(ctx, plugin.LogRequest{
		JobID:         row.JobID,
		LogID:         row.ID,
		AppName:       row.AppName,
		Target:        row.ExecutorAddress,
		TriggerTimeMs: row.TriggerTimeMs,
		FromLineNum:   fromLineNum,
	})
}

// ErrLogStreamUnsupported is returned when an ExecutorProvider does not implement LogStreamProvider.
var ErrLogStreamUnsupported = errors.New("executor does not support log streaming")

// StreamLog streams execution log events for executors implementing LogStreamProvider.
func (s *Scheduler) StreamLog(ctx context.Context, logID int64, fromLineNum int) (<-chan plugin.LogEvent, error) {
	row, err := s.repo.GetLog(ctx, logID)
	if err != nil {
		return nil, err
	}
	if fromLineNum <= 0 {
		fromLineNum = 1
	}
	ep, ok := s.executorForLog(ctx, row)
	if !ok {
		return nil, fmt.Errorf("executor type %q is not registered", store.EffectiveExecutorType(row.ExecutorType))
	}
	sp, ok := ep.(plugin.LogStreamProvider)
	if !ok {
		return nil, ErrLogStreamUnsupported
	}
	terminal := row.HandleCode != 0 || (row.TriggerCode != 0 && row.TriggerCode != 200)
	if row.ExecutorAddress == "" {
		if !terminal {
			return nil, fmt.Errorf("log has no executor address")
		}
		ch := make(chan plugin.LogEvent, 1)
		status := "failed"
		if row.HandleCode == 200 {
			status = "success"
		}
		errMsg := row.HandleMsg
		if errMsg == "" {
			errMsg = row.TriggerMsg
		}
		if status == "success" {
			errMsg = ""
		}
		ch <- plugin.LogEvent{Done: true, Status: status, Error: errMsg}
		close(ch)
		return ch, nil
	}
	return sp.StreamLog(ctx, plugin.LogRequest{
		JobID:         row.JobID,
		LogID:         row.ID,
		AppName:       row.AppName,
		Target:        row.ExecutorAddress,
		TriggerTimeMs: row.TriggerTimeMs,
		FromLineNum:   fromLineNum,
		Terminal:      terminal,
		HandleCode:    row.HandleCode,
		HandleMsg:     row.HandleMsg,
		TriggerCode:   row.TriggerCode,
		TriggerMsg:    row.TriggerMsg,
	})
}

// ExecutorLog proxies /log. fromLineNum is the executor's cursor.
func (s *Scheduler) ExecutorLog(ctx context.Context, logID int64, fromLineNum int) (xxl.LogResult, error) {
	chunk, err := s.FetchLog(ctx, logID, fromLineNum)
	if err != nil {
		return xxl.LogResult{}, err
	}
	return xxl.LogResult{
		FromLineNum: chunk.FromLineNum,
		ToLineNum:   chunk.ToLineNum,
		LogContent:  chunk.LogContent,
		IsEnd:       chunk.IsEnd,
	}, nil
}

func (s *Scheduler) executorForLog(ctx context.Context, row store.JobLog) (plugin.ExecutorProvider, bool) {
	execType := strings.TrimSpace(row.ExecutorType)
	if execType == "" && row.JobID > 0 {
		if j, err := s.repo.GetJob(ctx, row.JobID); err == nil {
			execType = j.ExecutorType
		}
	}
	return s.executors.Get(store.EffectiveExecutorType(execType))
}

func toJobSnapshot(j store.Job) *plugin.JobSnapshot {
	return &plugin.JobSnapshot{
		ID:              j.ID,
		AppName:         j.AppName,
		ExecutorType:    store.EffectiveExecutorType(j.ExecutorType),
		JobDesc:         j.JobDesc,
		Cron:            j.Cron,
		RouteStrategy:   j.RouteStrategy,
		BlockStrategy:   j.BlockStrategy,
		ExecutorHandler: j.ExecutorHandler,
		ExecutorParam:   j.ExecutorParam,
		ExecutorTimeout: j.ExecutorTimeout,
		FailRetryCount:  j.FailRetryCount,
		GlueType:        j.GlueType,
		MisfireStrategy: j.MisfireStrategy,
		PolicyJSON:      j.PolicyJSON,
		Enabled:         j.Enabled,
		UpdatedAt:       j.UpdatedAt,
	}
}

type legacyXXLExecutor struct {
	exec Executor
	dir  Directory
}

func (l *legacyXXLExecutor) ExecutorType() string { return "xxl" }

func (l *legacyXXLExecutor) ResolveTargets(ctx context.Context, req plugin.TargetRequest) ([]plugin.TargetInstance, error) {
	if req.AddressType == job.AddressManual {
		addrs := router.SortAddresses(job.ManualAddresses(req.ManualList))
		out := make([]plugin.TargetInstance, 0, len(addrs))
		for _, addr := range addrs {
			out = append(out, plugin.TargetInstance{Address: addr, TTLSeconds: -1, Static: true})
		}
		return out, nil
	}
	if l.dir == nil {
		return nil, nil
	}
	addrs, err := l.dir.Addresses(ctx, req.AppName)
	if err != nil {
		return nil, err
	}
	out := make([]plugin.TargetInstance, 0, len(addrs))
	for _, addr := range addrs {
		out = append(out, plugin.TargetInstance{Address: addr})
	}
	return out, nil
}

func (l *legacyXXLExecutor) Beat(ctx context.Context, target string) error {
	return l.exec.Beat(ctx, target)
}

func (l *legacyXXLExecutor) Dispatch(ctx context.Context, req plugin.DispatchRequest) (plugin.DispatchResult, error) {
	code, msg, err := l.exec.Run(ctx, req.Target, xxl.TriggerParam{
		JobID:                 req.JobID,
		ExecutorHandler:       req.Handler,
		ExecutorParams:        req.Params,
		ExecutorBlockStrategy: req.BlockStrategy,
		ExecutorTimeout:       req.TimeoutSeconds,
		LogID:                 req.LogID,
		LogDateTime:           req.TriggerTimeMs,
		GlueType:              req.GlueType,
		GlueSource:            "",
		GlueUpdatetime:        req.GlueUpdateMs,
		BroadcastIndex:        0,
		BroadcastTotal:        1,
	})
	return plugin.DispatchResult{Code: code, Message: msg}, err
}

func (l *legacyXXLExecutor) Kill(ctx context.Context, req plugin.KillRequest) (plugin.KillResult, error) {
	code, msg, err := l.exec.Kill(ctx, req.Target, req.JobID)
	return plugin.KillResult{Code: code, Message: msg}, err
}

func (l *legacyXXLExecutor) FetchLog(ctx context.Context, req plugin.LogRequest) (plugin.LogChunk, error) {
	res, err := l.exec.FetchLog(ctx, req.Target, xxl.LogParam{
		LogDateTim:  req.TriggerTimeMs,
		LogID:       req.LogID,
		FromLineNum: req.FromLineNum,
	})
	if err != nil {
		return plugin.LogChunk{}, err
	}
	return plugin.LogChunk{
		FromLineNum: res.FromLineNum,
		ToLineNum:   res.ToLineNum,
		LogContent:  res.LogContent,
		IsEnd:       res.IsEnd,
	}, nil
}

func (s *Scheduler) observe(result string, started time.Time, timed bool) {
	if s.metrics == nil {
		return
	}
	s.metrics.ObserveTrigger(result)
	if timed {
		s.metrics.TriggerDuration.Observe(time.Since(started).Seconds())
	}
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
