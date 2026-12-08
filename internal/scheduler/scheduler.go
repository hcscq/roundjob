// Package scheduler fires due jobs from every replica.
//
// Anti-double-fire is two independent checks, not a leader election:
//  1. SET lock:trigger:{jobId}:{fireTimeMs} NX EX
//  2. UNIQUE (job_id, trigger_time_ms) in PostgreSQL
//
// The loser of either check skips that fire slot. Missed seconds are not
// replayed (misfire DO_NOTHING).
//
// Run queues due fires and returns to the next second without waiting for
// executor HTTP. Tick still waits, so tests and manual inspection see a
// finished slot. Shutdown stops new fires and Drain waits for the queue.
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

	"github.com/roundjob/roundjob/internal/alert"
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
	// Run posts a trigger. path is the per-app trigger path; empty uses the client default.
	Run(ctx context.Context, addr, appName, path string, p xxl.TriggerParam) (int, string, error)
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
	repo         store.Repository
	locks        Locks
	cursors      Cursors
	directory    Directory
	exec         Executor
	alerts       Alerter
	metrics      *metrics.Metrics
	log          *slog.Logger
	loc          *time.Location
	lockTTL      time.Duration
	instanceID   string
	logRetention time.Duration

	tasks      chan fireTask
	inflight   sync.WaitGroup
	gate       sync.Mutex
	accepting  bool
	fireCtx    context.Context
	fireCancel context.CancelFunc

	cronMu     sync.Mutex
	cronCache  map[int64]cronEntry
	cronParses int
}

type fireTask struct {
	job  store.Job
	slot time.Time
}

type cronEntry struct {
	cron    string
	updated time.Time
	expr    *cronexpr.Expression
	err     error
}

const (
	defaultParallel = 64
	defaultQueue    = 512
)

var (
	errSchedulerStopped   = errors.New("scheduler is shutting down")
	errSchedulerSaturated = errors.New("scheduler fire queue is full")
)

// Options wires a scheduler.
type Options struct {
	Repo         store.Repository
	Locks        Locks
	Cursors      Cursors
	Directory    Directory
	Exec         Executor
	Alerts       Alerter
	Metrics      *metrics.Metrics
	Logger       *slog.Logger
	Location     *time.Location
	LockTTL      time.Duration
	InstanceID   string
	LogRetention time.Duration
	// Parallel is the number of fire workers. Queue is the buffered backlog.
	// Zero uses the defaults (64 workers, 512 queued fires).
	Parallel int
	Queue    int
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
	if o.Parallel <= 0 {
		o.Parallel = defaultParallel
	}
	if o.Queue <= 0 {
		o.Queue = defaultQueue
	}
	fireCtx, fireCancel := context.WithCancel(context.Background())
	s := &Scheduler{
		repo: o.Repo, locks: o.Locks, cursors: o.Cursors, directory: o.Directory,
		exec: o.Exec, alerts: o.Alerts, metrics: o.Metrics, log: o.Logger, loc: o.Location,
		lockTTL: o.LockTTL, instanceID: o.InstanceID, logRetention: o.LogRetention,
		tasks: make(chan fireTask, o.Queue), accepting: true,
		fireCtx: fireCtx, fireCancel: fireCancel,
		cronCache: map[int64]cronEntry{},
	}
	for i := 0; i < o.Parallel; i++ {
		go s.worker()
	}
	return s
}

func (s *Scheduler) worker() {
	for task := range s.tasks {
		s.runTask(task)
	}
}

func (s *Scheduler) runTask(task fireTask) {
	defer s.inflight.Done()
	if s.fireCtx.Err() != nil {
		return
	}
	if _, err := s.Fire(s.fireCtx, task.job, task.slot, false, nil); err != nil {
		s.log.Error("fire", "jobId", task.job.ID, "err", err)
	}
}

// Run aligns to the next second and queues due fires until ctx is cancelled.
// It does not wait for those fires. A second that is still queued when the
// next boundary arrives stays in flight. Missed seconds are not backfilled.
func (s *Scheduler) Run(ctx context.Context) {
	timer := time.NewTimer(time.Until(nextBoundary(time.Now())))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			s.schedule(ctx, time.Now(), false)
			timer.Reset(time.Until(nextBoundary(time.Now())))
		}
	}
}

// Drain stops new fires and waits for work already queued.
// When ctx ends first, in-flight Fire calls are cancelled and Drain returns ctx.Err().
func (s *Scheduler) Drain(ctx context.Context) error {
	s.gate.Lock()
	s.accepting = false
	s.gate.Unlock()
	done := make(chan struct{})
	go func() {
		s.inflight.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		s.fireCancel()
		return ctx.Err()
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
	timedOut, stale, err := s.repo.MarkTimeouts(ctx, now, now.Add(-s.lockTTL))
	if err != nil {
		s.log.Error("sweep timeouts", "err", err)
		return
	}
	if len(timedOut) > 0 || len(stale) > 0 {
		s.log.Info("sweep timeouts", "handleTimeouts", len(timedOut), "staleTriggers", len(stale))
	}
	for _, row := range timedOut {
		s.notifyLog(ctx, row, 502, row.HandleMsg)
	}
	for _, row := range stale {
		code := row.TriggerCode
		if code == 0 {
			code = xxl.CodeFail
		}
		s.notifyLog(ctx, row, code, row.TriggerMsg)
	}
	if s.logRetention > 0 {
		n, err := s.repo.PurgeLogs(ctx, now.Add(-s.logRetention))
		if err != nil {
			s.log.Error("purge logs", "err", err)
			return
		}
		if n > 0 {
			s.log.Info("purge logs", "deleted", n, "retention", s.logRetention.String())
		}
	}
}

// Tick fires every enabled job whose cron matches the truncated second.
// It waits until those fires finish. Run uses schedule directly and does not wait.
func (s *Scheduler) Tick(ctx context.Context, now time.Time) {
	s.schedule(ctx, now, true)
}

// schedule selects due jobs and queues them. wait blocks until the queue drains
// the fires this call added, which also includes any fires already in flight.
func (s *Scheduler) schedule(ctx context.Context, now time.Time, wait bool) {
	start := time.Now()
	slot := now.In(s.loc).Truncate(time.Second)
	jobs, err := s.repo.ListEnabledJobs(ctx)
	if err != nil {
		s.log.Error("list enabled jobs", "err", err)
	} else {
		if s.metrics != nil {
			s.metrics.EnabledJobs.Set(float64(len(jobs)))
		}
		seen := make(map[int64]struct{}, len(jobs))
		for _, j := range jobs {
			seen[j.ID] = struct{}{}
			expr, err := s.cachedExpr(j)
			if err != nil {
				s.log.Error("invalid cron on enabled job", "jobId", j.ID, "err", err)
				continue
			}
			if !expr.Match(slot) {
				continue
			}
			if err := s.enqueue(ctx, j, slot); err != nil {
				if errors.Is(err, errSchedulerSaturated) {
					s.log.Warn("fire queue full", "jobId", j.ID)
					if s.metrics != nil {
						s.metrics.ObserveTrigger("shed")
					}
				}
				if errors.Is(err, errSchedulerStopped) || ctx.Err() != nil {
					break
				}
			}
		}
		s.pruneCron(seen)
	}
	if s.metrics != nil {
		s.metrics.TickDuration.Observe(time.Since(start).Seconds())
	}
	if wait {
		s.inflight.Wait()
	}
}

func (s *Scheduler) enqueue(ctx context.Context, j store.Job, slot time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.gate.Lock()
	if !s.accepting {
		s.gate.Unlock()
		return errSchedulerStopped
	}
	s.inflight.Add(1)
	s.gate.Unlock()
	select {
	case s.tasks <- fireTask{job: j, slot: slot}:
		return nil
	default:
		s.inflight.Done()
		return errSchedulerSaturated
	}
}

func (s *Scheduler) cachedExpr(j store.Job) (*cronexpr.Expression, error) {
	s.cronMu.Lock()
	defer s.cronMu.Unlock()
	if e, ok := s.cronCache[j.ID]; ok && e.cron == j.Cron && e.updated.Equal(j.UpdatedAt) {
		return e.expr, e.err
	}
	expr, err := cronexpr.Parse(j.Cron)
	s.cronCache[j.ID] = cronEntry{cron: j.Cron, updated: j.UpdatedAt, expr: expr, err: err}
	s.cronParses++
	return expr, err
}

func (s *Scheduler) pruneCron(live map[int64]struct{}) {
	s.cronMu.Lock()
	defer s.cronMu.Unlock()
	for id := range s.cronCache {
		if _, ok := live[id]; !ok {
			delete(s.cronCache, id)
		}
	}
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
			s.log.Info("skip fire, lock held", "jobId", j.ID, "fireTimeMs", fireMs)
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
		s.log.Info("skip fire, unique log conflict", "jobId", j.ID, "fireTimeMs", fireMs)
		return FireResult{Skipped: true, Reason: "duplicate"}, nil
	}
	if err != nil {
		return FireResult{}, err
	}

	code, addr, msg, attempt := s.dispatch(ctx, j, row, param)
	if err := s.repo.UpdateTriggerResult(ctx, row.ID, addr, code, msg, attempt); err != nil {
		return FireResult{}, err
	}
	row.ExecutorAddress = addr
	row.TriggerCode = code
	row.TriggerMsg = msg
	row.Attempt = attempt
	if code != xxl.CodeSuccess {
		s.notifyJob(j, row.ID, code, msg)
	}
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
	s.log.Info("triggered", "jobId", j.ID, "logId", row.ID, "app", j.AppName, "addr", addr, "code", code, "strategy", j.RouteStrategy)
	return FireResult{Log: row}, nil
}

func (s *Scheduler) dispatch(ctx context.Context, j store.Job, row store.JobLog, param string) (code int, addr, msg string, used int) {
	tries := 1 + j.FailRetryCount
	var lines []string
	app, appErr := s.repo.GetApp(ctx, j.AppName)
	path := ""
	if appErr == nil {
		path = app.TriggerPath
	}
	// Addresses that failed a probe or a trigger POST are not contacted again
	// on a later attempt. A busy idleBeat answer is not a failure: the job may
	// be idle on the next attempt.
	failed := map[string]struct{}{}
	used = 1
	for attempt := 1; attempt <= tries; attempt++ {
		used = attempt
		var addrs []string
		var err error
		if appErr != nil {
			err = appErr
		} else {
			addrs, err = s.addressesOf(ctx, app)
		}
		if err != nil {
			lines = append(lines, fmt.Sprintf("attempt %d: address lookup: %s", attempt, err.Error()))
			code = xxl.CodeFail
			continue
		}
		addrs = withoutFailed(addrs, failed)
		if len(addrs) == 0 {
			lines = append(lines, fmt.Sprintf("attempt %d: no live executor", attempt))
			code = xxl.CodeFail
			continue
		}
		chosen, detail, dead, err := s.choose(ctx, j, addrs)
		for _, deadAddr := range dead {
			failed[deadAddr] = struct{}{}
		}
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
		runCode, runMsg, runErr := s.exec.Run(ctx, chosen, j.AppName, path, xxl.TriggerParam{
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
		if runErr != nil || runCode != xxl.CodeSuccess {
			failed[chosen] = struct{}{}
		}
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
	if used < 1 {
		used = 1
	}
	return code, addr, msg, used
}

func (s *Scheduler) choose(ctx context.Context, j store.Job, addrs []string) (string, string, []string, error) {
	switch j.RouteStrategy {
	case job.RouteFailover:
		return s.chooseFailover(ctx, j, addrs)
	case job.RouteBusyover:
		return s.chooseBusyover(ctx, j, addrs)
	default:
		addr, cursor, err := router.Pick(ctx, s.cursors, j.RouteStrategy, j.AppName, j.ID, addrs)
		if err != nil {
			return "", "", nil, err
		}
		return addr, fmt.Sprintf("cursor=%d address=%s", cursor, addr), nil, nil
	}
}

func (s *Scheduler) chooseFailover(ctx context.Context, j store.Job, addrs []string) (string, string, []string, error) {
	var b strings.Builder
	var dead []string
	for _, addr := range addrs {
		if err := s.exec.Beat(ctx, addr, j.AppName); err != nil {
			dead = append(dead, addr)
			fmt.Fprintf(&b, "%s beat failed: %s\n", addr, err.Error())
			continue
		}
		fmt.Fprintf(&b, "%s beat ok\n", addr)
		return addr, b.String(), dead, nil
	}
	return "", b.String(), dead, fmt.Errorf("no live executor (failover)")
}

func (s *Scheduler) chooseBusyover(ctx context.Context, j store.Job, addrs []string) (string, string, []string, error) {
	var dead []string
	addr, trace, err := router.Busyover(ctx, addrs, func(addr string) router.IdleProbe {
		code, msg, callErr := s.exec.IdleBeat(ctx, addr, j.AppName, j.ID)
		if callErr != nil {
			dead = append(dead, addr)
			return router.IdleProbe{Err: callErr}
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
	return addr, trace, dead, err
}

func withoutFailed(addrs []string, failed map[string]struct{}) []string {
	if len(failed) == 0 {
		return addrs
	}
	out := make([]string, 0, len(addrs))
	for _, addr := range addrs {
		if _, skip := failed[addr]; skip {
			continue
		}
		out = append(out, addr)
	}
	return out
}

func (s *Scheduler) addressesOf(ctx context.Context, app store.App) ([]string, error) {
	if app.AddressType == job.AddressManual {
		return router.SortAddresses(job.ManualAddresses(app.AddressList)), nil
	}
	return s.directory.Addresses(ctx, app.AppName)
}

// OnCallback records executor handle results. Unknown log ids fail the call
// so the executor can retry the batch. A log that already has a handle code
// is left unchanged. That refusal is xxl.ErrTerminalCallback.
func (s *Scheduler) OnCallback(ctx context.Context, items []xxl.HandleCallback) error {
	var missing []string
	var applied []xxl.HandleCallback
	terminal := false
	now := time.Now()
	for _, it := range items {
		err := s.repo.UpdateHandleResult(ctx, it.LogID, it.HandleCode, clip(it.HandleMsg, 4000), now)
		if errors.Is(err, store.ErrNotFound) {
			missing = append(missing, fmt.Sprintf("%d", it.LogID))
			continue
		}
		if errors.Is(err, store.ErrTerminal) {
			terminal = true
			s.log.Warn("callback ignored terminal log", "logId", it.LogID, "handleCode", it.HandleCode)
			continue
		}
		if err != nil {
			return err
		}
		applied = append(applied, it)
		if it.HandleCode >= 500 {
			if row, err := s.repo.GetLog(ctx, it.LogID); err == nil {
				s.notifyLog(ctx, row, it.HandleCode, it.HandleMsg)
			}
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("log item not found: %s", strings.Join(missing, ","))
	}
	if terminal {
		return &xxl.TerminalCallbackError{Applied: applied}
	}
	return nil
}

// ErrNoExecutorAddress is a log that was never dispatched. Kill and the log
// proxy have no address to call.
var ErrNoExecutorAddress = errors.New("log has no executor address")

// Kill forwards /kill to the address that ran the log.
func (s *Scheduler) Kill(ctx context.Context, logID int64) (int, string, error) {
	row, err := s.repo.GetLog(ctx, logID)
	if err != nil {
		return 0, "", err
	}
	if row.ExecutorAddress == "" {
		return 0, "", ErrNoExecutorAddress
	}
	return s.exec.Kill(ctx, row.ExecutorAddress, row.AppName, row.JobID)
}

// Alerter receives failure events. Nil disables delivery.
// Notify must not block the scheduler for long; the webhook implementation posts asynchronously.
type Alerter interface {
	Notify(alert.Event)
}

// ExecutorLog proxies /log. fromLineNum is the executor's cursor.
func (s *Scheduler) ExecutorLog(ctx context.Context, logID int64, fromLineNum int) (xxl.LogResult, error) {
	row, err := s.repo.GetLog(ctx, logID)
	if err != nil {
		return xxl.LogResult{}, err
	}
	if row.ExecutorAddress == "" {
		return xxl.LogResult{}, ErrNoExecutorAddress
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

func (s *Scheduler) notifyJob(j store.Job, logID int64, code int, msg string) {
	if s.alerts == nil || code == xxl.CodeSuccess {
		return
	}
	s.alerts.Notify(alert.Event{
		JobID: j.ID, AppName: j.AppName, LogID: logID,
		AlarmEmail: j.AlarmEmail, Author: j.Author, Code: code, Msg: msg,
	})
}

func (s *Scheduler) notifyLog(ctx context.Context, row store.JobLog, code int, msg string) {
	j, err := s.repo.GetJob(ctx, row.JobID)
	if err != nil {
		j = store.Job{ID: row.JobID, AppName: row.AppName}
	}
	s.notifyJob(j, row.ID, code, msg)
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

// clip shortens s to at most n bytes of valid UTF-8.
// Invalid bytes are replaced. A cut never splits a rune. PostgreSQL TEXT
// rejects invalid UTF-8, which would fail the log write and make an executor
// retry the callback forever.
func clip(s string, n int) string {
	if n <= 0 || s == "" {
		return ""
	}
	s = strings.ToValidUTF8(s, "\uFFFD")
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
