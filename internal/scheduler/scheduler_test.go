package scheduler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/roundjob/roundjob/internal/alert"
	"github.com/roundjob/roundjob/internal/job"
	"github.com/roundjob/roundjob/internal/metrics"
	"github.com/roundjob/roundjob/internal/protocol/xxl"
	"github.com/roundjob/roundjob/internal/redisstate"
	"github.com/roundjob/roundjob/internal/store"
	"github.com/roundjob/roundjob/internal/store/mem"
)

type fakeExec struct {
	mu      sync.Mutex
	runs    []xxl.TriggerParam
	paths   []string
	beats   []string
	idles   []string
	fail    map[string]bool
	runFail map[string]bool
	busy    map[string]map[int64]bool
	idleErr map[string]error
	onIdle  func(addr string, jobID int64) (int, string, error)
	onRun   func(ctx context.Context, addr string, p xxl.TriggerParam) (int, string, error)
}

func addrMarked(m map[string]bool, addr string) bool {
	if m == nil {
		return false
	}
	trimmed := strings.TrimRight(addr, "/")
	return m[addr] || m[trimmed] || m[trimmed+"/"]
}

func (f *fakeExec) Beat(_ context.Context, addr, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.beats = append(f.beats, addr)
	if addrMarked(f.fail, addr) {
		return fmt.Errorf("down")
	}
	return nil
}

func (f *fakeExec) IdleBeat(_ context.Context, addr, _ string, jobID int64) (int, string, error) {
	f.mu.Lock()
	f.idles = append(f.idles, addr)
	hook := f.onIdle
	var callErr error
	if f.idleErr != nil {
		for _, key := range []string{addr, strings.TrimRight(addr, "/"), strings.TrimRight(addr, "/") + "/"} {
			if err, ok := f.idleErr[key]; ok {
				callErr = err
				break
			}
		}
	}
	busy := false
	for _, key := range []string{addr, strings.TrimRight(addr, "/"), strings.TrimRight(addr, "/") + "/"} {
		if jobs := f.busy[key]; jobs != nil && jobs[jobID] {
			busy = true
		}
	}
	f.mu.Unlock()
	if hook != nil {
		return hook(addr, jobID)
	}
	if callErr != nil {
		return 0, "", callErr
	}
	if busy {
		return xxl.CodeFail, "busy", nil
	}
	return xxl.CodeSuccess, "ok", nil
}

func (f *fakeExec) Run(ctx context.Context, addr, _, path string, p xxl.TriggerParam) (int, string, error) {
	f.mu.Lock()
	f.runs = append(f.runs, p)
	f.paths = append(f.paths, path)
	hook := f.onRun
	fail := addrMarked(f.fail, addr) || addrMarked(f.runFail, addr)
	f.mu.Unlock()
	if hook != nil {
		return hook(ctx, addr, p)
	}
	if fail {
		return xxl.CodeFail, "busy", nil
	}
	return xxl.CodeSuccess, "ok", nil
}

func (f *fakeExec) Kill(context.Context, string, string, int64) (int, string, error) {
	return xxl.CodeSuccess, "", nil
}

func (f *fakeExec) FetchLog(context.Context, string, string, xxl.LogParam) (xxl.LogResult, error) {
	return xxl.LogResult{FromLineNum: 1, ToLineNum: 1, LogContent: "line", IsEnd: true}, nil
}

func (f *fakeExec) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.runs)
}

type allowAll struct{}

func (allowAll) TryLock(context.Context, int64, int64, time.Duration) (bool, error) {
	return true, nil
}

func harness(t *testing.T, locks interface {
	TryLock(context.Context, int64, int64, time.Duration) (bool, error)
}) (*Scheduler, *mem.Store, *fakeExec, *redisstate.State) {
	t.Helper()
	return harnessSized(t, locks, 0, 0)
}

func harnessSized(t *testing.T, locks interface {
	TryLock(context.Context, int64, int64, time.Duration) (bool, error)
}, parallel, queue int) (*Scheduler, *mem.Store, *fakeExec, *redisstate.State) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	st := redisstate.New(rdb, time.Minute)
	repo := mem.New()
	ex := &fakeExec{
		fail:    map[string]bool{},
		runFail: map[string]bool{},
		busy:    map[string]map[int64]bool{},
		idleErr: map[string]error{},
	}
	var locker Locks = st
	if locks != nil {
		locker = locks
	}
	sched := New(Options{
		Repo: repo, Locks: locker, Cursors: st, Directory: st, Exec: ex,
		Metrics: metrics.New(), Location: time.UTC, LockTTL: time.Minute, InstanceID: "test",
		Parallel: parallel, Queue: queue,
	})
	return sched, repo, ex, st
}

func seed(t *testing.T, repo *mem.Store, n int, strategy, cron string) []store.Job {
	t.Helper()
	ctx := context.Background()
	if _, err := repo.CreateApp(ctx, store.App{AppName: "billing", Title: "Billing", AddressType: 0}); err != nil {
		t.Fatal(err)
	}
	var out []store.Job
	for i := 0; i < n; i++ {
		j, err := repo.CreateJob(ctx, store.Job{
			AppName: "billing", JobDesc: fmt.Sprintf("j%d", i), Cron: cron,
			RouteStrategy: strategy, BlockStrategy: job.BlockSerial,
			ExecutorHandler: "demo", GlueType: job.GlueBean, MisfireStrategy: job.MisfireDoNothing, Enabled: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, j)
	}
	return out
}

func TestTwoReplicasNoDoubleFire(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	st := redisstate.New(rdb, time.Minute)
	repo := mem.New()
	ex := &fakeExec{}
	met := metrics.New()
	mk := func(id string) *Scheduler {
		return New(Options{
			Repo: repo, Locks: st, Cursors: st, Directory: st, Exec: ex,
			Metrics: met, Location: time.UTC, LockTTL: time.Minute, InstanceID: id,
		})
	}
	s1, s2 := mk("r1"), mk("r2")
	const n = 40
	seed(t, repo, n, job.RouteAppRound, "0 0 0 * * ?")
	ctx := context.Background()
	for _, addr := range []string{"http://10.0.0.1:9999", "http://10.0.0.2:9999", "http://10.0.0.3:9999", "http://10.0.0.4:9999"} {
		if err := st.Register(ctx, "billing", addr, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	// 2024-01-01 00:00:00 UTC matches "0 0 0 * * ?".
	when := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); s1.Tick(ctx, when) }()
	go func() { defer wg.Done(); s2.Tick(ctx, when) }()
	wg.Wait()
	// A second pass at the same second must not fire again.
	s1.Tick(ctx, when)
	s2.Tick(ctx, when)

	if got := ex.count(); got != n {
		t.Fatalf("executor runs=%d, want %d (no double execution)", got, n)
	}
	logs, total, err := repo.ListLogs(ctx, store.LogFilter{Page: 1, PageSize: 100})
	if err != nil {
		t.Fatal(err)
	}
	if total != n || len(logs) != n {
		t.Fatalf("logs=%d total=%d", len(logs), total)
	}
	seen := map[int64]int{}
	addrs := map[string]int{}
	for _, l := range logs {
		seen[l.JobID]++
		if l.TriggerCode != 200 {
			t.Fatalf("log %d code %d msg %s", l.ID, l.TriggerCode, l.TriggerMsg)
		}
		addrs[l.ExecutorAddress]++
	}
	if len(seen) != n {
		t.Fatalf("distinct jobs %d", len(seen))
	}
	// APP_ROUND across jobs that share the fire time should touch more than one address.
	if len(addrs) < 2 {
		t.Fatalf("expected spread, got %v", addrs)
	}
	if metrics.CounterValue(met.LockConflicts) == 0 {
		t.Fatal("expected lock conflicts from the second replica")
	}
}

func TestUniqueIndexAbortsSecondFire(t *testing.T) {
	_, repo, ex, st := harness(t, allowAll{})
	ctx := context.Background()
	seed(t, repo, 1, job.RouteRandom, "0 0 0 * * ?")
	if err := st.Register(ctx, "billing", "http://10.0.0.1:9999", time.Minute); err != nil {
		t.Fatal(err)
	}
	// Two schedulers, like two replicas. One scheduler's Tick shares a WaitGroup,
	// and overlapping Wait/Add is a race. The unique index is what stops the
	// second fire: both locks succeed.
	mk := func(id string) *Scheduler {
		return New(Options{
			Repo: repo, Locks: allowAll{}, Cursors: st, Directory: st, Exec: ex,
			Metrics: metrics.New(), Location: time.UTC, LockTTL: time.Minute, InstanceID: id,
		})
	}
	s1, s2 := mk("r1"), mk("r2")
	when := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); s1.Tick(ctx, when) }()
	go func() { defer wg.Done(); s2.Tick(ctx, when) }()
	wg.Wait()
	if ex.count() != 1 {
		t.Fatalf("runs=%d", ex.count())
	}
	_, total, err := repo.ListLogs(ctx, store.LogFilter{Page: 1, PageSize: 10})
	if err != nil || total != 1 {
		t.Fatalf("logs %d %v", total, err)
	}
}

func TestAppRoundOnOneTickIsEven(t *testing.T) {
	sched, repo, ex, st := harness(t, nil)
	ctx := context.Background()
	const n = 16
	seed(t, repo, n, job.RouteAppRound, "* * * * * ?")
	addrs := []string{"http://10.0.0.1:9999", "http://10.0.0.2:9999", "http://10.0.0.3:9999", "http://10.0.0.4:9999"}
	for _, a := range addrs {
		if err := st.Register(ctx, "billing", a, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	when := time.Date(2024, 6, 1, 1, 2, 3, 0, time.UTC)
	sched.Tick(ctx, when)
	if ex.count() != n {
		t.Fatalf("runs %d", ex.count())
	}
	counts := map[string]int{}
	ex.mu.Lock()
	for range ex.runs {
	}
	ex.mu.Unlock()
	logs, _, err := repo.ListLogs(ctx, store.LogFilter{Page: 1, PageSize: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range logs {
		counts[l.ExecutorAddress]++
	}
	for _, a := range addrs {
		if counts[strings.TrimRight(a, "/")] != n/len(addrs) {
			t.Fatalf("spread %v", counts)
		}
	}
}

func TestFailoverSkipsDeadBeat(t *testing.T) {
	sched, repo, ex, st := harness(t, nil)
	ctx := context.Background()
	seed(t, repo, 1, job.RouteFailover, "0 0 0 * * ?")
	if err := st.Register(ctx, "billing", "http://10.0.0.1:9999", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := st.Register(ctx, "billing", "http://10.0.0.2:9999", time.Minute); err != nil {
		t.Fatal(err)
	}
	ex.fail["http://10.0.0.1:9999"] = true
	jobs, _ := repo.ListEnabledJobs(ctx)
	res, err := sched.Fire(ctx, jobs[0], time.Now(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Log.ExecutorAddress != "http://10.0.0.2:9999" || res.Log.TriggerCode != 200 {
		t.Fatalf("%+v", res.Log)
	}
}

func TestCallbackUpdatesHandle(t *testing.T) {
	sched, repo, _, st := harness(t, nil)
	ctx := context.Background()
	seed(t, repo, 1, job.RouteRandom, "0 0 0 * * ?")
	if err := st.Register(ctx, "billing", "http://10.0.0.2:9999", time.Minute); err != nil {
		t.Fatal(err)
	}
	jobs, _ := repo.ListEnabledJobs(ctx)
	res, err := sched.Trigger(ctx, jobs[0].ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := sched.OnCallback(ctx, []xxl.HandleCallback{{
		LogID: res.Log.ID, LogDateTim: res.Log.TriggerTimeMs, HandleCode: 200, HandleMsg: "done",
	}}); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetLog(ctx, res.Log.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.HandleCode != 200 || got.HandleMsg != "done" {
		t.Fatalf("%+v", got)
	}
}

func TestClipStaysOnUTF8Boundary(t *testing.T) {
	if clip("abc", 10) != "abc" || clip("abc", 3) != "abc" || clip("", 4) != "" || clip("abcd", 0) != "" {
		t.Fatal("ascii clip")
	}
	if clip("a你b", 2) != "a" || clip("a你b", 1) != "a" || clip("a你b", 4) != "a你" {
		t.Fatalf("mixed %q %q %q", clip("a你b", 2), clip("a你b", 1), clip("a你b", 4))
	}
	if clip("🙂", 3) != "" || clip("🙂x", 4) != "🙂" {
		t.Fatalf("emoji %q %q", clip("🙂", 3), clip("🙂x", 4))
	}
	long := strings.Repeat("你", 2000)
	out := clip(long, 4000)
	if !utf8.ValidString(out) || len(out) > 4000 || len(out) != 3999 {
		t.Fatalf("chinese len=%d valid=%v", len(out), utf8.ValidString(out))
	}
	if strings.ContainsRune(out, utf8.RuneError) && !utf8.ValidString(out) {
		t.Fatal("invalid sequence")
	}
	dirty := clip("ok\xff尾", 4000)
	if !utf8.ValidString(dirty) || !strings.Contains(dirty, "ok") || !strings.Contains(dirty, "尾") {
		t.Fatalf("short invalid: %q", dirty)
	}
}

func TestCronParseIsCachedUntilTheJobChanges(t *testing.T) {
	sched, repo, ex, st := harness(t, nil)
	ctx := context.Background()
	seed(t, repo, 1, job.RouteRandom, "0 0 0 * * ?")
	if err := st.Register(ctx, "billing", "http://10.0.0.1:9999", time.Minute); err != nil {
		t.Fatal(err)
	}
	midnight := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	sched.Tick(ctx, midnight)
	sched.Tick(ctx, midnight)
	if sched.cronParses != 1 {
		t.Fatalf("parses %d, want 1", sched.cronParses)
	}
	if ex.count() != 1 {
		t.Fatalf("runs %d", ex.count())
	}
	jobs, err := repo.ListEnabledJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	jobs[0].Cron = "0 0 1 * * ?"
	if _, err := repo.UpdateJob(ctx, jobs[0]); err != nil {
		t.Fatal(err)
	}
	oneAM := time.Date(2024, 1, 1, 1, 0, 0, 0, time.UTC)
	sched.Tick(ctx, midnight)
	if ex.count() != 1 {
		t.Fatalf("stale cron still matched midnight, runs %d", ex.count())
	}
	sched.Tick(ctx, oneAM)
	if sched.cronParses != 2 {
		t.Fatalf("parses %d, want 2", sched.cronParses)
	}
	if ex.count() != 2 {
		t.Fatalf("updated cron runs %d", ex.count())
	}
}

func TestRunKeepsSchedulingWhileAFireIsSlow(t *testing.T) {
	sched, repo, ex, st := harness(t, nil)
	ctx := context.Background()
	seed(t, repo, 1, job.RouteRandom, "* * * * * ?")
	if err := st.Register(ctx, "billing", "http://10.0.0.1:9999", time.Minute); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	var calls atomic.Int32
	ex.onRun = func(runCtx context.Context, _ string, _ xxl.TriggerParam) (int, string, error) {
		if calls.Add(1) == 1 {
			select {
			case <-release:
			case <-runCtx.Done():
				return 0, "", runCtx.Err()
			}
		}
		return xxl.CodeSuccess, "ok", nil
	}
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go sched.Run(runCtx)
	deadline := time.Now().Add(6 * time.Second)
	for calls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	close(release)
	cancel()
	if calls.Load() < 2 {
		t.Fatalf("slow fire blocked later ticks, calls=%d", calls.Load())
	}
}

func TestDrainWaitsAndRejectsNewFires(t *testing.T) {
	sched, repo, ex, st := harness(t, nil)
	ctx := context.Background()
	seed(t, repo, 1, job.RouteRandom, "* * * * * ?")
	if err := st.Register(ctx, "billing", "http://10.0.0.1:9999", time.Minute); err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	ex.onRun = func(context.Context, string, xxl.TriggerParam) (int, string, error) {
		close(entered)
		<-release
		return xxl.CodeSuccess, "ok", nil
	}
	go sched.Tick(ctx, time.Now())
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("fire did not start")
	}
	errc := make(chan error, 1)
	go func() { errc <- sched.Drain(context.Background()) }()
	var enqueueErr error
	deadline := time.Now().Add(time.Second)
	for {
		enqueueErr = sched.enqueue(ctx, store.Job{ID: 99}, time.Now())
		if errors.Is(enqueueErr, errSchedulerStopped) || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !errors.Is(enqueueErr, errSchedulerStopped) {
		t.Fatalf("enqueue after drain: %v", enqueueErr)
	}
	close(release)
	select {
	case err := <-errc:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("drain did not return after the fire finished")
	}
}

func TestDrainCancelsInflightWhenTheTimeoutExpires(t *testing.T) {
	sched, repo, ex, st := harness(t, nil)
	ctx := context.Background()
	seed(t, repo, 1, job.RouteRandom, "* * * * * ?")
	if err := st.Register(ctx, "billing", "http://10.0.0.1:9999", time.Minute); err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{}, 1)
	ex.onRun = func(runCtx context.Context, _ string, _ xxl.TriggerParam) (int, string, error) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-runCtx.Done()
		return 0, "", runCtx.Err()
	}
	go sched.Tick(ctx, time.Now())
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("fire did not start")
	}
	drainCtx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	err := sched.Drain(drainCtx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("drain err %v", err)
	}
}

func TestEnqueueShedsWhenTheQueueIsFull(t *testing.T) {
	sched, repo, ex, st := harnessSized(t, nil, 1, 1)
	ctx := context.Background()
	seed(t, repo, 1, job.RouteRandom, "* * * * * ?")
	if err := st.Register(ctx, "billing", "http://10.0.0.1:9999", time.Minute); err != nil {
		t.Fatal(err)
	}
	jobs, err := repo.ListEnabledJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	ex.onRun = func(context.Context, string, xxl.TriggerParam) (int, string, error) {
		select {
		case <-entered:
		default:
			close(entered)
		}
		<-release
		return xxl.CodeSuccess, "ok", nil
	}
	if err := sched.enqueue(ctx, jobs[0], time.Now()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not take the first fire")
	}
	// The only worker is busy and the single buffer slot is taken by this fire.
	if err := sched.enqueue(ctx, jobs[0], time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	err = sched.enqueue(ctx, jobs[0], time.Now().Add(2*time.Second))
	if !errors.Is(err, errSchedulerSaturated) {
		t.Fatalf("enqueue %v", err)
	}
	close(release)
	sched.inflight.Wait()
}

func TestSweepDeletesLogsOlderThanRetention(t *testing.T) {
	sched, repo, _, _ := harness(t, nil)
	sched.logRetention = time.Hour
	ctx := context.Background()
	jobs := seed(t, repo, 1, job.RouteRandom, "0 0 0 * * ?")
	old := time.Now().Add(-2 * time.Hour)
	recent := time.Now()
	if _, err := repo.InsertLog(ctx, store.JobLog{
		JobID: jobs[0].ID, AppName: "billing", TriggerTime: old, TriggerTimeMs: old.UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.InsertLog(ctx, store.JobLog{
		JobID: jobs[0].ID, AppName: "billing", TriggerTime: recent, TriggerTimeMs: recent.UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	sched.SweepOnce(ctx)
	logs, total, err := repo.ListLogs(ctx, store.LogFilter{Page: 1, PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(logs) != 1 || logs[0].TriggerTimeMs != recent.UnixMilli() {
		t.Fatalf("logs %+v total %d", logs, total)
	}
}

func TestFailoverRetryDoesNotRehitFailedNode(t *testing.T) {
	sched, repo, ex, st := harness(t, nil)
	ctx := context.Background()
	jobs := seed(t, repo, 1, job.RouteFailover, "0 0 0 * * ?")
	for _, addr := range []string{"http://10.0.0.1:9999", "http://10.0.0.2:9999"} {
		if err := st.Register(ctx, "billing", addr, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	ex.runFail["http://10.0.0.1:9999"] = true
	j := jobs[0]
	j.FailRetryCount = 1
	res, err := sched.Fire(ctx, j, time.Now(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Log.ExecutorAddress != "http://10.0.0.2:9999" || res.Log.TriggerCode != xxl.CodeSuccess {
		t.Fatalf("%+v", res.Log)
	}
	if strings.Join(ex.beats, ",") != "http://10.0.0.1:9999,http://10.0.0.2:9999" {
		t.Fatalf("beats %v", ex.beats)
	}
}

func TestBusyoverRetryDoesNotRehitFailedRun(t *testing.T) {
	sched, repo, ex, st := harness(t, nil)
	ctx := context.Background()
	jobs := seed(t, repo, 1, job.RouteBusyover, "0 0 0 * * ?")
	for _, addr := range []string{"http://10.0.0.1:9999", "http://10.0.0.2:9999"} {
		if err := st.Register(ctx, "billing", addr, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	ex.runFail["http://10.0.0.1:9999"] = true
	j := jobs[0]
	j.FailRetryCount = 1
	res, err := sched.Fire(ctx, j, time.Now(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Log.ExecutorAddress != "http://10.0.0.2:9999" || res.Log.TriggerCode != xxl.CodeSuccess {
		t.Fatalf("%+v", res.Log)
	}
	if strings.Join(ex.idles, ",") != "http://10.0.0.1:9999,http://10.0.0.2:9999" {
		t.Fatalf("idle probes %v", ex.idles)
	}
}

func TestCallbackRefusesTerminalHandle(t *testing.T) {
	sched, repo, _, st := harness(t, nil)
	ctx := context.Background()
	seed(t, repo, 1, job.RouteRandom, "0 0 0 * * ?")
	if err := st.Register(ctx, "billing", "http://10.0.0.2:9999", time.Minute); err != nil {
		t.Fatal(err)
	}
	jobs, _ := repo.ListEnabledJobs(ctx)
	res, err := sched.Trigger(ctx, jobs[0].ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := sched.OnCallback(ctx, []xxl.HandleCallback{{
		LogID: res.Log.ID, HandleCode: 200, HandleMsg: "done",
	}}); err != nil {
		t.Fatal(err)
	}
	err = sched.OnCallback(ctx, []xxl.HandleCallback{{
		LogID: res.Log.ID, HandleCode: 500, HandleMsg: "late",
	}})
	if !errors.Is(err, xxl.ErrTerminalCallback) {
		t.Fatalf("callback err %v", err)
	}
	got, err := repo.GetLog(ctx, res.Log.ID)
	if err != nil || got.HandleCode != 200 || got.HandleMsg != "done" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestMixedTerminalCallbackKeepsTheNewResult(t *testing.T) {
	sched, repo, _, st := harness(t, nil)
	ctx := context.Background()
	seed(t, repo, 1, job.RouteRandom, "0 0 0 * * ?")
	if err := st.Register(ctx, "billing", "http://10.0.0.2:9999", time.Minute); err != nil {
		t.Fatal(err)
	}
	jobs, _ := repo.ListEnabledJobs(ctx)
	first, err := sched.Trigger(ctx, jobs[0].ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := sched.OnCallback(ctx, []xxl.HandleCallback{{
		LogID: first.Log.ID, HandleCode: 200, HandleMsg: "done",
	}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	second, err := sched.Trigger(ctx, jobs[0].ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = sched.OnCallback(ctx, []xxl.HandleCallback{
		{LogID: first.Log.ID, HandleCode: 500, HandleMsg: "late"},
		{LogID: second.Log.ID, HandleCode: 200, HandleMsg: "fresh"},
	})
	var term *xxl.TerminalCallbackError
	if !errors.As(err, &term) || len(term.Applied) != 1 || term.Applied[0].LogID != second.Log.ID {
		t.Fatalf("applied %+v err %v", term, err)
	}
	kept, err := repo.GetLog(ctx, first.Log.ID)
	if err != nil || kept.HandleCode != 200 || kept.HandleMsg != "done" {
		t.Fatalf("first %+v %v", kept, err)
	}
	got, err := repo.GetLog(ctx, second.Log.ID)
	if err != nil || got.HandleCode != 200 || got.HandleMsg != "fresh" {
		t.Fatalf("second %+v %v", got, err)
	}
}

type denyLock struct{}

func (denyLock) TryLock(context.Context, int64, int64, time.Duration) (bool, error) {
	return false, nil
}

func TestLogLineDoesNotRepeatInstance(t *testing.T) {
	sched, repo, _, st := harness(t, denyLock{})
	ctx := context.Background()
	jobs := seed(t, repo, 1, job.RouteRandom, "0 0 0 * * ?")
	if err := st.Register(ctx, "billing", "http://10.0.0.1:9999", time.Minute); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	sched.log = slog.New(slog.NewJSONHandler(&buf, nil)).With("instance", "sched-1")
	if _, err := sched.Fire(ctx, jobs[0], time.Now(), false, nil); err != nil {
		t.Fatal(err)
	}
	line := buf.String()
	if strings.Count(line, `"instance"`) != 1 {
		t.Fatalf("instance keys: %s", line)
	}
}

type captureAlerts struct {
	mu     sync.Mutex
	events []alert.Event
}

func (c *captureAlerts) Notify(ev alert.Event) {
	c.mu.Lock()
	c.events = append(c.events, ev)
	c.mu.Unlock()
}

func (c *captureAlerts) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.events)
}

func TestPerAppTriggerPathAndAttempt(t *testing.T) {
	sched, repo, ex, st := harness(t, nil)
	ctx := context.Background()
	jobs := seed(t, repo, 1, job.RouteFailover, "0 0 0 * * ?")
	app, err := repo.GetApp(ctx, "billing")
	if err != nil {
		t.Fatal(err)
	}
	app.TriggerPath = "/trigger"
	if _, err := repo.UpdateApp(ctx, app); err != nil {
		t.Fatal(err)
	}
	jobs[0].FailRetryCount = 1
	jobs[0].Author = "ada"
	jobs[0].AlarmEmail = "ada@example.com"
	if _, err := repo.UpdateJob(ctx, jobs[0]); err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{"http://10.0.0.1:9999/", "http://10.0.0.1:9999", "http://10.0.0.2:9999"} {
		if err := st.Register(ctx, "billing", addr, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := st.Addresses(ctx, "billing"); err != nil || len(got) != 2 {
		t.Fatalf("collapsed registry %v %v", got, err)
	}
	ex.runFail["http://10.0.0.1:9999"] = true
	alerts := &captureAlerts{}
	sched.alerts = alerts
	res, err := sched.Fire(ctx, jobs[0], time.Now(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Log.Attempt != 2 || res.Log.TriggerCode != xxl.CodeSuccess {
		t.Fatalf("%+v", res.Log)
	}
	if len(ex.paths) == 0 || ex.paths[0] != "/trigger" {
		t.Fatalf("paths %v", ex.paths)
	}
	if alerts.len() != 0 {
		t.Fatal("success should not alert")
	}
	ex.runFail["http://10.0.0.2:9999"] = true
	res, err = sched.Fire(ctx, jobs[0], time.Now().Add(time.Millisecond), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Log.TriggerCode != xxl.CodeFail || alerts.len() != 1 {
		t.Fatalf("code %d alerts %d", res.Log.TriggerCode, alerts.len())
	}
	ev := alerts.events[0]
	if ev.JobID != jobs[0].ID || ev.AlarmEmail != "ada@example.com" || ev.Author != "ada" || ev.Code < 500 || ev.LogID == 0 {
		t.Fatalf("%+v", ev)
	}
}

func TestLockConflictDoesNotAlert(t *testing.T) {
	sched, repo, _, st := harness(t, denyLock{})
	ctx := context.Background()
	jobs := seed(t, repo, 1, job.RouteRandom, "0 0 0 * * ?")
	if err := st.Register(ctx, "billing", "http://10.0.0.1:9999", time.Minute); err != nil {
		t.Fatal(err)
	}
	alerts := &captureAlerts{}
	sched.alerts = alerts
	res, err := sched.Fire(ctx, jobs[0], time.Now(), false, nil)
	if err != nil || !res.Skipped || res.Reason != "lock" || alerts.len() != 0 {
		t.Fatalf("%+v %v alerts %d", res, err, alerts.len())
	}
}

func TestCallbackAndTimeoutAlert(t *testing.T) {
	sched, repo, _, _ := harness(t, nil)
	ctx := context.Background()
	jobs := seed(t, repo, 1, job.RouteRandom, "0 0 0 * * ?")
	jobs[0].Author = "ada"
	jobs[0].AlarmEmail = "ada@example.com"
	if _, err := repo.UpdateJob(ctx, jobs[0]); err != nil {
		t.Fatal(err)
	}
	alerts := &captureAlerts{}
	sched.alerts = alerts
	okRow, err := repo.InsertLog(ctx, store.JobLog{JobID: jobs[0].ID, AppName: "billing", TriggerTime: time.Now(), TriggerTimeMs: 1, TriggerCode: 200})
	if err != nil {
		t.Fatal(err)
	}
	if err := sched.OnCallback(ctx, []xxl.HandleCallback{{LogID: okRow.ID, HandleCode: 200, HandleMsg: "done"}}); err != nil {
		t.Fatal(err)
	}
	if alerts.len() != 0 {
		t.Fatal("success callback alerted")
	}
	badRow, err := repo.InsertLog(ctx, store.JobLog{JobID: jobs[0].ID, AppName: "billing", TriggerTime: time.Now(), TriggerTimeMs: 2, TriggerCode: 200})
	if err != nil {
		t.Fatal(err)
	}
	if err := sched.OnCallback(ctx, []xxl.HandleCallback{{LogID: badRow.ID, HandleCode: 500, HandleMsg: "boom"}}); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if _, err := repo.InsertLog(ctx, store.JobLog{
		JobID: jobs[0].ID, AppName: "billing", TriggerTime: old, TriggerTimeMs: 3,
		TriggerCode: 200, ExecutorTimeout: 1,
	}); err != nil {
		t.Fatal(err)
	}
	sched.SweepOnce(ctx)
	foundFail, foundTimeout := false, false
	alerts.mu.Lock()
	for _, ev := range alerts.events {
		if ev.Code == 500 && ev.LogID == badRow.ID && ev.AlarmEmail == "ada@example.com" {
			foundFail = true
		}
		if ev.Code == 502 && ev.Msg == "execution timeout" {
			foundTimeout = true
		}
	}
	alerts.mu.Unlock()
	if !foundFail || !foundTimeout {
		t.Fatalf("alerts %+v", alerts.events)
	}
}
