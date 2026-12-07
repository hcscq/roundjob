package scheduler

import (
	"context"
	"net/http/httptest"
	"sort"
	"strings"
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
	"github.com/roundjob/roundjob/internal/stubexec"
)

func TestBusyoverHTTPSkipsDeadAddress(t *testing.T) {
	nodes := []*stubNode{newStub(t), newStub(t)}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].url < nodes[j].url })
	nodes[0].close()

	sched, repo := manualSched(t, []string{nodes[0].url, nodes[1].url})
	ctx := context.Background()
	j := mustJob(t, repo, job.RouteBusyover)
	res, err := sched.Fire(ctx, j, time.Now(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Log.TriggerCode != xxl.CodeSuccess || res.Log.ExecutorAddress != nodes[1].url {
		t.Fatalf("%+v", res.Log)
	}
	if !strings.Contains(res.Log.TriggerMsg, "idleBeat failed") || !strings.Contains(res.Log.TriggerMsg, nodes[0].url) {
		t.Fatalf("msg %s", res.Log.TriggerMsg)
	}
	if len(nodes[0].ex.Runs()) != 0 || len(nodes[1].ex.Runs()) != 1 || nodes[1].ex.Runs()[0].JobID != j.ID {
		t.Fatalf("dead=%d live=%+v", len(nodes[0].ex.Runs()), nodes[1].ex.Runs())
	}
}

func TestBusyoverHTTPPrefersIdleStub(t *testing.T) {
	nodes := []*stubNode{newStub(t), newStub(t)}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].url < nodes[j].url })
	sched, repo := manualSched(t, []string{nodes[0].url, nodes[1].url})
	ctx := context.Background()
	j := mustJob(t, repo, job.RouteBusyover)
	nodes[0].ex.SetBusy(j.ID, true)

	res, err := sched.Fire(ctx, j, time.Now(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Log.TriggerCode != xxl.CodeSuccess || res.Log.ExecutorAddress != nodes[1].url {
		t.Fatalf("%+v", res.Log)
	}
	if len(nodes[0].ex.Runs()) != 0 || len(nodes[1].ex.Runs()) != 1 {
		t.Fatalf("busy runs=%d idle runs=%d", len(nodes[0].ex.Runs()), len(nodes[1].ex.Runs()))
	}

	nodes[1].ex.SetBusy(j.ID, true)
	blocked, err := sched.Fire(ctx, j, time.Now().Add(time.Second), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if blocked.Log.TriggerCode != xxl.CodeFail || blocked.Log.ExecutorAddress != "" {
		t.Fatalf("%+v", blocked.Log)
	}
	if !strings.Contains(blocked.Log.TriggerMsg, "no idle executor") || !strings.Contains(blocked.Log.TriggerMsg, "job is running") {
		t.Fatalf("msg %s", blocked.Log.TriggerMsg)
	}
	if len(nodes[0].ex.Runs()) != 0 || len(nodes[1].ex.Runs()) != 1 {
		t.Fatalf("second fire must not call /run: %d %d", len(nodes[0].ex.Runs()), len(nodes[1].ex.Runs()))
	}
}

type stubNode struct {
	url string
	ex  *stubexec.Executor
	srv *httptest.Server
}

func newStub(t *testing.T) *stubNode {
	t.Helper()
	ex := stubexec.New("", "")
	srv := httptest.NewServer(ex.Handler())
	t.Cleanup(srv.Close)
	return &stubNode{url: srv.URL, ex: ex, srv: srv}
}

func (n *stubNode) close() { n.srv.Close() }

func manualSched(t *testing.T, addrs []string) (*Scheduler, *mem.Store) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	st := redisstate.New(rdb, time.Minute)
	repo := mem.New()
	if _, err := repo.CreateApp(context.Background(), store.App{
		AppName: "billing", Title: "Billing", AddressType: job.AddressManual,
		AddressList: strings.Join(addrs, ","),
	}); err != nil {
		t.Fatal(err)
	}
	client := xxl.NewClient("", "/run", 2*time.Second)
	sched := New(Options{
		Repo: repo, Locks: st, Cursors: st, Directory: st, Exec: client,
		Metrics: metrics.New(), Location: time.UTC, LockTTL: time.Minute, InstanceID: "http-test",
	})
	return sched, repo
}

func mustJob(t *testing.T, repo *mem.Store, strategy string) store.Job {
	t.Helper()
	j, err := repo.CreateJob(context.Background(), store.Job{
		AppName: "billing", JobDesc: "busyover", Cron: "0 0 0 * * ?",
		RouteStrategy: strategy, BlockStrategy: job.BlockSerial,
		ExecutorHandler: "demo", GlueType: job.GlueBean, MisfireStrategy: job.MisfireDoNothing,
		Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return j
}
