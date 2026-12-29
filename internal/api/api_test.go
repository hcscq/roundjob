package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/roundjob/roundjob/internal/auth"
	"github.com/roundjob/roundjob/internal/config"
	"github.com/roundjob/roundjob/internal/k8s/cronjob"
	"github.com/roundjob/roundjob/internal/metrics"
	"github.com/roundjob/roundjob/internal/protocol/xxl"
	"github.com/roundjob/roundjob/internal/redisstate"
	"github.com/roundjob/roundjob/internal/scheduler"
	"github.com/roundjob/roundjob/internal/store"
	"github.com/roundjob/roundjob/internal/store/mem"
	"github.com/roundjob/roundjob/internal/stubexec"
	"github.com/roundjob/roundjob/web"
)

func TestConsoleProtocolCallbackAndMenus(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	repo := mem.New()
	st := redisstate.New(rdb, 2*time.Second)
	cfg := config.Config{
		Env: "development", HTTPAddr: ":0", AccessToken: "sekret",
		XXLPrefix: "/xxl-job-admin", TriggerPath: "/run",
		RegistryTTL: 2 * time.Second, TriggerLockTTL: time.Minute,
		ExecutorHTTPTimeout: 2 * time.Second, Timezone: "UTC",
		K8sEnabled: true, InstanceID: "api-test",
		SessionTTL: time.Hour, AdminUser: "admin", AdminPassword: "s3cret-pass",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := auth.Bootstrap(context.Background(), repo, cfg, logger); err != nil {
		t.Fatal(err)
	}
	secret, _ := cfg.EffectiveSessionSecret()
	authn := auth.New(repo, secret, time.Hour)
	exec := xxl.NewClient(cfg.AccessToken, cfg.TriggerPath, cfg.ExecutorHTTPTimeout)
	met := metrics.New()
	sched := scheduler.New(scheduler.Options{
		Repo: repo, Locks: st, Cursors: st, Directory: st, Exec: exec,
		Metrics: met, Logger: logger, Location: time.UTC, LockTTL: cfg.TriggerLockTTL, InstanceID: cfg.InstanceID,
	})
	cs := fake.NewSimpleClientset(&batchv1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Name: "nightly", Namespace: "jobs"},
		Spec: batchv1.CronJobSpec{
			Schedule: "0 2 * * *",
			JobTemplate: batchv1.JobTemplateSpec{Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever, Containers: []corev1.Container{{Name: "c", Image: "busybox"}}},
			}}},
		},
	})
	k8s := cronjob.New(repo, func(store.Cluster) (kubernetes.Interface, error) { return cs, nil })
	srv := New(Dependencies{
		Config: cfg, Logger: logger, Repo: repo, State: st, Sched: sched, K8s: k8s, Metrics: met, Auth: authn,
		XXL: &xxl.Handler{Registry: st, TTL: cfg.RegistryTTL, Token: cfg.AccessToken, Callback: sched, Metrics: met},
	})
	admin := httptest.NewServer(srv.Handler())
	t.Cleanup(admin.Close)
	stub := stubexec.New(admin.URL+"/xxl-job-admin", "sekret")
	ex := httptest.NewServer(stub.Handler())
	t.Cleanup(ex.Close)

	token := login(t, admin.URL, "admin", "s3cret-pass")
	status, _ := do(t, http.MethodPost, admin.URL+"/api/apps", token, map[string]any{
		"appName": "billing", "title": "Billing", "addressType": 0,
	})
	if status != http.StatusCreated {
		t.Fatalf("create app %d", status)
	}
	if err := stubexec.Register(context.Background(), admin.URL+"/xxl-job-admin", "billing", ex.URL+"/", "sekret"); err != nil {
		t.Fatal(err)
	}
	var inst struct {
		Items []struct {
			Address string `json:"address"`
		} `json:"items"`
	}
	getJSON(t, admin.URL+"/api/apps/billing/instances", token, &inst)
	if len(inst.Items) != 1 || !strings.HasPrefix(inst.Items[0].Address, "http") {
		t.Fatalf("instances %+v", inst)
	}

	status, raw := do(t, http.MethodPost, admin.URL+"/api/jobs", token, map[string]any{
		"appName": "billing", "jobDesc": "demo", "cron": "0 0/1 * * * ?",
		"routeStrategy": "APP_ROUND", "blockStrategy": "SERIAL_EXECUTION",
		"executorHandler": "demoJobHandler", "executorParam": "hello",
		"executorTimeout": 0, "failRetryCount": 0, "enabled": false,
	})
	if status != http.StatusCreated {
		t.Fatalf("create job %d %s", status, raw)
	}
	var created store.Job
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	status, raw = do(t, http.MethodPost, admin.URL+"/api/jobs/1/enable", token, map[string]any{})
	if status != 200 {
		t.Fatalf("enable %d %s", status, raw)
	}
	status, raw = do(t, http.MethodPost, admin.URL+"/api/jobs/"+itoa(created.ID)+"/trigger", token, map[string]any{})
	if status != 200 {
		t.Fatalf("trigger %d %s", status, raw)
	}
	var logRow store.JobLog
	if err := json.Unmarshal(raw, &logRow); err != nil {
		t.Fatal(err)
	}
	if logRow.TriggerCode != 200 || logRow.ExecutorAddress == "" {
		t.Fatalf("trigger result %+v", logRow)
	}
	runs := stub.Runs()
	if len(runs) != 1 || runs[0].ExecutorHandler != "demoJobHandler" || runs[0].ExecutorParams != "hello" || runs[0].LogDateTime == 0 {
		t.Fatalf("stub runs %+v", runs)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		getJSON(t, admin.URL+"/api/logs/"+itoa(logRow.ID), token, &logRow)
		if logRow.HandleCode == 200 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("callback not applied: %+v", logRow)
		}
		time.Sleep(30 * time.Millisecond)
	}

	mr.FastForward(3 * time.Second)
	getJSON(t, admin.URL+"/api/apps/billing/instances", token, &inst)
	if len(inst.Items) != 0 {
		t.Fatalf("expected TTL expiry, still %+v", inst.Items)
	}

	hash, err := bcrypt.GenerateFromPassword([]byte("viewer-pass"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateUser(context.Background(), "viewer", string(hash), "VIEWER"); err != nil {
		t.Fatal(err)
	}
	vtoken := login(t, admin.URL, "viewer", "viewer-pass")
	status, _ = do(t, http.MethodPost, admin.URL+"/api/jobs", vtoken, map[string]any{
		"appName": "billing", "jobDesc": "nope", "cron": "0 0 * * * ?",
		"routeStrategy": "RANDOM", "executorHandler": "x",
	})
	if status != http.StatusForbidden {
		t.Fatalf("viewer write status %d", status)
	}

	status, _ = do(t, http.MethodPost, admin.URL+"/k8s/clusters", token, map[string]any{
		"name": "dev", "kubeconfigPath": "/var/run/roundjob/kubeconfig", "namespaceAllowlist": "jobs", "token": "super-secret",
	})
	if status != http.StatusBadRequest {
		t.Fatalf("secret should be rejected, got %d", status)
	}
	status, raw = do(t, http.MethodPost, admin.URL+"/k8s/clusters", token, map[string]any{
		"name": "dev", "kubeconfigPath": "/var/run/roundjob/kubeconfig", "namespaceAllowlist": "jobs",
	})
	if status != http.StatusCreated {
		t.Fatalf("cluster %d %s", status, raw)
	}
	var listed struct {
		Items []cronjob.View `json:"items"`
	}
	getJSON(t, admin.URL+"/k8s/cronjobs?cluster=dev&namespace=jobs", token, &listed)
	if len(listed.Items) != 1 || listed.Items[0].Name != "nightly" {
		t.Fatalf("cronjobs %+v", listed.Items)
	}
	status, _ = do(t, http.MethodPost, admin.URL+"/k8s/cronjobs/dev/jobs/nightly/suspend", token, map[string]any{})
	if status != 200 {
		t.Fatalf("suspend %d", status)
	}
	status, raw = do(t, http.MethodPost, admin.URL+"/k8s/cronjobs/dev/jobs/nightly/trigger", token, map[string]any{})
	var triggered struct {
		JobName string `json:"jobName"`
	}
	if status != http.StatusCreated || json.Unmarshal(raw, &triggered) != nil || triggered.JobName == "" {
		t.Fatalf("k8s trigger %d %s", status, raw)
	}

	indexHTML, err := web.FS.ReadFile("index.html")
	if err != nil || !bytes.Contains(indexHTML, []byte(`<div id="root">`)) {
		t.Fatalf("embedded index.html missing root mount: err=%v body=%s", err, indexHTML)
	}
	var jsText strings.Builder
	if err := fs.WalkDir(web.FS, ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(p, ".js") {
			return walkErr
		}
		b, rErr := web.FS.ReadFile(p)
		if rErr != nil {
			return rErr
		}
		jsText.Write(b)
		return nil
	}); err != nil {
		t.Fatalf("walk embedded js: %v", err)
	}
	text := jsText.String()
	if !strings.Contains(text, "执行器任务") || !strings.Contains(text, "集群 CronJob") {
		t.Fatal("console is missing the two top-level menus")
	}
	spec, err := http.Get(admin.URL + "/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	defer spec.Body.Close()
	body, _ := io.ReadAll(spec.Body)
	if !bytes.Contains(body, []byte("/k8s/cronjobs")) || !bytes.Contains(body, []byte("logDateTim")) {
		t.Fatalf("openapi missing contract fields: %s", body[:min(200, len(body))])
	}
	ready, err := http.Get(admin.URL + "/readyz")
	if err != nil || ready.StatusCode != 200 {
		t.Fatalf("ready %v", err)
	}
	ready.Body.Close()
}

func login(t *testing.T, base, user, pass string) string {
	t.Helper()
	status, raw := do(t, http.MethodPost, base+"/api/login", "", map[string]any{"username": user, "password": pass})
	if status != 200 {
		t.Fatalf("login %d %s", status, raw)
	}
	var resp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || resp.Token == "" {
		t.Fatal(err)
	}
	return resp.Token
}

func do(t *testing.T, method, url, token string, body any) (int, []byte) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req, err := http.NewRequest(method, url, &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, raw
}

func getJSON(t *testing.T, url, token string, dst any) {
	t.Helper()
	status, raw := do(t, http.MethodGet, url, token, nil)
	if status != 200 {
		t.Fatalf("GET %s %d %s", url, status, raw)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatalf("json %s: %v", raw, err)
	}
}

func itoa(n int64) string {
	return strings.TrimPrefix(strings.Replace(jsonNumber(n), " ", "", -1), "")
}

func jsonNumber(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestListLogsStatusFilter(t *testing.T) {
	repo := mem.New()
	cfg := config.Config{
		Env: "development", HTTPAddr: ":0", AccessToken: "sekret",
		Timezone: "UTC", InstanceID: "api-status-test",
		SessionTTL: time.Hour, AdminUser: "admin", AdminPassword: "s3cret-pass",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := auth.Bootstrap(context.Background(), repo, cfg, logger); err != nil {
		t.Fatal(err)
	}
	secret, _ := cfg.EffectiveSessionSecret()
	authn := auth.New(repo, secret, time.Hour)
	srv := New(Dependencies{Config: cfg, Logger: logger, Repo: repo, Metrics: metrics.New(), Auth: authn})
	admin := httptest.NewServer(srv.Handler())
	t.Cleanup(admin.Close)

	now := time.Now().UTC()
	baseMs := now.UnixMilli()
	seed := []store.JobLog{
		{
			JobID: 1, AppName: "app-a", ExecutorHandler: "h-ok",
			TriggerTime: now, TriggerTimeMs: baseMs + 1,
			TriggerCode: 200, TriggerMsg: "ok", HandleCode: 200, HandleMsg: "done",
		},
		{
			JobID: 2, AppName: "app-a", ExecutorHandler: "h-run",
			TriggerTime: now, TriggerTimeMs: baseMs + 2,
			TriggerCode: 200, TriggerMsg: "dispatched", HandleCode: 0,
		},
		{
			JobID: 3, AppName: "app-a", ExecutorHandler: "h-trig-fail",
			TriggerTime: now, TriggerTimeMs: baseMs + 3,
			TriggerCode: 500, TriggerMsg: "no online node", HandleCode: 0,
		},
		{
			JobID: 4, AppName: "app-a", ExecutorHandler: "h-exec-fail",
			TriggerTime: now, TriggerTimeMs: baseMs + 4,
			TriggerCode: 200, TriggerMsg: "ok", HandleCode: 500, HandleMsg: "boom",
		},
		{
			JobID: 5, AppName: "app-a", ExecutorHandler: "h-timeout",
			TriggerTime: now, TriggerTimeMs: baseMs + 5,
			TriggerCode: 200, TriggerMsg: "ok", HandleCode: 502, HandleMsg: "execution timeout",
		},
	}
	var seeded []store.JobLog
	for _, row := range seed {
		inserted, err := repo.InsertLog(context.Background(), row)
		if err != nil {
			t.Fatal(err)
		}
		seeded = append(seeded, inserted)
	}

	token := login(t, admin.URL, "admin", "s3cret-pass")

	type listResp struct {
		Items []store.JobLog `json:"items"`
		Total int            `json:"total"`
	}
	checkIDs := func(query string, want []int64) {
		t.Helper()
		var resp listResp
		getJSON(t, admin.URL+"/api/logs?"+query, token, &resp)
		if resp.Total != len(want) || len(resp.Items) != len(want) {
			t.Fatalf("%s: want %d items (%v), got total=%d len=%d", query, len(want), want, resp.Total, len(resp.Items))
		}
		got := make([]int64, len(resp.Items))
		for i, it := range resp.Items {
			got[i] = it.ID
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s: want IDs %v, got %v", query, want, got)
			}
		}
	}

	checkIDs("status=failed", []int64{seeded[4].ID, seeded[3].ID, seeded[2].ID})
	checkIDs("status=running", []int64{seeded[1].ID})
	checkIDs("status=success", []int64{seeded[0].ID})
	checkIDs("handleCode=502", []int64{seeded[4].ID})
	checkIDs("triggerCode=500", []int64{seeded[2].ID})

	st, raw := do(t, http.MethodGet, admin.URL+"/api/logs?status=bogus", token, nil)
	if st != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid status, got %d %s", st, raw)
	}

	var statsResp struct {
		Failures24h int `json:"failures24h"`
	}
	getJSON(t, admin.URL+"/api/stats", token, &statsResp)
	if statsResp.Failures24h != 3 {
		t.Fatalf("expected failures24h=3, got %d", statsResp.Failures24h)
	}
}

func TestLogsAndAuditTimeRangeFilter(t *testing.T) {
	repo := mem.New()
	cfg := config.Config{
		Env: "development", HTTPAddr: ":0", AccessToken: "sekret",
		Timezone: "Asia/Shanghai", InstanceID: "api-time-filter-test",
		SessionTTL: time.Hour, AdminUser: "admin", AdminPassword: "s3cret-pass",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := auth.Bootstrap(context.Background(), repo, cfg, logger); err != nil {
		t.Fatal(err)
	}
	secret, _ := cfg.EffectiveSessionSecret()
	authn := auth.New(repo, secret, time.Hour)
	srv := New(Dependencies{Config: cfg, Logger: logger, Repo: repo, Metrics: metrics.New(), Auth: authn})
	admin := httptest.NewServer(srv.Handler())
	t.Cleanup(admin.Close)

	loc, _ := time.LoadLocation("Asia/Shanghai")
	t1 := time.Date(2026, 12, 10, 10, 0, 0, 0, loc).UTC()
	t2 := time.Date(2026, 12, 12, 14, 0, 0, 0, loc).UTC()
	t3 := time.Date(2026, 12, 15, 22, 30, 0, 0, loc).UTC()

	for i, ts := range []time.Time{t1, t2, t3} {
		if _, err := repo.InsertLog(context.Background(), store.JobLog{
			JobID: 10, AppName: "app-t", ExecutorHandler: "h",
			TriggerTime: ts, TriggerTimeMs: ts.UnixMilli() + int64(i),
			TriggerCode: 200, HandleCode: 200,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.InsertAuditLog(context.Background(), store.AuditLog{
			OccurredAt: ts, ActorSubject: "local:admin", ActorRole: "ADMIN",
			Action: "job.trigger", ResourceType: "job", ResourceID: "10", AppName: "app-t", Outcome: "SUCCESS",
		}); err != nil {
			t.Fatal(err)
		}
	}

	token := login(t, admin.URL, "admin", "s3cret-pass")

	var logsResp struct {
		Items []store.JobLog `json:"items"`
		Total int            `json:"total"`
	}
	getJSON(t, admin.URL+"/api/logs?startTime=2026-12-12&endTime=2026-12-15", token, &logsResp)
	if logsResp.Total != 2 || len(logsResp.Items) != 2 {
		t.Fatalf("expected 2 logs between 2026-12-12 and 2026-12-15, got total=%d len=%d", logsResp.Total, len(logsResp.Items))
	}

	getJSON(t, admin.URL+"/api/logs?startTime="+t2.Add(-time.Minute).Format(time.RFC3339)+"&endTime="+t2.Add(time.Minute).Format(time.RFC3339), token, &logsResp)
	if logsResp.Total != 1 {
		t.Fatalf("expected 1 log in RFC3339 window, got %d", logsResp.Total)
	}

	var auditResp struct {
		Items []store.AuditLog `json:"items"`
		Total int              `json:"total"`
	}
	getJSON(t, admin.URL+"/api/audit-logs?startTime=2026-12-10&endTime=2026-12-12", token, &auditResp)
	if auditResp.Total != 2 {
		t.Fatalf("expected 2 audit logs in range, got %d", auditResp.Total)
	}

	for _, badURL := range []string{
		admin.URL + "/api/logs?startTime=bad-date",
		admin.URL + "/api/logs?startTime=2026-12-15&endTime=2026-12-10",
		admin.URL + "/api/audit-logs?endTime=not-a-date",
		admin.URL + "/api/audit-logs?startTime=2026-12-15&endTime=2026-12-10",
	} {
		st, _ := do(t, http.MethodGet, badURL, token, nil)
		if st != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", badURL, st)
		}
	}
}

func TestJobTrendsEndpointAndAuthz(t *testing.T) {
	repo := mem.New()
	cfg := config.Config{
		Env: "development", HTTPAddr: ":0", AccessToken: "sekret",
		Timezone: "UTC", InstanceID: "api-trends-test",
		SessionTTL: time.Hour, AdminUser: "admin", AdminPassword: "s3cret-pass",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := auth.Bootstrap(context.Background(), repo, cfg, logger); err != nil {
		t.Fatal(err)
	}
	secret, _ := cfg.EffectiveSessionSecret()
	authn := auth.New(repo, secret, time.Hour)
	srv := New(Dependencies{Config: cfg, Logger: logger, Repo: repo, Metrics: metrics.New(), Auth: authn})
	admin := httptest.NewServer(srv.Handler())
	t.Cleanup(admin.Close)

	if _, err := repo.CreateApp(context.Background(), store.App{AppName: "billing", Title: "Billing"}); err != nil {
		t.Fatal(err)
	}
	jobA, err := repo.CreateJob(context.Background(), store.Job{
		AppName: "billing", JobDesc: "job-a", Cron: "0 0 * * * ?", RouteStrategy: "APP_ROUND", ExecutorHandler: "hA",
	})
	if err != nil {
		t.Fatal(err)
	}
	jobB, err := repo.CreateJob(context.Background(), store.Job{
		AppName: "billing", JobDesc: "job-b", Cron: "0 0 * * * ?", RouteStrategy: "APP_ROUND", ExecutorHandler: "hB",
	})
	if err != nil {
		t.Fatal(err)
	}

	shLoc, _ := time.LoadLocation("Asia/Shanghai")
	// Use explicit dates inside 2026-12-20 .. 2026-12-22 Asia/Shanghai and also recent logs for 24h/7d tests.
	// At 2026-12-21 01:00:00+08:00, UTC is 2026-12-20 17:00:00Z!
	d1 := time.Date(2026, 12, 21, 1, 0, 0, 0, shLoc)
	d2 := time.Date(2026, 12, 21, 14, 0, 0, 0, shLoc)
	d3 := time.Date(2026, 12, 22, 9, 0, 0, 0, shLoc)

	now := time.Now().UTC().Truncate(time.Hour)
	seedLog := func(jobID int64, trig time.Time, durMs int64, tCode, hCode int) {
		var hTime *time.Time
		if durMs >= 0 {
			ht := trig.Add(time.Duration(durMs) * time.Millisecond)
			hTime = &ht
		}
		if _, err := repo.InsertLog(context.Background(), store.JobLog{
			JobID: jobID, AppName: "billing", ExecutorHandler: "h",
			TriggerTime: trig, TriggerTimeMs: trig.UnixMilli() + jobID*100 + int64(tCode+hCode) + durMs,
			TriggerCode: tCode, HandleTime: hTime, HandleCode: hCode,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Custom range Asia/Shanghai test logs on Job A:
	// 3 successes (1000ms, 3000ms, 5000ms), 1 handle fail (2000ms), 1 timeout (10000ms), 1 trigger fail (no handleTime), 1 running (no handleTime)
	seedLog(jobA.ID, d1, 1000, 200, 200)
	seedLog(jobA.ID, d1.Add(10*time.Minute), 3000, 200, 200)
	seedLog(jobA.ID, d2, 5000, 200, 200)
	seedLog(jobA.ID, d2.Add(5*time.Minute), 2000, 200, 500)
	seedLog(jobA.ID, d3, 10000, 200, 502)
	seedLog(jobA.ID, d3.Add(time.Minute), -1, 500, 0)
	seedLog(jobA.ID, d3.Add(2*time.Minute), -1, 200, 0)
	// Noise on Job B in same window (must NOT leak into Job A!)
	seedLog(jobB.ID, d1, 99999, 200, 200)

	// Recent logs for preset 24h / 7d tests on Job A:
	seedLog(jobA.ID, now.Add(-2*time.Hour), 1500, 200, 200)
	seedLog(jobA.ID, now.Add(-1*time.Hour), 2500, 200, 500)

	adminTok := login(t, admin.URL, "admin", "s3cret-pass")

	type trendResp struct {
		JobID       int64  `json:"jobId"`
		Range       string `json:"range"`
		Granularity string `json:"granularity"`
		Timezone    string `json:"timezone"`
		Summary     struct {
			TotalCount         int      `json:"totalCount"`
			SuccessCount       int      `json:"successCount"`
			FailedCount        int      `json:"failedCount"`
			RunningCount       int      `json:"runningCount"`
			TimeoutCount       int      `json:"timeoutCount"`
			TriggerFailedCount int      `json:"triggerFailedCount"`
			HandleFailedCount  int      `json:"handleFailedCount"`
			CompletedCount     int      `json:"completedCount"`
			SuccessRate        *float64 `json:"successRate"`
			AvgDurationMs      *float64 `json:"avgDurationMs"`
			P50DurationMs      *float64 `json:"p50DurationMs"`
			P95DurationMs      *float64 `json:"p95DurationMs"`
			MinDurationMs      *float64 `json:"minDurationMs"`
			MaxDurationMs      *float64 `json:"maxDurationMs"`
		} `json:"summary"`
		Buckets []struct {
			Label        string `json:"label"`
			TotalCount   int    `json:"totalCount"`
			SuccessCount int    `json:"successCount"`
			FailedCount  int    `json:"failedCount"`
			RunningCount int    `json:"runningCount"`
		} `json:"buckets"`
	}

	// 1. Custom range with Asia/Shanghai timezone check (2026-12-21..2026-12-22 -> auto=hour (48h), granularity=day -> 2 day buckets)
	var customAuto trendResp
	getJSON(t, admin.URL+"/api/jobs/"+itoa(jobA.ID)+"/trends?startTime=2026-12-21&endTime=2026-12-22&tz=Asia/Shanghai", adminTok, &customAuto)
	if customAuto.Range != "custom" || customAuto.Granularity != "hour" || customAuto.Timezone != "Asia/Shanghai" || len(customAuto.Buckets) != 48 {
		t.Fatalf("unexpected custom auto trend metadata: gran=%s len=%d", customAuto.Granularity, len(customAuto.Buckets))
	}

	var custom trendResp
	getJSON(t, admin.URL+"/api/jobs/"+itoa(jobA.ID)+"/trends?startTime=2026-12-21&endTime=2026-12-22&granularity=day&tz=Asia/Shanghai", adminTok, &custom)
	if custom.Range != "custom" || custom.Granularity != "day" || custom.Timezone != "Asia/Shanghai" {
		t.Fatalf("unexpected custom trend metadata: %+v", custom)
	}
	if len(custom.Buckets) != 2 {
		t.Fatalf("expected 2 daily buckets for 2026-12-21..2026-12-22, got %d", len(custom.Buckets))
	}
	if custom.Buckets[0].Label != "12-21" || custom.Buckets[0].TotalCount != 4 || custom.Buckets[0].SuccessCount != 3 || custom.Buckets[0].FailedCount != 1 {
		t.Fatalf("unexpected bucket[0] (12-21 Asia/Shanghai): %+v", custom.Buckets[0])
	}
	if custom.Buckets[1].Label != "12-22" || custom.Buckets[1].TotalCount != 3 || custom.Buckets[1].FailedCount != 2 || custom.Buckets[1].RunningCount != 1 {
		t.Fatalf("unexpected bucket[1] (12-22 Asia/Shanghai): %+v", custom.Buckets[1])
	}
	s := custom.Summary
	if s.TotalCount != 7 || s.SuccessCount != 3 || s.FailedCount != 3 || s.RunningCount != 1 ||
		s.TimeoutCount != 1 || s.TriggerFailedCount != 1 || s.HandleFailedCount != 1 || s.CompletedCount != 5 {
		t.Fatalf("unexpected summary counts: %+v", s)
	}
	if s.SuccessRate == nil || *s.SuccessRate != 50 {
		t.Fatalf("expected successRate=50, got %v", s.SuccessRate)
	}
	// Completed durations sorted: [1000, 2000, 3000, 5000, 10000] -> avg=4200, p50=3000, p95=9000, min=1000, max=10000
	if s.AvgDurationMs == nil || *s.AvgDurationMs != 4200 ||
		s.P50DurationMs == nil || *s.P50DurationMs != 3000 ||
		s.P95DurationMs == nil || *s.P95DurationMs != 9000 ||
		s.MinDurationMs == nil || *s.MinDurationMs != 1000 ||
		s.MaxDurationMs == nil || *s.MaxDurationMs != 10000 {
		t.Fatalf("unexpected duration summary: avg=%v p50=%v p95=%v min=%v max=%v",
			s.AvgDurationMs, s.P50DurationMs, s.P95DurationMs, s.MinDurationMs, s.MaxDurationMs)
	}

	// 1b. Exact bucket boundary RFC3339 endTime must NOT generate a phantom 1ms trailing bucket,
	// and non-boundary .999 endTime includes that day without spilling into the next bucket.
	var exactDay trendResp
	getJSON(t, admin.URL+"/api/jobs/"+itoa(jobA.ID)+"/trends?startTime=2026-12-21T00:00:00%2B08:00&endTime=2026-12-22T00:00:00%2B08:00&granularity=day&tz=Asia/Shanghai", adminTok, &exactDay)
	if len(exactDay.Buckets) != 1 || exactDay.Buckets[0].Label != "12-21" || exactDay.Summary.TotalCount != 4 {
		t.Fatalf("expected 1 day bucket with 4 logs for exact midnight boundary, got len=%d total=%d buckets=%+v", len(exactDay.Buckets), exactDay.Summary.TotalCount, exactDay.Buckets)
	}
	var exactHour trendResp
	getJSON(t, admin.URL+"/api/jobs/"+itoa(jobA.ID)+"/trends?startTime=2026-12-21T01:00:00%2B08:00&endTime=2026-12-21T03:00:00%2B08:00&granularity=hour&tz=Asia/Shanghai", adminTok, &exactHour)
	if len(exactHour.Buckets) != 2 || exactHour.Buckets[0].Label != "01:00" || exactHour.Buckets[1].Label != "02:00" {
		t.Fatalf("expected exactly 2 hourly buckets (01:00, 02:00), got %+v", exactHour.Buckets)
	}
	var inclusiveMsDay trendResp
	getJSON(t, admin.URL+"/api/jobs/"+itoa(jobA.ID)+"/trends?startTime=2026-12-21T00:00:00%2B08:00&endTime=2026-12-21T23:59:59.999%2B08:00&granularity=day&tz=Asia/Shanghai", adminTok, &inclusiveMsDay)
	if len(inclusiveMsDay.Buckets) != 1 || inclusiveMsDay.Buckets[0].Label != "12-21" || inclusiveMsDay.Summary.TotalCount != 4 {
		t.Fatalf("expected 1 day bucket with 4 logs for .999 boundary, got len=%d total=%d buckets=%+v", len(inclusiveMsDay.Buckets), inclusiveMsDay.Summary.TotalCount, inclusiveMsDay.Buckets)
	}

	// 2. Preset 24h & 7d
	var h24 trendResp
	getJSON(t, admin.URL+"/api/jobs/"+itoa(jobA.ID)+"/trends?range=24h", adminTok, &h24)
	if h24.Granularity != "hour" || len(h24.Buckets) != 24 || h24.Summary.TotalCount < 2 {
		t.Fatalf("unexpected 24h trend: gran=%s len=%d total=%d", h24.Granularity, len(h24.Buckets), h24.Summary.TotalCount)
	}
	var d7 trendResp
	getJSON(t, admin.URL+"/api/jobs/"+itoa(jobA.ID)+"/trends?range=7d", adminTok, &d7)
	if d7.Granularity != "day" || len(d7.Buckets) != 7 || d7.Summary.TotalCount < 2 {
		t.Fatalf("unexpected 7d trend: gran=%s len=%d total=%d", d7.Granularity, len(d7.Buckets), d7.Summary.TotalCount)
	}

	// 3. Invalid parameters return 400
	for _, bad := range []string{
		admin.URL + "/api/jobs/" + itoa(jobA.ID) + "/trends?range=1y",
		admin.URL + "/api/jobs/" + itoa(jobA.ID) + "/trends?range=30d&granularity=hour",
		admin.URL + "/api/jobs/" + itoa(jobA.ID) + "/trends?tz=Mars/Olympus",
		admin.URL + "/api/jobs/" + itoa(jobA.ID) + "/trends?tz=Local",
		admin.URL + "/api/jobs/" + itoa(jobA.ID) + "/trends?endTime=2026-12-22",
	} {
		st, _ := do(t, http.MethodGet, bad, adminTok, nil)
		if st != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", bad, st)
		}
	}

	// 4. RBAC & 404 checks
	vHash, _ := bcrypt.GenerateFromPassword([]byte("viewer-pass"), bcrypt.MinCost)
	if err := repo.CreateUser(context.Background(), "viewer", string(vHash), "VIEWER"); err != nil {
		t.Fatal(err)
	}
	viewerTok := login(t, admin.URL, "viewer", "viewer-pass")
	st, _ := do(t, http.MethodGet, admin.URL+"/api/jobs/"+itoa(jobA.ID)+"/trends?range=7d", viewerTok, nil)
	if st != http.StatusOK {
		t.Fatalf("expected VIEWER read access 200, got %d", st)
	}

	pHash, _ := bcrypt.GenerateFromPassword([]byte("pend-pass"), bcrypt.MinCost)
	if err := repo.CreateUser(context.Background(), "pending_u", string(pHash), "PENDING"); err != nil {
		t.Fatal(err)
	}
	pendTok := login(t, admin.URL, "pending_u", "pend-pass")
	st, _ = do(t, http.MethodGet, admin.URL+"/api/jobs/"+itoa(jobA.ID)+"/trends?range=7d", pendTok, nil)
	if st != http.StatusForbidden {
		t.Fatalf("expected PENDING access 403, got %d", st)
	}

	st, _ = do(t, http.MethodGet, admin.URL+"/api/jobs/99999/trends", adminTok, nil)
	if st != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown job, got %d", st)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
