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

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
