package scheduler

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/roundjob/roundjob/internal/job"
	"github.com/roundjob/roundjob/internal/metrics"
	"github.com/roundjob/roundjob/internal/protocol/xxl"
	"github.com/roundjob/roundjob/internal/redisstate"
	"github.com/roundjob/roundjob/internal/store"
	"github.com/roundjob/roundjob/internal/store/mem"
	"github.com/roundjob/roundjob/pkg/plugin"
)

type fakeExec struct {
	mu    sync.Mutex
	runs  []xxl.TriggerParam
	beats []string
	fail  map[string]bool
}

func (f *fakeExec) Beat(_ context.Context, addr string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.beats = append(f.beats, addr)
	if f.fail[addr] {
		return fmt.Errorf("down")
	}
	return nil
}

func (f *fakeExec) Run(_ context.Context, addr string, p xxl.TriggerParam) (int, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs = append(f.runs, p)
	if f.fail[addr] {
		return xxl.CodeFail, "busy", nil
	}
	return xxl.CodeSuccess, "ok", nil
}

func (f *fakeExec) Kill(context.Context, string, int64) (int, string, error) {
	return xxl.CodeSuccess, "", nil
}

func (f *fakeExec) FetchLog(context.Context, string, xxl.LogParam) (xxl.LogResult, error) {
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
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	st := redisstate.New(rdb, time.Minute)
	repo := mem.New()
	ex := &fakeExec{fail: map[string]bool{}}
	var locker Locks = st
	if locks != nil {
		locker = locks
	}
	sched := New(Options{
		Repo: repo, Locks: locker, Cursors: st, Directory: st, Exec: ex,
		Metrics: metrics.New(), Location: time.UTC, LockTTL: time.Minute, InstanceID: "test",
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
	for _, addr := range []string{"http://10.0.0.1:9999/", "http://10.0.0.2:9999/", "http://10.0.0.3:9999/", "http://10.0.0.4:9999/"} {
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
	sched, repo, ex, st := harness(t, allowAll{})
	ctx := context.Background()
	seed(t, repo, 1, job.RouteRandom, "0 0 0 * * ?")
	if err := st.Register(ctx, "billing", "http://10.0.0.1:9999/", time.Minute); err != nil {
		t.Fatal(err)
	}
	when := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); sched.Tick(ctx, when) }()
	go func() { defer wg.Done(); sched.Tick(ctx, when) }()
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
	addrs := []string{"http://10.0.0.1:9999/", "http://10.0.0.2:9999/", "http://10.0.0.3:9999/", "http://10.0.0.4:9999/"}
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
		if counts[a] != n/len(addrs) {
			t.Fatalf("spread %v", counts)
		}
	}
}

func TestFailoverSkipsDeadBeat(t *testing.T) {
	sched, repo, ex, st := harness(t, nil)
	ctx := context.Background()
	seed(t, repo, 1, job.RouteFailover, "0 0 0 * * ?")
	if err := st.Register(ctx, "billing", "http://10.0.0.1:9999/", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := st.Register(ctx, "billing", "http://10.0.0.2:9999/", time.Minute); err != nil {
		t.Fatal(err)
	}
	ex.fail["http://10.0.0.1:9999/"] = true
	jobs, _ := repo.ListEnabledJobs(ctx)
	res, err := sched.Fire(ctx, jobs[0], time.Now(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Log.ExecutorAddress != "http://10.0.0.2:9999/" || res.Log.TriggerCode != 200 {
		t.Fatalf("%+v", res.Log)
	}
}

func TestCallbackUpdatesHandle(t *testing.T) {
	sched, repo, _, st := harness(t, nil)
	ctx := context.Background()
	seed(t, repo, 1, job.RouteRandom, "0 0 0 * * ?")
	if err := st.Register(ctx, "billing", "http://10.0.0.2:9999/", time.Minute); err != nil {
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

type mockExecutorPlugin struct {
	mu      sync.Mutex
	targets []plugin.TargetInstance
	reqs    []plugin.TargetRequest
	runs    []plugin.DispatchRequest
	kills   []plugin.KillRequest
}

func (m *mockExecutorPlugin) ExecutorType() string { return "mock" }

func (m *mockExecutorPlugin) ResolveTargets(_ context.Context, req plugin.TargetRequest) ([]plugin.TargetInstance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reqs = append(m.reqs, req)
	return append([]plugin.TargetInstance(nil), m.targets...), nil
}

func (m *mockExecutorPlugin) Beat(context.Context, string) error { return nil }

func (m *mockExecutorPlugin) Dispatch(_ context.Context, req plugin.DispatchRequest) (plugin.DispatchResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runs = append(m.runs, req)
	return plugin.DispatchResult{Code: 200, Message: "dispatched:" + req.Target}, nil
}

func (m *mockExecutorPlugin) Kill(_ context.Context, req plugin.KillRequest) (plugin.KillResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.kills = append(m.kills, req)
	return plugin.KillResult{Code: 200, Message: "killed"}, nil
}

func (m *mockExecutorPlugin) FetchLog(_ context.Context, req plugin.LogRequest) (plugin.LogChunk, error) {
	return plugin.LogChunk{FromLineNum: req.FromLineNum, ToLineNum: 3, LogContent: "mock log output", IsEnd: true}, nil
}

func TestMultiExecutorDispatchAndTargetRequest(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	st := redisstate.New(rdb, time.Minute)
	repo := mem.New()
	met := metrics.New()
	reg := plugin.NewExecutorRegistry()
	mockExec := &mockExecutorPlugin{
		targets: []plugin.TargetInstance{
			{Address: "node-b", TTLSeconds: 30},
			{Address: "node-a", TTLSeconds: 30},
		},
	}
	if err := reg.Register("mock-plugin", mockExec); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register("xxl", &legacyXXLExecutor{exec: &fakeExec{fail: map[string]bool{}}, dir: st}); err != nil {
		t.Fatal(err)
	}

	sched := New(Options{
		Repo: repo, Locks: st, Cursors: st, Executors: reg,
		Metrics: met, Location: time.UTC, LockTTL: time.Minute, InstanceID: "multi-test",
	})
	ctx := context.Background()
	if _, err := repo.CreateApp(ctx, store.App{AppName: "edge-app", Title: "Edge", ExecutorType: "mock", AddressType: 0}); err != nil {
		t.Fatal(err)
	}
	j, err := repo.CreateJob(ctx, store.Job{
		AppName: "edge-app", ExecutorType: "mock", JobDesc: "edge-task", Cron: "0 0 * * * ?",
		RouteStrategy: job.RouteAppRound, BlockStrategy: job.BlockSerial, ExecutorHandler: "syncHandler",
		ExecutorParam: `{"region":"us"}`, GlueType: job.GlueBean, MisfireStrategy: job.MisfireDoNothing, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	override := `{"region":"eu"}`
	res, err := sched.Trigger(ctx, j.ID, &override)
	if err != nil {
		t.Fatal(err)
	}
	if res.Log.TriggerCode != 200 || res.Log.ExecutorAddress != "node-a" || res.Log.ExecutorType != "mock" {
		t.Fatalf("unexpected fire result: %+v", res.Log)
	}
	if len(mockExec.reqs) != 1 || mockExec.reqs[0].Job == nil || mockExec.reqs[0].Job.ExecutorHandler != "syncHandler" || mockExec.reqs[0].EffectiveParams != override {
		t.Fatalf("TargetRequest missing context: %+v", mockExec.reqs)
	}
	if len(mockExec.runs) != 1 || mockExec.runs[0].LogID != res.Log.ID || mockExec.runs[0].Params != override {
		t.Fatalf("DispatchRequest mismatch: %+v", mockExec.runs)
	}

	chunk, err := sched.FetchLog(ctx, res.Log.ID, 1)
	if err != nil || chunk.LogContent != "mock log output" || !chunk.IsEnd {
		t.Fatalf("FetchLog mismatch: %+v %v", chunk, err)
	}

	code, msg, err := sched.Kill(ctx, res.Log.ID)
	if err != nil || code != 200 || msg != "killed" {
		t.Fatalf("Kill mismatch: %d %s %v", code, msg, err)
	}
	if len(mockExec.kills) != 1 || mockExec.kills[0].LogID != res.Log.ID || mockExec.kills[0].Target != "node-a" {
		t.Fatalf("KillRequest mismatch: %+v", mockExec.kills)
	}

	if err := sched.ReportExecutionResult(ctx, plugin.ExecutionResult{
		LogID: res.Log.ID, HandleCode: 200, HandleMsg: "finished cleanly", FinishedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	updated, err := repo.GetLog(ctx, res.Log.ID)
	if err != nil || updated.HandleCode != 200 || updated.HandleMsg != "finished cleanly" {
		t.Fatalf("ReportExecutionResult mismatch: %+v %v", updated, err)
	}
}

func TestJobPolicyMaxConcurrency(t *testing.T) {
	sched, repo, _, st := harness(t, nil)
	ctx := context.Background()
	if _, err := repo.CreateApp(ctx, store.App{AppName: "billing", Title: "Billing", AddressType: 0}); err != nil {
		t.Fatal(err)
	}
	if err := st.Register(ctx, "billing", "http://10.0.0.1:9999/", time.Minute); err != nil {
		t.Fatal(err)
	}
	j, err := repo.CreateJob(ctx, store.Job{
		AppName: "billing", JobDesc: "limited", Cron: "0 0 * * * ?",
		RouteStrategy: job.RouteRandom, BlockStrategy: job.BlockSerial,
		ExecutorHandler: "demo", GlueType: job.GlueBean, MisfireStrategy: job.MisfireDoNothing,
		PolicyJSON: []byte(`{"maxConcurrency":1}`), Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	first, err := sched.Trigger(ctx, j.ID, nil)
	if err != nil || first.Skipped {
		t.Fatalf("expected first trigger to succeed, got %+v err=%v", first, err)
	}
	second, err := sched.Trigger(ctx, j.ID, nil)
	if err != nil || !second.Skipped || second.Reason != "concurrency_limit" {
		t.Fatalf("expected second trigger skipped for concurrency_limit, got %+v err=%v", second, err)
	}

	if err := sched.ReportExecutionResult(ctx, plugin.ExecutionResult{
		LogID: first.Log.ID, HandleCode: 200, HandleMsg: "done", FinishedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	third, err := sched.Trigger(ctx, j.ID, nil)
	if err != nil || third.Skipped {
		t.Fatalf("expected third trigger to succeed after handle completion, got %+v err=%v", third, err)
	}
}

type slowConcurrencyExec struct {
	mu   sync.Mutex
	runs int
	wait time.Duration
}

func (s *slowConcurrencyExec) Beat(context.Context, string) error { return nil }
func (s *slowConcurrencyExec) Run(_ context.Context, _ string, _ xxl.TriggerParam) (int, string, error) {
	s.mu.Lock()
	s.runs++
	s.mu.Unlock()
	time.Sleep(s.wait)
	return xxl.CodeSuccess, "ok", nil
}
func (s *slowConcurrencyExec) Kill(context.Context, string, int64) (int, string, error) {
	return xxl.CodeSuccess, "", nil
}
func (s *slowConcurrencyExec) FetchLog(context.Context, string, xxl.LogParam) (xxl.LogResult, error) {
	return xxl.LogResult{IsEnd: true}, nil
}

func TestJobPolicyMaxConcurrencyRace(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	st := redisstate.New(rdb, time.Minute)
	repo := mem.New()
	ex := &slowConcurrencyExec{wait: 80 * time.Millisecond}
	sched := New(Options{
		Repo: repo, Locks: st, Cursors: st, Directory: st, Exec: ex,
		Metrics: metrics.New(), Location: time.UTC, LockTTL: time.Minute, InstanceID: "race-test",
	})

	ctx := context.Background()
	if _, err := repo.CreateApp(ctx, store.App{AppName: "billing", Title: "Billing", AddressType: 0}); err != nil {
		t.Fatal(err)
	}
	if err := st.Register(ctx, "billing", "http://10.0.0.1:9999/", time.Minute); err != nil {
		t.Fatal(err)
	}
	j, err := repo.CreateJob(ctx, store.Job{
		AppName: "billing", JobDesc: "race-limited", Cron: "0 0 * * * ?",
		RouteStrategy: job.RouteRandom, BlockStrategy: job.BlockSerial,
		ExecutorHandler: "demo", GlueType: job.GlueBean, MisfireStrategy: job.MisfireDoNothing,
		PolicyJSON: []byte(`{"maxConcurrency":1}`), Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	const n = 10
	start := make(chan struct{})
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	results := make([]FireResult, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx], errs[idx] = sched.Fire(ctx, j, base.Add(time.Duration(idx)*time.Second), false, nil)
		}(i)
	}
	close(start)
	wg.Wait()

	dispatched := 0
	skipped := 0
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("goroutine %d err: %v", i, errs[i])
		}
		if results[i].Skipped {
			if results[i].Reason != "concurrency_limit" {
				t.Fatalf("goroutine %d unexpected skip reason: %q", i, results[i].Reason)
			}
			skipped++
		} else {
			dispatched++
		}
	}
	ex.mu.Lock()
	runs := ex.runs
	ex.mu.Unlock()
	if runs != 1 || dispatched != 1 || skipped != n-1 {
		t.Fatalf("TOCTOU race: runs=%d dispatched=%d skipped=%d", runs, dispatched, skipped)
	}
}
