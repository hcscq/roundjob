package router

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/roundjob/roundjob/internal/job"
	"github.com/roundjob/roundjob/internal/redisstate"
)

func TestAppRoundSpreadsBetterThanPerJobCursor(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	st := redisstate.New(rdb, 0)
	ctx := context.Background()
	addrs := []string{
		"http://10.0.0.4:9999/",
		"http://10.0.0.1:9999/",
		"http://10.0.0.3:9999/",
		"http://10.0.0.2:9999/",
	}
	const jobsN = 32
	appCounts := map[string]int{}
	for i := 0; i < jobsN; i++ {
		addr, _, err := Pick(ctx, st, job.RouteAppRound, "billing", int64(i+1), addrs)
		if err != nil {
			t.Fatal(err)
		}
		appCounts[addr]++
	}
	// Shared cursor: 32 fires / 4 instances = 8 each, independent of job id.
	for _, addr := range SortAddresses(addrs) {
		if appCounts[addr] != 8 {
			t.Fatalf("APP_ROUND count[%s]=%d, full=%v", addr, appCounts[addr], appCounts)
		}
	}

	// Naive per-job cursors all start at 0, so each job's first fire selects index 0.
	naive := map[string]int{}
	sorted := SortAddresses(addrs)
	for i := 0; i < jobsN; i++ {
		naive[sorted[index(1, len(sorted))]]++
	}
	sortedOnce := SortAddresses(addrs)
	if spreadAcross(appCounts, sortedOnce) >= spreadAcross(naive, sortedOnce) {
		t.Fatalf("APP_ROUND spread %d is not tighter than naive spread %d (app=%v naive=%v)", spreadAcross(appCounts, sortedOnce), spreadAcross(naive, sortedOnce), appCounts, naive)
	}
	if naive[sorted[0]] != jobsN {
		t.Fatalf("naive first-fire should pile onto %s: %v", sorted[0], naive)
	}

	// JOB_ROUND first fire of many jobs also piles up, because each key starts at 0.
	jobCounts := map[string]int{}
	for i := 0; i < jobsN; i++ {
		addr, _, err := Pick(ctx, st, job.RouteJobRound, "billing", int64(1000+i), addrs)
		if err != nil {
			t.Fatal(err)
		}
		jobCounts[addr]++
	}
	if jobCounts[sorted[0]] != jobsN {
		t.Fatalf("JOB_ROUND first fires should share index 0: %v", jobCounts)
	}
	sortedOnce = SortAddresses(addrs)
	if spreadAcross(appCounts, sortedOnce) >= spreadAcross(jobCounts, sortedOnce) {
		t.Fatalf("APP_ROUND should be more even than independent JOB_ROUND first fires: app=%v job=%v", appCounts, jobCounts)
	}
}

func TestJobRoundCycles(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	st := redisstate.New(rdb, 0)
	addrs := []string{"http://b/", "http://a/"}
	var got []string
	for i := 0; i < 4; i++ {
		addr, _, err := Pick(context.Background(), st, job.RouteJobRound, "app", 9, addrs)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, addr)
	}
	want := []string{"http://a/", "http://b/", "http://a/", "http://b/"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v", got)
		}
	}
}

func TestRandomStaysInSet(t *testing.T) {
	addrs := []string{"http://b/", "http://a/"}
	allowed := map[string]bool{"http://a/": true, "http://b/": true}
	for i := 0; i < 20; i++ {
		addr, _, err := Pick(context.Background(), nil, job.RouteRandom, "app", 1, addrs)
		if err != nil {
			t.Fatal(err)
		}
		if !allowed[addr] {
			t.Fatal(addr)
		}
	}
}

func TestEmpty(t *testing.T) {
	if _, _, err := Pick(context.Background(), nil, job.RouteRandom, "app", 1, nil); err != ErrNoExecutor {
		t.Fatal(err)
	}
}

func TestPickRejectsBusyover(t *testing.T) {
	_, _, err := Pick(context.Background(), nil, job.RouteBusyover, "app", 1, []string{"http://a/"})
	if err == nil {
		t.Fatal("BUSYOVER is a probe walk, not a cursor pick")
	}
}

func TestBusyoverPicksFirstIdleInSortedOrder(t *testing.T) {
	var seen []string
	addr, trace, err := Busyover(context.Background(), []string{"http://m/", "http://a/", "http://b/"}, func(addr string) IdleProbe {
		seen = append(seen, addr)
		switch addr {
		case "http://a/":
			return IdleProbe{Answered: true, Note: "job is running"}
		case "http://b/":
			return IdleProbe{Err: errors.New("connection refused")}
		case "http://m/":
			return IdleProbe{Idle: true, Answered: true}
		default:
			t.Fatalf("unexpected %s", addr)
			return IdleProbe{}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if addr != "http://m/" {
		t.Fatalf("addr %s", addr)
	}
	want := []string{"http://a/", "http://b/", "http://m/"}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("probe order %v", seen)
		}
	}
	if !containsAll(trace, "http://a/", "job is running", "connection refused", "http://m/", "idleBeat ok") {
		t.Fatalf("trace %s", trace)
	}
}

func TestBusyoverAllBusy(t *testing.T) {
	_, trace, err := Busyover(context.Background(), []string{"http://b/", "http://a/"}, func(addr string) IdleProbe {
		return IdleProbe{Answered: true, Note: "busy"}
	})
	if !errors.Is(err, ErrNoIdle) {
		t.Fatalf("%v", err)
	}
	if !containsAll(trace, "http://a/", "http://b/") {
		t.Fatalf("trace %s", trace)
	}
}

func TestBusyoverAllUnreachable(t *testing.T) {
	_, _, err := Busyover(context.Background(), []string{"http://a/"}, func(addr string) IdleProbe {
		return IdleProbe{Err: errors.New("timeout")}
	})
	if !errors.Is(err, ErrNoLive) {
		t.Fatalf("%v", err)
	}
}

func TestBusyoverBusyPlusTransportIsNoIdle(t *testing.T) {
	_, _, err := Busyover(context.Background(), []string{"http://a/", "http://b/"}, func(addr string) IdleProbe {
		if addr == "http://a/" {
			return IdleProbe{Answered: true, Note: "busy"}
		}
		return IdleProbe{Err: errors.New("down")}
	})
	if !errors.Is(err, ErrNoIdle) {
		t.Fatalf("a busy answer should not be reported as no live executor: %v", err)
	}
}

func TestBusyoverEmpty(t *testing.T) {
	called := false
	_, _, err := Busyover(context.Background(), nil, func(addr string) IdleProbe {
		called = true
		return IdleProbe{Idle: true}
	})
	if err != ErrNoExecutor || called {
		t.Fatalf("err=%v called=%v", err, called)
	}
}

func TestBusyoverStopsWhenContextIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	n := 0
	_, _, err := Busyover(ctx, []string{"http://a/", "http://b/"}, func(addr string) IdleProbe {
		n++
		return IdleProbe{Idle: true, Answered: true}
	})
	if !errors.Is(err, context.Canceled) || n != 0 {
		t.Fatalf("err=%v n=%d", err, n)
	}
}

func TestBusyoverHTTPTimeoutSkipsToNext(t *testing.T) {
	var seen []string
	addr, _, err := Busyover(context.Background(), []string{"http://b/", "http://a/"}, func(addr string) IdleProbe {
		seen = append(seen, addr)
		if addr == "http://a/" {
			return IdleProbe{Err: context.DeadlineExceeded}
		}
		return IdleProbe{Idle: true, Answered: true, Note: "ok"}
	})
	if err != nil || addr != "http://b/" {
		t.Fatalf("addr=%s err=%v seen=%v", addr, err, seen)
	}
	if len(seen) != 2 {
		t.Fatalf("seen %v", seen)
	}
}

func TestBusyoverCancelBetweenProbes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	n := 0
	_, trace, err := Busyover(ctx, []string{"http://b/", "http://a/"}, func(addr string) IdleProbe {
		n++
		cancel()
		return IdleProbe{Err: errors.New("down")}
	})
	if !errors.Is(err, context.Canceled) || n != 1 {
		t.Fatalf("err=%v n=%d trace=%s", err, n, trace)
	}
	if !containsAll(trace, "http://a/", "down") {
		t.Fatalf("trace %s", trace)
	}
}

func TestOneLineKeepsUTF8(t *testing.T) {
	long := strings.Repeat("你", 80) + "\n尾"
	out := oneLine(long)
	if !utf8.ValidString(out) || len(out) > 200 || strings.Contains(out, "\n") {
		t.Fatalf("len=%d valid=%v %q", len(out), utf8.ValidString(out), out)
	}
	if !strings.HasPrefix(out, "你") || strings.ContainsRune(out, utf8.RuneError) {
		t.Fatalf("cut a character: %q", out)
	}
	dirty := oneLine("ok\xff尾")
	if !utf8.ValidString(dirty) || !strings.Contains(dirty, "ok") || !strings.Contains(dirty, "尾") {
		t.Fatalf("invalid bytes: %q", dirty)
	}
}

func containsAll(s string, parts ...string) bool {
	for _, p := range parts {
		if !strings.Contains(s, p) {
			return false
		}
	}
	return true
}

// spreadAcross treats a missing address as zero so a pile-up on one machine
// is wider than a perfectly even split.
func spreadAcross(m map[string]int, addrs []string) int {
	if len(addrs) == 0 {
		return 0
	}
	min, max := m[addrs[0]], m[addrs[0]]
	for _, addr := range addrs {
		v := m[addr]
		if v < min {
			min = v
		}
		if v > max {
			max = v
		}
	}
	return max - min
}
