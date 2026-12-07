package router

import (
	"context"
	"testing"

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
