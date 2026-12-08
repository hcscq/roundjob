package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/roundjob/roundjob/internal/auth"
	"github.com/roundjob/roundjob/internal/config"
	"github.com/roundjob/roundjob/internal/metrics"
	"github.com/roundjob/roundjob/internal/protocol/xxl"
	"github.com/roundjob/roundjob/internal/redisstate"
	"github.com/roundjob/roundjob/internal/scheduler"
	"github.com/roundjob/roundjob/internal/store"
	"github.com/roundjob/roundjob/internal/store/mem"
	"github.com/roundjob/roundjob/internal/stubexec"
)

func TestAPIBusyoverPrefersIdleExecutor(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	repo := mem.New()
	st := redisstate.New(rdb, time.Minute)
	cfg := config.Config{
		Env: "development", HTTPAddr: ":0", AccessToken: "sekret",
		XXLPrefix: "/xxl-job-admin", TriggerPath: "/run",
		RegistryTTL: time.Minute, TriggerLockTTL: time.Minute,
		ExecutorHTTPTimeout: 2 * time.Second, Timezone: "UTC",
		K8sEnabled: false, InstanceID: "busyover-api",
		SessionTTL: time.Hour, AdminUser: "admin", AdminPassword: "s3cret-pass",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := auth.Bootstrap(context.Background(), repo, cfg, logger); err != nil {
		t.Fatal(err)
	}
	secret, _ := cfg.EffectiveSessionSecret()
	exec := xxl.NewClient(cfg.AccessToken, cfg.TriggerPath, cfg.ExecutorHTTPTimeout)
	met := metrics.New()
	sched := scheduler.New(scheduler.Options{
		Repo: repo, Locks: st, Cursors: st, Directory: st, Exec: exec,
		Metrics: met, Logger: logger, Location: time.UTC, LockTTL: cfg.TriggerLockTTL, InstanceID: cfg.InstanceID,
	})
	srv := New(Dependencies{
		Config: cfg, Logger: logger, Repo: repo, State: st, Sched: sched, Metrics: met,
		Auth: auth.New(repo, secret, time.Hour),
		XXL:  &xxl.Handler{Registry: st, TTL: cfg.RegistryTTL, Token: cfg.AccessToken, Callback: sched, Metrics: met},
	})
	admin := httptest.NewServer(srv.Handler())
	t.Cleanup(admin.Close)

	type node struct {
		addr string
		ex   *stubexec.Executor
	}
	var nodes []node
	for i := 0; i < 2; i++ {
		ex := stubexec.New(admin.URL+"/xxl-job-admin", cfg.AccessToken)
		es := httptest.NewServer(ex.Handler())
		t.Cleanup(es.Close)
		nodes = append(nodes, node{addr: es.URL + "/", ex: ex})
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].addr < nodes[j].addr })

	token := login(t, admin.URL, "admin", "s3cret-pass")
	for _, path := range []string{"/k8s/clusters", "/k8s/clusters/dev", "/k8s/cronjobs"} {
		status, raw := do(t, http.MethodGet, admin.URL+path, token, nil)
		if status != http.StatusServiceUnavailable || !strings.Contains(string(raw), "disabled") {
			t.Fatalf("%s status %d body %s", path, status, raw)
		}
	}
	if status, raw := do(t, http.MethodPost, admin.URL+"/k8s/clusters", token, map[string]any{"name": "dev"}); status != http.StatusServiceUnavailable {
		t.Fatalf("create cluster %d %s", status, raw)
	}
	status, raw := do(t, http.MethodPost, admin.URL+"/api/apps", token, map[string]any{
		"appName": "billing", "title": "Billing", "addressType": 0,
	})
	if status != http.StatusCreated {
		t.Fatalf("app %d %s", status, raw)
	}
	for _, n := range nodes {
		if err := stubexec.Register(context.Background(), admin.URL+"/xxl-job-admin", "billing", n.addr, cfg.AccessToken); err != nil {
			t.Fatal(err)
		}
	}

	status, raw = do(t, http.MethodPost, admin.URL+"/api/jobs", token, map[string]any{
		"appName": "billing", "jobDesc": "busyover", "cron": "0 0 0 1 1 ?",
		"routeStrategy": "busyover", "blockStrategy": "SERIAL_EXECUTION",
		"executorHandler": "demoJobHandler", "executorParam": "one",
		"executorTimeout": 0, "failRetryCount": 0, "enabled": false,
	})
	if status != http.StatusCreated {
		t.Fatalf("job %d %s", status, raw)
	}
	var created store.Job
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	if created.RouteStrategy != "BUSYOVER" || created.ID == 0 {
		t.Fatalf("stored %+v", created)
	}
	nodes[0].ex.SetBusy(created.ID, true)

	status, raw = do(t, http.MethodPost, admin.URL+"/api/jobs/"+itoa(created.ID)+"/trigger", token, map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("trigger %d %s", status, raw)
	}
	var row store.JobLog
	if err := json.Unmarshal(raw, &row); err != nil {
		t.Fatal(err)
	}
	if row.TriggerCode != xxl.CodeSuccess || row.ExecutorAddress != strings.TrimRight(nodes[1].addr, "/") || row.RouteStrategy != "BUSYOVER" {
		t.Fatalf("%+v", row)
	}
	if len(nodes[0].ex.Runs()) != 0 || len(nodes[1].ex.Runs()) != 1 {
		t.Fatalf("runs busy=%d idle=%d", len(nodes[0].ex.Runs()), len(nodes[1].ex.Runs()))
	}

	nodes[1].ex.SetBusy(created.ID, true)
	status, raw = do(t, http.MethodPost, admin.URL+"/api/jobs/"+itoa(created.ID)+"/trigger", token, map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("second trigger %d %s", status, raw)
	}
	if err := json.Unmarshal(raw, &row); err != nil {
		t.Fatal(err)
	}
	if row.TriggerCode != xxl.CodeFail || row.ExecutorAddress != "" || !strings.Contains(row.TriggerMsg, "no idle executor") {
		t.Fatalf("%+v", row)
	}
	if len(nodes[0].ex.Runs()) != 0 || len(nodes[1].ex.Runs()) != 1 {
		t.Fatalf("busy route called /run: %d %d", len(nodes[0].ex.Runs()), len(nodes[1].ex.Runs()))
	}
}
