package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	kubeDir := t.TempDir()
	cfg := config.Config{
		Env: "development", HTTPAddr: ":0", AccessToken: "sekret",
		XXLPrefix: "/xxl-job-admin", TriggerPath: "/run",
		RegistryTTL: 2 * time.Second, TriggerLockTTL: time.Minute,
		ExecutorHTTPTimeout: 2 * time.Second, Timezone: "UTC",
		K8sEnabled: true, InstanceID: "api-test",
		K8sNamespaceAllowlist: "*", K8sKubeconfigDir: kubeDir,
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
	k8s := cronjob.New(repo, func(store.Cluster) (kubernetes.Interface, error) { return cs, nil }, cfg.K8sNamespaceAllowlist)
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

	kubeconfig := filepath.Join(kubeDir, "kubeconfig")
	status, _ = do(t, http.MethodPost, admin.URL+"/k8s/clusters", token, map[string]any{
		"name": "dev", "kubeconfigPath": kubeconfig, "namespaceAllowlist": "jobs", "token": "super-secret",
	})
	if status != http.StatusBadRequest {
		t.Fatalf("secret should be rejected, got %d", status)
	}
	status, raw = do(t, http.MethodPost, admin.URL+"/k8s/clusters", token, map[string]any{
		"name": "dev", "kubeconfigPath": kubeconfig, "namespaceAllowlist": "jobs",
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

	js, err := web.FS.ReadFile("app.js")
	if err != nil {
		t.Fatal(err)
	}
	text := string(js)
	if !strings.Contains(text, "执行器任务") || !strings.Contains(text, "集群 CronJob") {
		t.Fatal("console is missing the two top-level menus")
	}
	if strings.Contains(text, `t("resume")}</span>`) || !strings.Contains(text, `t("activeState")`) {
		t.Fatal("cronjob running state uses the resume verb")
	}
	toastAt := strings.Index(text, "function toast")
	toastEnd := strings.Index(text[toastAt:], "\nasync function api")
	if toastAt < 0 || toastEnd < 0 || strings.Contains(text[toastAt:toastAt+toastEnd], "render()") {
		t.Fatal("toast rebuilds the page")
	}
	if !strings.Contains(text, `data-pages`) || !strings.Contains(text, "page >= pages") {
		t.Fatal("pager can walk past the last page")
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

func TestCronJobValidationIsBadRequest(t *testing.T) {
	repo := mem.New()
	cfg := config.Config{
		Env: "development", HTTPAddr: ":0", AccessToken: "sekret",
		XXLPrefix: "/xxl-job-admin", TriggerPath: "/run",
		RegistryTTL: time.Minute, TriggerLockTTL: time.Minute,
		ExecutorHTTPTimeout: time.Second, Timezone: "UTC",
		K8sEnabled: true, InstanceID: "api-test",
		K8sNamespaceAllowlist: "*",
		SessionTTL:            time.Hour, AdminUser: "admin", AdminPassword: "s3cret-pass",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := auth.Bootstrap(context.Background(), repo, cfg, logger); err != nil {
		t.Fatal(err)
	}
	secret, _ := cfg.EffectiveSessionSecret()
	successLimit := int32(8)
	failedLimit := int32(4)
	tz := "Asia/Shanghai"
	cs := fake.NewSimpleClientset(&batchv1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Name: "nightly", Namespace: "jobs"},
		Spec: batchv1.CronJobSpec{
			Schedule:                   "0 2 * * *",
			TimeZone:                   &tz,
			SuccessfulJobsHistoryLimit: &successLimit,
			FailedJobsHistoryLimit:     &failedLimit,
		},
	})
	k8s := cronjob.New(repo, func(store.Cluster) (kubernetes.Interface, error) { return cs, nil }, cfg.K8sNamespaceAllowlist)
	if _, err := repo.CreateCluster(context.Background(), store.Cluster{
		Name: "dev", KubeconfigPath: "/var/run/roundjob/kubeconfig", NamespaceAllowlist: "jobs",
	}); err != nil {
		t.Fatal(err)
	}
	srv := New(Dependencies{
		Config: cfg, Logger: logger, Repo: repo, K8s: k8s, Metrics: metrics.New(),
		Auth: auth.New(repo, secret, time.Hour), XXL: &xxl.Handler{},
	})
	admin := httptest.NewServer(srv.Handler())
	t.Cleanup(admin.Close)
	token := login(t, admin.URL, "admin", "s3cret-pass")

	var listed struct {
		Items []cronjob.View `json:"items"`
	}
	getJSON(t, admin.URL+"/k8s/cronjobs?cluster=dev&namespace=jobs", token, &listed)
	if len(listed.Items) != 1 || listed.Items[0].SuccessfulJobsHistoryLimit == nil || *listed.Items[0].SuccessfulJobsHistoryLimit != 8 ||
		listed.Items[0].FailedJobsHistoryLimit == nil || *listed.Items[0].FailedJobsHistoryLimit != 4 || listed.Items[0].TimeZone != "Asia/Shanghai" {
		t.Fatalf("list/get view omitted live limits: %+v", listed.Items)
	}
	var one cronjob.View
	getJSON(t, admin.URL+"/k8s/cronjobs/dev/jobs/nightly", token, &one)
	if one.SuccessfulJobsHistoryLimit == nil || *one.SuccessfulJobsHistoryLimit != 8 || one.FailedJobsHistoryLimit == nil || *one.FailedJobsHistoryLimit != 4 {
		t.Fatalf("get omitted live limits: %+v", one)
	}

	policy := "Sometimes"
	status, raw := do(t, http.MethodPut, admin.URL+"/k8s/cronjobs/dev/jobs/nightly", token, map[string]any{
		"concurrencyPolicy": policy,
	})
	if status != http.StatusBadRequest {
		t.Fatalf("concurrency %d %s", status, raw)
	}
	status, raw = do(t, http.MethodPut, admin.URL+"/k8s/cronjobs/dev/jobs/nightly", token, map[string]any{
		"schedule": "TZ=UTC 0 3 * * *",
	})
	if status != http.StatusBadRequest {
		t.Fatalf("tz prefix %d %s", status, raw)
	}
	limit := 101
	status, raw = do(t, http.MethodPut, admin.URL+"/k8s/cronjobs/dev/jobs/nightly", token, map[string]any{
		"successfulJobsHistoryLimit": limit,
	})
	if status != http.StatusBadRequest {
		t.Fatalf("history %d %s", status, raw)
	}
	cj, err := cs.BatchV1().CronJobs("jobs").Get(context.Background(), "nightly", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if cj.Spec.Schedule != "0 2 * * *" || cj.Spec.TimeZone == nil || *cj.Spec.TimeZone != "Asia/Shanghai" ||
		cj.Spec.SuccessfulJobsHistoryLimit == nil || *cj.Spec.SuccessfulJobsHistoryLimit != 8 ||
		cj.Spec.FailedJobsHistoryLimit == nil || *cj.Spec.FailedJobsHistoryLimit != 4 {
		t.Fatalf("rejected edits changed the object: schedule=%s tz=%v success=%v failed=%v",
			cj.Spec.Schedule, cj.Spec.TimeZone, cj.Spec.SuccessfulJobsHistoryLimit, cj.Spec.FailedJobsHistoryLimit)
	}

	status, raw = do(t, http.MethodPut, admin.URL+"/k8s/cronjobs/dev/jobs/nightly", token, map[string]any{
		"schedule": "15 4 * * 1", "concurrencyPolicy": "Forbid",
	})
	if status != http.StatusOK {
		t.Fatalf("schedule-only update %d %s", status, raw)
	}
	getJSON(t, admin.URL+"/k8s/cronjobs/dev/jobs/nightly", token, &one)
	if one.Schedule != "15 4 * * 1" || one.TimeZone != "Asia/Shanghai" ||
		one.SuccessfulJobsHistoryLimit == nil || *one.SuccessfulJobsHistoryLimit != 8 ||
		one.FailedJobsHistoryLimit == nil || *one.FailedJobsHistoryLimit != 4 || one.ConcurrencyPolicy != "Forbid" {
		t.Fatalf("saving other fields reset history limits: %+v", one)
	}

	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	var preview struct {
		Next     []string `json:"next"`
		TimeZone string   `json:"timeZone"`
	}
	getJSON(t, admin.URL+"/k8s/cron/next?n=2&schedule="+url.QueryEscape("30 4 * * *")+"&timeZone="+url.QueryEscape("America/New_York"), token, &preview)
	if preview.TimeZone != "America/New_York" || len(preview.Next) != 2 {
		t.Fatalf("preview %+v", preview)
	}
	first, err := time.Parse(time.RFC3339, preview.Next[0])
	if err != nil {
		t.Fatal(err)
	}
	if first.In(ny).Hour() != 4 || first.In(ny).Minute() != 30 {
		t.Fatalf("timeZone not applied to preview: %s", preview.Next[0])
	}
	var utcPreview struct {
		Next     []string `json:"next"`
		TimeZone string   `json:"timeZone"`
	}
	getJSON(t, admin.URL+"/k8s/cron/next?n=1&schedule="+url.QueryEscape("30 4 * * *")+"&timeZone=UTC", token, &utcPreview)
	utcFirst, err := time.Parse(time.RFC3339, utcPreview.Next[0])
	if err != nil {
		t.Fatal(err)
	}
	if utcFirst.In(time.UTC).Hour() != 4 || utcFirst.In(time.UTC).Minute() != 30 || utcFirst.Equal(first) {
		t.Fatalf("UTC preview %s vs %s", utcPreview.Next[0], preview.Next[0])
	}
	var emptyZone struct {
		Next     []string `json:"next"`
		TimeZone string   `json:"timeZone"`
	}
	getJSON(t, admin.URL+"/k8s/cron/next?n=1&schedule="+url.QueryEscape("@hourly"), token, &emptyZone)
	if emptyZone.TimeZone != "" || len(emptyZone.Next) != 1 {
		t.Fatalf("empty timeZone preview %+v", emptyZone)
	}
	hourlyAt, err := time.Parse(time.RFC3339, emptyZone.Next[0])
	if err != nil || hourlyAt.Minute() != 0 || hourlyAt.Second() != 0 {
		t.Fatalf("@hourly preview %v %v", emptyZone.Next, err)
	}
	var every struct {
		Next []string `json:"next"`
	}
	getJSON(t, admin.URL+"/k8s/cron/next?n=1&schedule="+url.QueryEscape("@every 1h")+"&timeZone=UTC", token, &every)
	if len(every.Next) != 1 {
		t.Fatalf("@every preview %+v", every)
	}

	for _, q := range []string{
		"schedule=" + url.QueryEscape("0 0/1 * * * ?"),
		"schedule=" + url.QueryEscape("TZ=UTC 0 2 * * *"),
		"schedule=" + url.QueryEscape("CRON_TZ=UTC 0 2 * * *"),
		"schedule=" + url.QueryEscape("0 9 * * *") + "&timeZone=Local",
	} {
		status, raw = do(t, http.MethodGet, admin.URL+"/k8s/cron/next?"+q, token, nil)
		if status != http.StatusBadRequest {
			t.Fatalf("preview %s status %d %s", q, status, raw)
		}
		if bytes.Contains(raw, []byte("quartz cron must have")) {
			t.Fatalf("quartz parser leaked: %s", raw)
		}
	}

	js, err := web.FS.ReadFile("app.js")
	if err != nil {
		t.Fatal(err)
	}
	text := string(js)
	if !strings.Contains(text, "/k8s/cron/next") || !strings.Contains(text, "/api/cron/next") {
		t.Fatal("the two cron preview endpoints must stay separate")
	}
	if strings.Contains(text, `successfulJobsHistoryLimit" type="number" min="0" max="100" value="3"`) ||
		strings.Contains(text, `failedJobsHistoryLimit" type="number" min="0" max="100" value="1"`) {
		t.Fatal("cronjob form still hardcodes history limits")
	}
}

func TestSecurityFixes(t *testing.T) {
	repo := mem.New()
	dir := t.TempDir()
	kubeconfig := filepath.Join(dir, "kube.config")
	if err := os.WriteFile(kubeconfig, []byte(`apiVersion: v1
kind: Config
clusters:
- name: c
  cluster:
    server: https://legitimate.example:6443
    insecure-skip-tls-verify: true
users:
- name: u
  user:
    token: secret-token
contexts:
- name: c
  context:
    cluster: c
    user: u
current-context: c
`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		Env: "development", HTTPAddr: ":0", AccessToken: "sekret",
		XXLPrefix: "/xxl-job-admin", TriggerPath: "/run",
		RegistryTTL: time.Minute, TriggerLockTTL: time.Minute,
		ExecutorHTTPTimeout: time.Second, Timezone: "UTC",
		K8sEnabled: true, InstanceID: "api-test",
		K8sNamespaceAllowlist: "jobs", K8sKubeconfigDir: dir,
		SessionTTL: time.Hour, AdminUser: "admin", AdminPassword: "s3cret-pass",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := auth.Bootstrap(context.Background(), repo, cfg, logger); err != nil {
		t.Fatal(err)
	}
	for _, user := range []struct{ name, pass, role string }{
		{"operator", "operator-pass", "OPERATOR"},
		{"viewer", "viewer-pass", "VIEWER"},
	} {
		hash, err := bcrypt.GenerateFromPassword([]byte(user.pass), bcrypt.MinCost)
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.CreateUser(context.Background(), user.name, string(hash), user.role); err != nil {
			t.Fatal(err)
		}
	}
	secret, _ := cfg.EffectiveSessionSecret()
	cs := fake.NewSimpleClientset(&batchv1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Name: "nightly", Namespace: "jobs"},
		Spec:       batchv1.CronJobSpec{Schedule: "0 2 * * *"},
	})
	k8s := cronjob.New(repo, func(store.Cluster) (kubernetes.Interface, error) { return cs, nil }, cfg.K8sNamespaceAllowlist)
	srv := New(Dependencies{
		Config: cfg, Logger: logger, Repo: repo, K8s: k8s, Metrics: metrics.New(),
		Auth: auth.New(repo, secret, time.Hour), XXL: &xxl.Handler{},
	})
	admin := httptest.NewServer(srv.Handler())
	t.Cleanup(admin.Close)
	token := login(t, admin.URL, "admin", "s3cret-pass")
	op := login(t, admin.URL, "operator", "operator-pass")
	viewer := login(t, admin.URL, "viewer", "viewer-pass")

	status, raw := do(t, http.MethodPost, admin.URL+"/k8s/clusters", op, map[string]any{
		"name": "dev", "kubeconfigPath": kubeconfig, "namespaceAllowlist": "*", "inCluster": true,
	})
	if status != http.StatusForbidden {
		t.Fatalf("operator cluster create %d %s", status, raw)
	}
	status, raw = do(t, http.MethodPost, admin.URL+"/k8s/clusters", token, map[string]any{
		"name": "dev", "kubeconfigPath": filepath.Join(dir, "..", "escape"), "namespaceAllowlist": "jobs",
	})
	if status != http.StatusBadRequest || bytes.Contains(raw, []byte("escape")) {
		t.Fatalf("path escape %d %s", status, raw)
	}
	status, raw = do(t, http.MethodPost, admin.URL+"/k8s/clusters", token, map[string]any{
		"name": "dev", "inCluster": true, "namespaceAllowlist": "*",
	})
	if status != http.StatusBadRequest {
		t.Fatalf("in-cluster without process flag %d %s", status, raw)
	}
	status, raw = do(t, http.MethodPost, admin.URL+"/k8s/clusters", token, map[string]any{
		"name": "dev", "kubeconfigPath": kubeconfig, "apiServer": "https://evil.example", "namespaceAllowlist": "jobs",
	})
	if status != http.StatusBadRequest || bytes.Contains(raw, []byte("legitimate")) || bytes.Contains(raw, []byte("secret-token")) || containsPath(raw, kubeconfig) {
		t.Fatalf("apiServer retarget %d %s", status, raw)
	}
	status, raw = do(t, http.MethodPost, admin.URL+"/k8s/clusters", token, map[string]any{
		"name": "dev", "kubeconfigPath": kubeconfig, "namespaceAllowlist": "*",
	})
	if status != http.StatusCreated || bytes.Contains(raw, []byte("kubeconfigPath")) || containsPath(raw, kubeconfig) {
		t.Fatalf("create leaked path %d %s", status, raw)
	}
	var created struct {
		KubeconfigConfigured bool   `json:"kubeconfigConfigured"`
		NamespaceAllowlist   string `json:"namespaceAllowlist"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	if !created.KubeconfigConfigured || created.NamespaceAllowlist != "jobs" {
		t.Fatalf("star was not capped: %+v", created)
	}
	status, raw = do(t, http.MethodGet, admin.URL+"/k8s/clusters", viewer, nil)
	if status != http.StatusOK || bytes.Contains(raw, []byte("kubeconfigPath")) || containsPath(raw, kubeconfig) {
		t.Fatalf("viewer list %d %s", status, raw)
	}
	status, raw = do(t, http.MethodPut, admin.URL+"/k8s/clusters/dev", token, map[string]any{
		"namespaceAllowlist": "jobs", "kubeconfigPath": "",
	})
	if status != http.StatusOK || containsPath(raw, kubeconfig) {
		t.Fatalf("update %d %s", status, raw)
	}
	stored, err := repo.GetClusterByName(context.Background(), "dev")
	if err != nil || stored.KubeconfigPath != kubeconfig {
		t.Fatalf("blank path wiped the file: %+v %v", stored, err)
	}
	status, raw = do(t, http.MethodPost, admin.URL+"/k8s/cronjobs/dev/jobs/nightly/suspend", op, map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("operator cronjob write %d %s", status, raw)
	}

	status, raw = do(t, http.MethodPost, admin.URL+"/api/apps", op, map[string]any{
		"appName": "billing", "title": "Billing", "addressType": 0,
	})
	if status != http.StatusCreated {
		t.Fatalf("operator auto app %d %s", status, raw)
	}
	status, raw = do(t, http.MethodPost, admin.URL+"/api/apps", op, map[string]any{
		"appName": "manual", "title": "Manual", "addressType": 1, "addressList": "http://10.0.0.8:9999/",
	})
	if status != http.StatusForbidden {
		t.Fatalf("operator manual %d %s", status, raw)
	}
	status, raw = do(t, http.MethodPost, admin.URL+"/api/apps", op, map[string]any{
		"appName": "sneak", "title": "Sneak", "addressType": 1, "addressList": "http://169.254.169.254/",
	})
	if status != http.StatusForbidden {
		t.Fatalf("operator dirty manual %d %s", status, raw)
	}
	status, raw = do(t, http.MethodPost, admin.URL+"/api/apps", token, map[string]any{
		"appName": "manual", "title": "Manual", "addressType": 1, "addressList": "http://169.254.169.254/latest/meta-data/",
	})
	if status != http.StatusBadRequest {
		t.Fatalf("metadata address %d %s", status, raw)
	}
	status, raw = do(t, http.MethodPost, admin.URL+"/api/apps", token, map[string]any{
		"appName": "manual", "title": "Manual", "addressType": 1, "addressList": "http://10.0.0.8:9999/",
	})
	if status != http.StatusCreated {
		t.Fatalf("admin manual %d %s", status, raw)
	}
	status, raw = do(t, http.MethodPut, admin.URL+"/api/apps/manual", op, map[string]any{
		"appName": "manual", "title": "Renamed", "addressType": 1, "addressList": "http://10.0.0.8:9999/",
	})
	if status != http.StatusOK {
		t.Fatalf("operator rename manual app %d %s", status, raw)
	}
	status, raw = do(t, http.MethodPut, admin.URL+"/api/apps/manual", op, map[string]any{
		"appName": "manual", "title": "Renamed", "addressType": 1, "addressList": "http://192.168.1.9:9999/",
	})
	if status != http.StatusForbidden {
		t.Fatalf("operator retarget %d %s", status, raw)
	}

	status, raw = do(t, http.MethodPost, admin.URL+"/api/jobs", token, map[string]any{
		"appName": "missing", "jobDesc": "no app", "cron": "0 0 * * * ?",
		"routeStrategy": "RANDOM", "executorHandler": "demo",
	})
	if status != http.StatusBadRequest || bytes.Contains(raw, []byte("still referenced")) || !bytes.Contains(raw, []byte("referenced app does not exist")) {
		t.Fatalf("missing app %d %s", status, raw)
	}
	status, raw = do(t, http.MethodPost, admin.URL+"/api/jobs", token, map[string]any{
		"appName": "billing", "jobDesc": "demo", "cron": "0 0 * * * ?",
		"routeStrategy": "RANDOM", "executorHandler": "demo",
	})
	if status != http.StatusCreated {
		t.Fatalf("create job %d %s", status, raw)
	}
	status, raw = do(t, http.MethodDelete, admin.URL+"/api/apps/billing", token, nil)
	if status != http.StatusConflict || !bytes.Contains(raw, []byte("still referenced by jobs")) {
		t.Fatalf("delete in use %d %s", status, raw)
	}

	leakRepo := mem.New()
	if err := auth.Bootstrap(context.Background(), leakRepo, cfg, logger); err != nil {
		t.Fatal(err)
	}
	if _, err := leakRepo.CreateCluster(context.Background(), store.Cluster{
		Name: "dev", KubeconfigPath: "/var/run/roundjob/secret-kubeconfig", NamespaceAllowlist: "jobs",
	}); err != nil {
		t.Fatal(err)
	}
	leakK8s := cronjob.New(leakRepo, func(store.Cluster) (kubernetes.Interface, error) {
		return nil, fmt.Errorf("open /var/run/roundjob/secret-kubeconfig: no such file or directory")
	}, "jobs")
	leakSrv := New(Dependencies{
		Config: cfg, Logger: logger, Repo: leakRepo, K8s: leakK8s, Metrics: metrics.New(),
		Auth: auth.New(leakRepo, secret, time.Hour), XXL: &xxl.Handler{},
	})
	leakHTTP := httptest.NewServer(leakSrv.Handler())
	t.Cleanup(leakHTTP.Close)
	leakToken := login(t, leakHTTP.URL, "admin", "s3cret-pass")
	status, raw = do(t, http.MethodGet, leakHTTP.URL+"/k8s/cronjobs?cluster=dev&namespace=jobs", leakToken, nil)
	if status != http.StatusBadGateway || bytes.Contains(raw, []byte("secret-kubeconfig")) || bytes.Contains(raw, []byte("/var/run/roundjob")) {
		t.Fatalf("k8s error leaked a path %d %s", status, raw)
	}
}

func TestReadyzFailsWhileDraining(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	srv := New(Dependencies{
		Config:  config.Config{XXLPrefix: "/xxl-job-admin", InstanceID: "t"},
		Repo:    mem.New(),
		State:   redisstate.New(rdb, time.Minute),
		Metrics: metrics.New(),
		XXL:     &xxl.Handler{},
	})
	admin := httptest.NewServer(srv.Handler())
	t.Cleanup(admin.Close)
	status := func(path string) int {
		t.Helper()
		res, err := http.Get(admin.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		return res.StatusCode
	}
	if status("/readyz") != http.StatusOK || status("/healthz") != http.StatusOK {
		t.Fatal("probes should pass before shutdown")
	}
	srv.SetDraining()
	if status("/readyz") != http.StatusServiceUnavailable {
		t.Fatal("readyz should fail while draining")
	}
	if status("/healthz") != http.StatusOK {
		t.Fatal("healthz stays up during drain")
	}
	res, err := http.Get(admin.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	for k, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
	} {
		if res.Header.Get(k) != want {
			t.Fatalf("header %s = %q", k, res.Header.Get(k))
		}
	}
	if !strings.Contains(res.Header.Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatalf("csp %q", res.Header.Get("Content-Security-Policy"))
	}
}

func TestListQueryAndLogProxy(t *testing.T) {
	repo := mem.New()
	cfg := config.Config{
		Env: "development", HTTPAddr: ":0", AccessToken: "sekret",
		XXLPrefix: "/xxl-job-admin", TriggerPath: "/run",
		RegistryTTL: time.Minute, TriggerLockTTL: time.Minute,
		ExecutorHTTPTimeout: time.Second, Timezone: "UTC", InstanceID: "api-test",
		SessionTTL: time.Hour, AdminUser: "admin", AdminPassword: "s3cret-pass",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := auth.Bootstrap(context.Background(), repo, cfg, logger); err != nil {
		t.Fatal(err)
	}
	secret, _ := cfg.EffectiveSessionSecret()
	exec := &proxyExec{killCode: xxl.CodeSuccess, killMsg: "killed", log: xxl.LogResult{LogContent: "line"}}
	sched := scheduler.New(scheduler.Options{
		Repo: repo, Exec: exec, Logger: logger, Location: time.UTC, Parallel: 1, Queue: 1,
	})
	srv := New(Dependencies{
		Config: cfg, Logger: logger, Repo: repo, Sched: sched, Metrics: metrics.New(),
		Auth: auth.New(repo, secret, time.Hour), XXL: &xxl.Handler{},
	})
	admin := httptest.NewServer(srv.Handler())
	t.Cleanup(admin.Close)
	token := login(t, admin.URL, "admin", "s3cret-pass")

	status, raw := do(t, http.MethodGet, admin.URL+"/api/jobs?page=0&pageSize=500", token, nil)
	var page struct {
		Page     int `json:"page"`
		PageSize int `json:"pageSize"`
	}
	if status != http.StatusOK || json.Unmarshal(raw, &page) != nil || page.Page != 1 || page.PageSize != 100 {
		t.Fatalf("normalized jobs page %d %s", status, raw)
	}
	if status, raw = do(t, http.MethodGet, admin.URL+"/api/jobs?page=abc", token, nil); status != http.StatusBadRequest {
		t.Fatalf("bad page %d %s", status, raw)
	}
	if status, raw = do(t, http.MethodGet, admin.URL+"/api/logs?page=2&pageSize=5", token, nil); status != http.StatusOK || json.Unmarshal(raw, &page) != nil || page.Page != 2 || page.PageSize != 5 {
		t.Fatalf("logs page %d %s", status, raw)
	}
	if status, raw = do(t, http.MethodGet, admin.URL+"/api/logs?triggerCode=nope", token, nil); status != http.StatusBadRequest || !bytes.Contains(raw, []byte("invalid triggerCode")) {
		t.Fatalf("bad triggerCode %d %s", status, raw)
	}
	if status, raw = do(t, http.MethodGet, admin.URL+"/api/logs?handleCode=zz", token, nil); status != http.StatusBadRequest || !bytes.Contains(raw, []byte("invalid handleCode")) {
		t.Fatalf("bad handleCode %d %s", status, raw)
	}
	if status, raw = do(t, http.MethodGet, admin.URL+"/api/logs?handleCode=0", token, nil); status != http.StatusOK {
		t.Fatalf("handleCode 0 %d %s", status, raw)
	}

	if status, raw = do(t, http.MethodGet, admin.URL+"/api/logs/99/executor-log", token, nil); status != http.StatusNotFound {
		t.Fatalf("missing executor log %d %s", status, raw)
	}
	if status, raw = do(t, http.MethodPost, admin.URL+"/api/logs/99/kill", token, map[string]any{}); status != http.StatusNotFound {
		t.Fatalf("missing kill %d %s", status, raw)
	}
	row, err := repo.InsertLog(context.Background(), store.JobLog{JobID: 1, AppName: "billing", TriggerTime: time.Unix(10, 0).UTC(), TriggerTimeMs: 10000})
	if err != nil {
		t.Fatal(err)
	}
	if status, raw = do(t, http.MethodGet, admin.URL+"/api/logs/"+itoa(row.ID)+"/executor-log", token, nil); status != http.StatusConflict {
		t.Fatalf("executor log without address %d %s", status, raw)
	}
	if status, raw = do(t, http.MethodPost, admin.URL+"/api/logs/"+itoa(row.ID)+"/kill", token, map[string]any{}); status != http.StatusConflict {
		t.Fatalf("kill without address %d %s", status, raw)
	}
	if err := repo.UpdateTriggerResult(context.Background(), row.ID, "http://10.0.0.9:9999/", 200, "ok", 1); err != nil {
		t.Fatal(err)
	}
	exec.setErr(fmt.Errorf("dial tcp 10.0.0.9:9999: connection refused"))
	if status, raw = do(t, http.MethodGet, admin.URL+"/api/logs/"+itoa(row.ID)+"/executor-log", token, nil); status != http.StatusBadGateway || bytes.Contains(raw, []byte("10.0.0.9")) {
		t.Fatalf("executor log dial %d %s", status, raw)
	}
	if status, raw = do(t, http.MethodPost, admin.URL+"/api/logs/"+itoa(row.ID)+"/kill", token, map[string]any{}); status != http.StatusBadGateway || bytes.Contains(raw, []byte("10.0.0.9")) {
		t.Fatalf("kill dial %d %s", status, raw)
	}
	exec.setErr(nil)
	if status, raw = do(t, http.MethodGet, admin.URL+"/api/logs/"+itoa(row.ID)+"/executor-log", token, nil); status != http.StatusOK || !bytes.Contains(raw, []byte("line")) {
		t.Fatalf("executor log %d %s", status, raw)
	}
	if status, raw = do(t, http.MethodPost, admin.URL+"/api/logs/"+itoa(row.ID)+"/kill", token, map[string]any{}); status != http.StatusOK || !bytes.Contains(raw, []byte(`"code":200`)) {
		t.Fatalf("kill %d %s", status, raw)
	}
}

type proxyExec struct {
	mu       sync.Mutex
	killCode int
	killMsg  string
	err      error
	log      xxl.LogResult
}

func (p *proxyExec) setErr(err error) {
	p.mu.Lock()
	p.err = err
	p.mu.Unlock()
}

func (p *proxyExec) snapshot() (int, string, error, xxl.LogResult) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.killCode, p.killMsg, p.err, p.log
}

func (p *proxyExec) Beat(context.Context, string, string) error { return nil }
func (p *proxyExec) IdleBeat(context.Context, string, string, int64) (int, string, error) {
	return xxl.CodeSuccess, "", nil
}
func (p *proxyExec) Run(context.Context, string, string, string, xxl.TriggerParam) (int, string, error) {
	return xxl.CodeSuccess, "", nil
}
func (p *proxyExec) Kill(context.Context, string, string, int64) (int, string, error) {
	code, msg, err, _ := p.snapshot()
	if err != nil {
		return 0, "", err
	}
	return code, msg, nil
}
func (p *proxyExec) FetchLog(context.Context, string, string, xxl.LogParam) (xxl.LogResult, error) {
	_, _, err, log := p.snapshot()
	if err != nil {
		return xxl.LogResult{}, err
	}
	return log, nil
}

// containsPath reports whether raw includes path, including the backslash
// escaping encoding/json applies on Windows.
func containsPath(raw []byte, path string) bool {
	if path == "" {
		return false
	}
	if bytes.Contains(raw, []byte(path)) {
		return true
	}
	quoted, err := json.Marshal(path)
	if err != nil || len(quoted) < 2 {
		return false
	}
	return bytes.Contains(raw, quoted[1:len(quoted)-1])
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

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestUsersAuditAndLoginLimit(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	repo := mem.New()
	st := redisstate.New(rdb, time.Minute)
	cfg := config.Config{
		Env: "development", AccessToken: "sekret", XXLPrefix: "/xxl-job-admin", TriggerPath: "/run",
		RegistryTTL: time.Minute, TriggerLockTTL: time.Minute, ExecutorHTTPTimeout: time.Second,
		Timezone: "UTC", K8sEnabled: false, InstanceID: "users", SessionTTL: time.Hour,
		AdminUser: "admin", AdminPassword: "s3cret-pass",
	}
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	if err := auth.Bootstrap(context.Background(), repo, cfg, logger); err != nil {
		t.Fatal(err)
	}
	secret, _ := cfg.EffectiveSessionSecret()
	authn := auth.New(repo, secret, time.Hour)
	exec := xxl.NewClient(cfg.AccessToken, cfg.TriggerPath, time.Second)
	sched := scheduler.New(scheduler.Options{
		Repo: repo, Locks: st, Cursors: st, Directory: st, Exec: exec,
		Logger: logger, Location: time.UTC, LockTTL: time.Minute, InstanceID: "users",
	})
	srv := New(Dependencies{
		Config: cfg, Logger: logger, Repo: repo, State: st, Sched: sched, Auth: authn,
		Metrics: metrics.New(),
		XXL:     &xxl.Handler{Registry: st, TTL: time.Minute, Token: cfg.AccessToken, Callback: sched},
	})
	srv.loginAccountLimit = 3
	admin := httptest.NewServer(srv.Handler())
	t.Cleanup(admin.Close)
	token := login(t, admin.URL, "admin", "s3cret-pass")
	status, raw := do(t, http.MethodPost, admin.URL+"/api/apps", token, map[string]any{
		"appName": "billing", "title": "Billing", "addressType": 0, "triggerPath": "/trigger",
	})
	if status != http.StatusCreated || !bytes.Contains(raw, []byte(`"triggerPath":"/trigger"`)) {
		t.Fatalf("app %d %s", status, raw)
	}
	if !bytes.Contains(buf.Bytes(), []byte(`"audit":true`)) || !bytes.Contains(buf.Bytes(), []byte(`"action":"app.create"`)) || !bytes.Contains(buf.Bytes(), []byte(`"actor":"admin"`)) {
		t.Fatalf("audit %s", buf.String())
	}
	status, raw = do(t, http.MethodPost, admin.URL+"/api/apps", token, map[string]any{
		"appName": "bad", "title": "Bad", "addressType": 0, "triggerPath": "run",
	})
	if status != http.StatusBadRequest {
		t.Fatalf("relative path %d %s", status, raw)
	}
	hash, err := auth.HashPassword("viewer-pass")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateUser(context.Background(), "viewer", hash, "VIEWER"); err != nil {
		t.Fatal(err)
	}
	vtoken := login(t, admin.URL, "viewer", "viewer-pass")
	status, _ = do(t, http.MethodGet, admin.URL+"/api/users", vtoken, nil)
	if status != http.StatusForbidden {
		t.Fatalf("viewer users %d", status)
	}
	status, raw = do(t, http.MethodPost, admin.URL+"/api/users", token, map[string]any{
		"username": "op", "password": "operator-pass", "role": "OPERATOR",
	})
	if status != http.StatusCreated {
		t.Fatalf("create user %d %s", status, raw)
	}
	var created store.User
	if err := json.Unmarshal(raw, &created); err != nil || created.Role != "OPERATOR" {
		t.Fatalf("%s %v", raw, err)
	}
	status, _ = do(t, http.MethodDelete, admin.URL+"/api/users/1", token, nil)
	if status != http.StatusConflict {
		t.Fatalf("delete last admin %d", status)
	}
	status, raw = do(t, http.MethodPost, admin.URL+"/api/me/password", vtoken, map[string]any{
		"currentPassword": "viewer-pass", "newPassword": "viewer-pass-2",
	})
	if status != http.StatusNoContent {
		t.Fatalf("password %d %s", status, raw)
	}
	if login(t, admin.URL, "viewer", "viewer-pass-2") == "" {
		t.Fatal("new password")
	}
	for i := 0; i < 3; i++ {
		status, _ = do(t, http.MethodPost, admin.URL+"/api/login", "", map[string]any{"username": "missing", "password": "nope"})
		if status != http.StatusUnauthorized {
			t.Fatalf("missing %d status %d", i, status)
		}
	}
	status, raw = do(t, http.MethodPost, admin.URL+"/api/login", "", map[string]any{"username": "missing", "password": "nope"})
	if status != http.StatusTooManyRequests {
		t.Fatalf("limit %d %s", status, raw)
	}
}
