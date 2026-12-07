package scheduler

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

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
	beats   []string
	idles   []string
	fail    map[string]bool
	busy    map[string]map[int64]bool
	idleErr map[string]error
	onIdle  func(addr string, jobID int64) (int, string, error)
}

func (f *fakeExec) Beat(_ context.Context, addr, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.beats = append(f.beats, addr)
	if f.fail[addr] {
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
		callErr = f.idleErr[addr]
	}
	busy := false
	if jobs := f.busy[addr]; jobs != nil {
		busy = jobs[jobID]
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

func (f *fakeExec) Run(_ context.Context, addr, _ string, p xxl.TriggerParam) (int, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs = append(f.runs, p)
	if f.fail[addr] {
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
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	st := redisstate.New(rdb, time.Minute)
	repo := mem.New()
	ex := &fakeExec{
		fail:    map[string]bool{},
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
}
