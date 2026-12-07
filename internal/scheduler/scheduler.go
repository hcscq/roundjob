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
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/roundjob/roundjob/internal/cronexpr"
	"github.com/roundjob/roundjob/internal/job"
	"github.com/roundjob/roundjob/internal/metrics"
	"github.com/roundjob/roundjob/internal/protocol/xxl"
	"github.com/roundjob/roundjob/internal/router"
	"github.com/roundjob/roundjob/internal/store"
)

// Executor is the subset of the XXL client the scheduler needs.
// appName is sent as XXL-JOB-APPNAME. xxl-job-core 3.5.0 requires it.
type Executor interface {
	Beat(ctx context.Context, addr, appName string) error
	// IdleBeat reports whether jobID is idle on addr. Code 200 means idle.
	// BUSYOVER uses it. It is not an instance-wide load signal.
	IdleBeat(ctx context.Context, addr, appName string, jobID int64) (int, string, error)
	Run(ctx context.Context, addr, appName string, p xxl.TriggerParam) (int, string, error)
	Kill(ctx context.Context, addr, appName string, jobID int64) (int, string, error)
	FetchLog(ctx context.Context, addr, appName string, p xxl.LogParam) (xxl.LogResult, error)
}

// Locks is the Redis NX trigger lock.
type Locks interface {
	TryLock(ctx context.Context, jobID, fireTimeMs int64, ttl time.Duration) (bool, error)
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
	directory  Directory
	exec       Executor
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
	return &Scheduler{
		repo: o.Repo, locks: o.Locks, cursors: o.Cursors, directory: o.Directory,
		exec: o.Exec, metrics: o.Metrics, log: o.Logger, loc: o.Location,
		lockTTL: o.LockTTL, instanceID: o.InstanceID, parallel: 64,
	}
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
	j, err := s.repo.GetJob(ctx, jobID)
	if err != nil {
		return FireResult{}, err
	}
	return s.Fire(ctx, j, time.Now(), true, paramOverride)
}

// Fire executes one slot.
// manual uses a millisecond timestamp and may nudge it forward on unique conflicts.
// Scheduled fires abort on lock loss or unique conflicts so the slot runs once.
func (s *Scheduler) Fire(ctx context.Context, j store.Job, fireAt time.Time, manual bool, paramOverride *string) (FireResult, error) {
	started := time.Now()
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
		at := fireAt
		if manual && n > 0 {
			at = fireAt.Add(time.Duration(n) * time.Millisecond)
		}
		res, err := s.fireAt(ctx, j, at, manual, param, started)
		if manual && errors.Is(err, store.ErrConflict) {
			lastConflict = err
			continue
		}
		return res, err
	}
	s.observe("duplicate", started, false)
	return FireResult{Skipped: true, Reason: "duplicate"}, lastConflict
}

func (s *Scheduler) fireAt(ctx context.Context, j store.Job, fireAt time.Time, manual bool, param string, started time.Time) (FireResult, error) {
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

	row, err := s.repo.InsertLog(ctx, store.JobLog{
		JobID:           j.ID,
		AppName:         j.AppName,
		ExecutorHandler: j.ExecutorHandler,
		ExecutorParam:   param,
		ExecutorTimeout: j.ExecutorTimeout,
		TriggerTime:     fireAt,
		TriggerTimeMs:   fireMs,
		RouteStrategy:   j.RouteStrategy,
		Attempt:         1,
	})
	if errors.Is(err, store.ErrConflict) {
		if manual {
			return FireResult{}, err
		}
		s.observe("duplicate", started, false)
		s.log.Info("skip fire, unique log conflict", "jobId", j.ID, "fireTimeMs", fireMs, "instance", s.instanceID)
		return FireResult{Skipped: true, Reason: "duplicate"}, nil
	}
	if err != nil {
		return FireResult{}, err
	}

	code, addr, msg := s.dispatch(ctx, j, row, param)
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
	s.log.Info("triggered", "jobId", j.ID, "logId", row.ID, "app", j.AppName, "addr", addr, "code", code, "strategy", j.RouteStrategy, "instance", s.instanceID)
	return FireResult{Log: row}, nil
}

func (s *Scheduler) dispatch(ctx context.Context, j store.Job, row store.JobLog, param string) (code int, addr, msg string) {
	tries := 1 + j.FailRetryCount
	var lines []string
	for attempt := 1; attempt <= tries; attempt++ {
		addrs, err := s.addresses(ctx, j.AppName)
		if err != nil {
			lines = append(lines, fmt.Sprintf("attempt %d: address lookup: %s", attempt, err.Error()))
			code = xxl.CodeFail
			continue
		}
		if len(addrs) == 0 {
			lines = append(lines, fmt.Sprintf("attempt %d: no live executor", attempt))
			code = xxl.CodeFail
			continue
		}
		chosen, detail, err := s.choose(ctx, j, addrs)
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
		runCode, runMsg, runErr := s.exec.Run(ctx, chosen, j.AppName, xxl.TriggerParam{
			JobID:                 j.ID,
			ExecutorHandler:       j.ExecutorHandler,
			ExecutorParams:        param,
			ExecutorBlockStrategy: j.BlockStrategy,
			ExecutorTimeout:       j.ExecutorTimeout,
			LogID:                 row.ID,
			LogDateTime:           row.TriggerTimeMs,
			GlueType:              j.GlueType,
			GlueSource:            "",
			GlueUpdatetime:        j.UpdatedAt.UnixMilli(),
			BroadcastIndex:        0,
			BroadcastTotal:        1,
		})
		if runErr != nil {
			lines = append(lines, fmt.Sprintf("attempt %d: %s %s", attempt, chosen, runErr.Error()))
			code = xxl.CodeFail
			continue
		}
		code = runCode
		if runMsg == "" {
			runMsg = fmt.Sprintf("executor code %d", runCode)
		}
		lines = append(lines, fmt.Sprintf("attempt %d: %s %s", attempt, chosen, runMsg))
		if runCode == xxl.CodeSuccess {
			break
		}
	}
	lines = append([]string{fmt.Sprintf("instance=%s strategy=%s", s.instanceID, j.RouteStrategy)}, lines...)
	msg = clip(strings.Join(lines, "\n"), 4000)
	if code == 0 {
		code = xxl.CodeFail
	}
	return code, addr, msg
}

func (s *Scheduler) choose(ctx context.Context, j store.Job, addrs []string) (string, string, error) {
	switch j.RouteStrategy {
	case job.RouteFailover:
		return s.chooseFailover(ctx, j, addrs)
	case job.RouteBusyover:
		return s.chooseBusyover(ctx, j, addrs)
	default:
		addr, cursor, err := router.Pick(ctx, s.cursors, j.RouteStrategy, j.AppName, j.ID, addrs)
		if err != nil {
			return "", "", err
		}
		return addr, fmt.Sprintf("cursor=%d address=%s", cursor, addr), nil
	}
}

func (s *Scheduler) chooseFailover(ctx context.Context, j store.Job, addrs []string) (string, string, error) {
	var b strings.Builder
	for _, addr := range addrs {
		if err := s.exec.Beat(ctx, addr, j.AppName); err != nil {
			fmt.Fprintf(&b, "%s beat failed: %s\n", addr, err.Error())
			continue
		}
		fmt.Fprintf(&b, "%s beat ok\n", addr)
		return addr, b.String(), nil
	}
	return "", b.String(), fmt.Errorf("no live executor (failover)")
}

func (s *Scheduler) chooseBusyover(ctx context.Context, j store.Job, addrs []string) (string, string, error) {
	return router.Busyover(ctx, addrs, func(addr string) router.IdleProbe {
		code, msg, err := s.exec.IdleBeat(ctx, addr, j.AppName, j.ID)
		if err != nil {
			return router.IdleProbe{Err: err}
		}
		if code == xxl.CodeSuccess {
			if msg == "" {
				msg = "ok"
			}
			return router.IdleProbe{Idle: true, Answered: true, Note: msg}
		}
		if msg == "" {
			msg = fmt.Sprintf("code %d", code)
		}
		return router.IdleProbe{Answered: true, Note: msg}
	})
}

func (s *Scheduler) addresses(ctx context.Context, appName string) ([]string, error) {
	app, err := s.repo.GetApp(ctx, appName)
	if err != nil {
		return nil, err
	}
	if app.AddressType == job.AddressManual {
		return router.SortAddresses(job.ManualAddresses(app.AddressList)), nil
	}
	return s.directory.Addresses(ctx, appName)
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

// Kill forwards /kill to the address that ran the log.
func (s *Scheduler) Kill(ctx context.Context, logID int64) (int, string, error) {
	row, err := s.repo.GetLog(ctx, logID)
	if err != nil {
		return 0, "", err
	}
	if row.ExecutorAddress == "" {
		return xxl.CodeFail, "log has no executor address", nil
	}
	return s.exec.Kill(ctx, row.ExecutorAddress, row.AppName, row.JobID)
}

// ExecutorLog proxies /log. fromLineNum is the executor's cursor.
func (s *Scheduler) ExecutorLog(ctx context.Context, logID int64, fromLineNum int) (xxl.LogResult, error) {
	row, err := s.repo.GetLog(ctx, logID)
	if err != nil {
		return xxl.LogResult{}, err
	}
	if row.ExecutorAddress == "" {
		return xxl.LogResult{}, fmt.Errorf("log has no executor address")
	}
	if fromLineNum <= 0 {
		fromLineNum = 1
	}
	return s.exec.FetchLog(ctx, row.ExecutorAddress, row.AppName, xxl.LogParam{
		LogDateTim:  row.TriggerTimeMs,
		LogDateTime: row.TriggerTimeMs,
		LogID:       row.ID,
		FromLineNum: fromLineNum,
	})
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

// clip shortens s to at most n bytes without splitting a UTF-8 sequence.
// PostgreSQL TEXT rejects invalid UTF-8, which would fail the log write and
// make an executor retry the callback forever.
func clip(s string, n int) string {
	if n <= 0 || s == "" {
		return ""
	}
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.ValidString(s[:n]) {
		n--
	}
	return s[:n]
}
