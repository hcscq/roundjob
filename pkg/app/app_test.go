package app_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-chi/chi/v5"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/roundjob/roundjob/internal/store"
	"github.com/roundjob/roundjob/internal/store/mem"
	"github.com/roundjob/roundjob/internal/stubexec"
	"github.com/roundjob/roundjob/pkg/app"
	pkgauth "github.com/roundjob/roundjob/pkg/auth"
	"github.com/roundjob/roundjob/pkg/plugin"
	"github.com/roundjob/roundjob/pkg/schema"
	sdkws "github.com/roundjob/roundjob/pkg/wsagent"
	k8splugin "github.com/roundjob/roundjob/plugins/k8s"
	"github.com/roundjob/roundjob/plugins/wsagent"
	_ "github.com/roundjob/roundjob/plugins/xxl"
)

type fullMockPlugin struct {
	mu           sync.Mutex
	lifecycleLog *[]string
	rt           plugin.Runtime
	targetReqs   []plugin.TargetRequest
	dispatches   []plugin.DispatchRequest
	kills        []plugin.KillRequest
}

func (m *fullMockPlugin) ID() string          { return "mock" }
func (m *fullMockPlugin) Name() string        { return "Mock Executor Plugin" }
func (m *fullMockPlugin) Version() string     { return "0.2.0" }
func (m *fullMockPlugin) Description() string { return "Full SDK test plugin." }

func (m *fullMockPlugin) Migrations() []plugin.Migration {
	return []plugin.Migration{
		{Version: "001_init", SQL: "CREATE TABLE IF NOT EXISTS p_mock_items (id BIGSERIAL PRIMARY KEY);"},
	}
}

func (m *fullMockPlugin) Start(_ context.Context, rt plugin.Runtime) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rt = rt
	*m.lifecycleLog = append(*m.lifecycleLog, "start:mock")
	return nil
}

func (m *fullMockPlugin) Stop(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	*m.lifecycleLog = append(*m.lifecycleLog, "stop:mock")
	return nil
}

func (m *fullMockPlugin) RegisterRoutes(reg plugin.RouteRegistrar) {
	reg.Authenticated(func(r chi.Router) {
		r.Get("/ping", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"plugin":"mock"}`))
		})
		r.Post("/ping", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"method":"POST"}`))
		})
		r.With(reg.RequireAction("job:trigger", func(r *http.Request) pkgauth.ResourceScope {
			return pkgauth.ResourceScope{PluginID: "mock", AppName: r.URL.Query().Get("app"), Handler: r.URL.Query().Get("handler")}
		})).Post("/act", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"acted":true}`))
		})
	})
	reg.Public(func(r chi.Router) {
		r.Get("/hook", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"public":true}`))
		})
	})
	reg.CustomRoot("/mock-proto", plugin.RootMountOptions{RequireAuth: false}, func(r chi.Router) {
		r.Get("/echo", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("echo-ok"))
		})
	})
}

func (m *fullMockPlugin) ExecutorType() string { return "mock" }

func (m *fullMockPlugin) ResolveTargets(_ context.Context, req plugin.TargetRequest) ([]plugin.TargetInstance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.targetReqs = append(m.targetReqs, req)
	return []plugin.TargetInstance{{Address: "mock-node-1", TTLSeconds: 30}}, nil
}

func (m *fullMockPlugin) Beat(context.Context, string) error { return nil }

func (m *fullMockPlugin) Dispatch(_ context.Context, req plugin.DispatchRequest) (plugin.DispatchResult, error) {
	m.mu.Lock()
	m.dispatches = append(m.dispatches, req)
	svc := m.rt.Services
	m.mu.Unlock()
	if svc != nil {
		_ = svc.ReportExecutionResult(context.Background(), plugin.ExecutionResult{
			LogID:      req.LogID,
			HandleCode: 200,
			HandleMsg:  "mock handled",
			FinishedAt: time.Now().UTC(),
		})
	}
	return plugin.DispatchResult{Code: 200, Message: "accepted"}, nil
}

func (m *fullMockPlugin) Kill(_ context.Context, req plugin.KillRequest) (plugin.KillResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.kills = append(m.kills, req)
	return plugin.KillResult{Code: 200, Message: "killed-by-mock"}, nil
}

func (m *fullMockPlugin) FetchLog(_ context.Context, req plugin.LogRequest) (plugin.LogChunk, error) {
	return plugin.LogChunk{FromLineNum: req.FromLineNum, ToLineNum: 2, LogContent: "mock-log-line", IsEnd: true}, nil
}

func (m *fullMockPlugin) TaskCatalog(context.Context) ([]plugin.TaskDescriptor, error) {
	return []plugin.TaskDescriptor{{
		PluginID:     "mock",
		ExecutorType: "mock",
		Handler:      "demoTask",
		DisplayName:  "Demo Task",
		Capabilities: plugin.TaskCapabilities{SupportsParams: true, SupportsKill: true},
		ParamsSchema: &schema.ParamSchema{
			Version: "1",
			Fields: []schema.FieldSchema{{
				Key:      "region",
				Label:    "Region",
				Type:     schema.FieldEnum,
				Enum:     []string{"us", "eu"},
				Required: true,
			}},
		},
	}}, nil
}

func (m *fullMockPlugin) UIManifest() plugin.UIManifest {
	return plugin.UIManifest{
		PluginID:    "mock",
		Name:        "Mock Executor Plugin",
		Version:     "0.2.0",
		Description: "Mock UI",
		Menus: []plugin.UIMenuItem{
			{Key: "mock-nodes", Label: "Mock Nodes", Path: "/plugins/mock/nodes", Order: 10},
		},
		Routes: []plugin.UIRouteMeta{
			{Path: "/plugins/mock/nodes", ComponentID: "mock.nodes", Title: "Mock Nodes"},
		},
	}
}

type orderStopPlugin struct {
	id  string
	log *[]string
}

func (o orderStopPlugin) ID() string          { return o.id }
func (o orderStopPlugin) Name() string        { return o.id }
func (o orderStopPlugin) Version() string     { return "0.1.0" }
func (o orderStopPlugin) Description() string { return "order" }
func (o orderStopPlugin) Start(context.Context, plugin.Runtime) error {
	*o.log = append(*o.log, "start:"+o.id)
	return nil
}
func (o orderStopPlugin) Stop(context.Context) error {
	*o.log = append(*o.log, "stop:"+o.id)
	return nil
}

func TestAppDogfoodingPluginsManifestAndWebFS(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	cs := fake.NewSimpleClientset(&batchv1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Name: "nightly", Namespace: "jobs"},
		Spec: batchv1.CronJobSpec{
			Schedule: "0 2 * * *",
			JobTemplate: batchv1.JobTemplateSpec{Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever, Containers: []corev1.Container{{Name: "c", Image: "busybox"}}},
			}}},
		},
	})

	var lifecycleLog []string
	mockPlug := &fullMockPlugin{lifecycleLog: &lifecycleLog}
	zPlug := orderStopPlugin{id: "zz-order", log: &lifecycleLog}
	customWeb := fstest.MapFS{
		"index.html": {Data: []byte("<html><body>custom-distro-shell</body></html>")},
		"app.js":     {Data: []byte("console.log('custom');")},
	}

	cfg := app.Config{
		Env:                 "development",
		HTTPAddr:            ":0",
		AccessToken:         "sekret",
		XXLPrefix:           "/xxl-job-admin",
		TriggerPath:         "/run",
		RegistryTTL:         5 * time.Second,
		TriggerLockTTL:      time.Minute,
		ExecutorHTTPTimeout: 2 * time.Second,
		Timezone:            "UTC",
		K8sEnabled:          true,
		InstanceID:          "app-test",
		SessionTTL:          time.Hour,
		AdminUser:           "admin",
		AdminPassword:       "s3cret-pass",
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	a, err := app.New(
		context.Background(),
		app.WithConfig(cfg),
		app.WithInMemoryStore(),
		app.WithRedisClient(rdb),
		app.WithLogger(logger),
		app.WithPlugin(k8splugin.New(k8splugin.WithClientFactory(func(store.Cluster) (kubernetes.Interface, error) {
			return cs, nil
		}))),
		app.WithPlugin(mockPlug),
		app.WithPlugin(zPlug),
		app.WithWebFS(customWeb),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}

	// Verify plugin migration recorded on mem store
	repoVal, ok := a.Plugins().Service(store.ServiceKeyRepo)
	if !ok {
		t.Fatal("missing repository service")
	}
	memRepo := repoVal.(*mem.Store)
	if !slices.Contains(memRepo.AppliedMigrations(), "plugin:mock:001_init") {
		t.Fatalf("expected plugin:mock:001_init migration, got %v", memRepo.AppliedMigrations())
	}

	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)

	// 1. Auth providers endpoint
	var providersResp struct {
		Providers []struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"providers"`
	}
	getJSON(t, srv.URL+"/api/auth/providers", "", &providersResp)
	if len(providersResp.Providers) != 1 || providersResp.Providers[0].ID != "local" {
		t.Fatalf("unexpected providers: %+v", providersResp)
	}

	// 2. Login + /api/me + /api/plugins/manifest
	token := login(t, srv.URL, "admin", "s3cret-pass")
	var manifest struct {
		Plugins []struct {
			ID string `json:"id"`
			UI *struct {
				Menus []struct {
					Key  string `json:"key"`
					Path string `json:"path"`
				} `json:"menus"`
			} `json:"ui"`
		} `json:"plugins"`
		Executors    []plugin.ExecutorInfo   `json:"executors"`
		Catalog      []plugin.TaskDescriptor `json:"catalog"`
		Capabilities map[string]bool         `json:"capabilities"`
	}
	getJSON(t, srv.URL+"/api/plugins/manifest", token, &manifest)
	if len(manifest.Plugins) < 4 {
		t.Fatalf("expected xxl, k8s, mock, zz-order plugins, got %+v", manifest.Plugins)
	}
	if !manifest.Capabilities["wsagent:rpc"] {
		t.Fatalf("expected admin manifest.capabilities[\"wsagent:rpc\"] to be true: %+v", manifest.Capabilities)
	}
	var k8sMenuPaths []string
	for _, p := range manifest.Plugins {
		if p.ID == "k8s" && p.UI != nil {
			for _, m := range p.UI.Menus {
				k8sMenuPaths = append(k8sMenuPaths, m.Path)
			}
		}
	}
	if !slices.Contains(k8sMenuPaths, "/clusters") || !slices.Contains(k8sMenuPaths, "/cronjobs") {
		t.Fatalf("expected k8s manifest menus to expose /clusters and /cronjobs, got %v", k8sMenuPaths)
	}
	var hasDemoTask bool
	for _, item := range manifest.Catalog {
		if item.Handler == "demoTask" {
			hasDemoTask = true
			break
		}
	}
	if !hasDemoTask {
		t.Fatalf("expected demoTask in catalog: %+v", manifest.Catalog)
	}
	var execTypes []string
	for _, ex := range manifest.Executors {
		execTypes = append(execTypes, ex.Type)
	}
	if !slices.Contains(execTypes, "xxl") || !slices.Contains(execTypes, "mock") {
		t.Fatalf("missing executors: %+v", manifest.Executors)
	}

	// 3. Built-in xxl plugin end-to-end
	stub := stubexec.New(srv.URL+"/xxl-job-admin", "sekret")
	exSrv := httptest.NewServer(stub.Handler())
	t.Cleanup(exSrv.Close)

	st, _ := doReq(t, http.MethodPost, srv.URL+"/api/apps", token, map[string]any{
		"appName": "billing", "title": "Billing", "addressType": 0,
	})
	if st != http.StatusCreated {
		t.Fatalf("create xxl app: %d", st)
	}
	if err := stubexec.Register(context.Background(), srv.URL+"/xxl-job-admin", "billing", exSrv.URL+"/", "sekret"); err != nil {
		t.Fatal(err)
	}
	st, raw := doReq(t, http.MethodPost, srv.URL+"/api/jobs", token, map[string]any{
		"appName": "billing", "jobDesc": "xxl-demo", "cron": "0 0/1 * * * ?",
		"routeStrategy": "APP_ROUND", "blockStrategy": "SERIAL_EXECUTION",
		"executorHandler": "demoJobHandler", "executorParam": "p1",
	})
	if st != http.StatusCreated {
		t.Fatalf("create xxl job: %d %s", st, raw)
	}
	var xxlJob store.Job
	_ = json.Unmarshal(raw, &xxlJob)
	st, raw = doReq(t, http.MethodPost, srv.URL+"/api/jobs/"+itoa(xxlJob.ID)+"/trigger", token, map[string]any{})
	if st != http.StatusOK {
		t.Fatalf("trigger xxl job: %d %s", st, raw)
	}
	var xxlLog store.JobLog
	_ = json.Unmarshal(raw, &xxlLog)
	deadline := time.Now().Add(2 * time.Second)
	for {
		getJSON(t, srv.URL+"/api/logs/"+itoa(xxlLog.ID), token, &xxlLog)
		if xxlLog.HandleCode == 200 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("xxl callback timeout: %+v", xxlLog)
		}
		time.Sleep(25 * time.Millisecond)
	}

	// 4. Built-in k8s plugin end-to-end
	st, _ = doReq(t, http.MethodPost, srv.URL+"/k8s/clusters", token, map[string]any{
		"name": "dev", "kubeconfigPath": "/var/run/roundjob/kubeconfig", "namespaceAllowlist": "jobs", "token": "bad",
	})
	if st != http.StatusBadRequest {
		t.Fatalf("expected secret rejection, got %d", st)
	}
	st, _ = doReq(t, http.MethodPost, srv.URL+"/k8s/clusters", token, map[string]any{
		"name": "dev", "kubeconfigPath": "/var/run/roundjob/kubeconfig", "namespaceAllowlist": "jobs",
	})
	if st != http.StatusCreated {
		t.Fatalf("create cluster: %d", st)
	}
	var cjList struct {
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
	}
	getJSON(t, srv.URL+"/k8s/cronjobs?cluster=dev&namespace=jobs", token, &cjList)
	if len(cjList.Items) != 1 || cjList.Items[0].Name != "nightly" {
		t.Fatalf("unexpected cronjobs: %+v", cjList)
	}

	// 5. Custom plugin routes (Authenticated, Public, CustomRoot) + custom Executor
	st, _ = doReq(t, http.MethodGet, srv.URL+"/api/plugins/mock/ping", "", nil)
	if st != http.StatusUnauthorized {
		t.Fatalf("expected 401 on authenticated plugin route, got %d", st)
	}
	st, raw = doReq(t, http.MethodGet, srv.URL+"/api/plugins/mock/ping", token, nil)
	if st != http.StatusOK || !bytes.Contains(raw, []byte(`"plugin":"mock"`)) {
		t.Fatalf("authenticated plugin route: %d %s", st, raw)
	}
	st, raw = doReq(t, http.MethodGet, srv.URL+"/api/plugins/mock/public/hook", "", nil)
	if st != http.StatusOK || !bytes.Contains(raw, []byte(`"public":true`)) {
		t.Fatalf("public plugin route: %d %s", st, raw)
	}
	st, raw = doReq(t, http.MethodGet, srv.URL+"/mock-proto/echo", "", nil)
	if st != http.StatusOK || string(raw) != "echo-ok" {
		t.Fatalf("custom root route: %d %s", st, raw)
	}

	st, _ = doReq(t, http.MethodPost, srv.URL+"/api/apps", token, map[string]any{
		"appName": "mockapp", "title": "Mock App", "executorType": "mock", "addressType": 0,
	})
	if st != http.StatusCreated {
		t.Fatalf("create mock app: %d", st)
	}
	st, raw = doReq(t, http.MethodPost, srv.URL+"/api/jobs", token, map[string]any{
		"appName": "mockapp", "executorType": "mock", "jobDesc": "mock-job", "cron": "0 0 * * * ?",
		"routeStrategy": "APP_ROUND", "executorHandler": "demoTask", "executorParam": `{"region":"us"}`,
	})
	if st != http.StatusCreated {
		t.Fatalf("create mock job: %d %s", st, raw)
	}
	var mockJob store.Job
	_ = json.Unmarshal(raw, &mockJob)
	st, raw = doReq(t, http.MethodPost, srv.URL+"/api/jobs/"+itoa(mockJob.ID)+"/trigger", token, map[string]any{})
	if st != http.StatusOK {
		t.Fatalf("trigger mock job: %d %s", st, raw)
	}
	var mockLog store.JobLog
	_ = json.Unmarshal(raw, &mockLog)
	getJSON(t, srv.URL+"/api/logs/"+itoa(mockLog.ID), token, &mockLog)
	if mockLog.HandleCode != 200 || mockLog.HandleMsg != "mock handled" {
		t.Fatalf("mock ReportExecutionResult mismatch: %+v", mockLog)
	}
	var logChunk plugin.LogChunk
	getJSON(t, srv.URL+"/api/logs/"+itoa(mockLog.ID)+"/executor-log?fromLineNum=1", token, &logChunk)
	if logChunk.LogContent != "mock-log-line" {
		t.Fatalf("mock FetchLog mismatch: %+v", logChunk)
	}
	st, raw = doReq(t, http.MethodPost, srv.URL+"/api/logs/"+itoa(mockLog.ID)+"/kill", token, map[string]any{})
	if st != http.StatusOK || !bytes.Contains(raw, []byte(`"killed-by-mock"`)) {
		t.Fatalf("mock Kill mismatch: %d %s", st, raw)
	}

	// 6. Custom WebFS + SPA fallback + /api 404 isolation
	res, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !bytes.Contains(body, []byte("custom-distro-shell")) {
		t.Fatalf("expected custom webFS html, got %s", body)
	}
	for _, spaPath := range []string{"/plugins/mock/nodes", "/clusters", "/cronjobs"} {
		resSPA, err := http.Get(srv.URL + spaPath)
		if err != nil {
			t.Fatal(err)
		}
		spaBody, _ := io.ReadAll(resSPA.Body)
		resSPA.Body.Close()
		if resSPA.StatusCode != http.StatusOK || !strings.Contains(resSPA.Header.Get("Content-Type"), "text/html") || !bytes.Contains(spaBody, []byte("custom-distro-shell")) {
			t.Fatalf("expected SPA fallback HTML for %s, got status=%d ct=%q body=%s", spaPath, resSPA.StatusCode, resSPA.Header.Get("Content-Type"), spaBody)
		}
	}
	// /k8s/* must remain protected JSON API routes rather than falling back to SPA HTML.
	stUnauthK8s, rawUnauthK8s := doReq(t, http.MethodGet, srv.URL+"/k8s/clusters", "", nil)
	if stUnauthK8s != http.StatusUnauthorized || bytes.Contains(rawUnauthK8s, []byte("custom-distro-shell")) {
		t.Fatalf("expected 401 JSON on unauthenticated /k8s/clusters, got %d %s", stUnauthK8s, rawUnauthK8s)
	}
	resK8sReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/k8s/clusters", nil)
	resK8sReq.Header.Set("Authorization", "Bearer "+token)
	resK8sAPI, err := http.DefaultClient.Do(resK8sReq)
	if err != nil {
		t.Fatal(err)
	}
	k8sAPIBody, _ := io.ReadAll(resK8sAPI.Body)
	resK8sAPI.Body.Close()
	if resK8sAPI.StatusCode != http.StatusOK || !strings.Contains(resK8sAPI.Header.Get("Content-Type"), "application/json") || !bytes.Contains(k8sAPIBody, []byte(`"dev"`)) {
		t.Fatalf("expected 200 application/json on /k8s/clusters, got status=%d ct=%q body=%s", resK8sAPI.StatusCode, resK8sAPI.Header.Get("Content-Type"), k8sAPIBody)
	}
	st, _ = doReq(t, http.MethodGet, srv.URL+"/api/does-not-exist", token, nil)
	if st != http.StatusNotFound {
		t.Fatalf("expected 404 JSON on unknown /api route, got %d", st)
	}

	// 7. Lifecycle reverse stop order
	if err := a.Close(context.Background()); err != nil {
		t.Fatalf("Close error: %v", err)
	}
	if err := a.Close(context.Background()); err != nil {
		t.Fatalf("second Close should be idempotent: %v", err)
	}
	if len(lifecycleLog) < 4 {
		t.Fatalf("unexpected lifecycle log: %v", lifecycleLog)
	}
	startMockIdx := slices.Index(lifecycleLog, "start:mock")
	startZZIdx := slices.Index(lifecycleLog, "start:zz-order")
	stopZZIdx := slices.Index(lifecycleLog, "stop:zz-order")
	stopMockIdx := slices.Index(lifecycleLog, "stop:mock")
	if !(startMockIdx < startZZIdx && stopZZIdx < stopMockIdx) {
		t.Fatalf("expected reverse stop order, got %v", lifecycleLog)
	}
}

func TestWithoutRegisteredPlugins(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	cfg := app.Config{
		Env:           "development",
		AdminUser:     "admin",
		AdminPassword: "secret-password",
	}
	a, err := app.New(
		context.Background(),
		app.WithConfig(cfg),
		app.WithInMemoryStore(),
		app.WithRedisClient(rdb),
		app.WithoutRegisteredPlugins(),
		app.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close(context.Background())
	if len(a.Plugins().All()) != 0 || len(a.Executors().List()) != 0 {
		t.Fatalf("expected zero plugins/executors when disabled")
	}
}

type topoDepPlugin struct {
	orderStopPlugin
	deps []string
}

func (t topoDepPlugin) DependsOn() []string { return t.deps }

type passiveMockPlugin struct {
	fullMockPlugin
}

func (p *passiveMockPlugin) Dispatch(_ context.Context, req plugin.DispatchRequest) (plugin.DispatchResult, error) {
	p.mu.Lock()
	p.dispatches = append(p.dispatches, req)
	p.mu.Unlock()
	// Leave handle_code=0 so concurrency tests observe active in-flight executions.
	return plugin.DispatchResult{Code: 200, Message: "running"}, nil
}

func (p *passiveMockPlugin) TaskCatalog(context.Context) ([]plugin.TaskDescriptor, error) {
	return []plugin.TaskDescriptor{{
		PluginID:     "mock",
		ExecutorType: "mock",
		Handler:      "demoTask",
		DisplayName:  "Demo Task",
		Capabilities: plugin.TaskCapabilities{
			SupportsParams:    true,
			SupportsDryRun:    true,
			SupportsKill:      true,
			ScopeParamKey:     "region",
			ScopeParamAliases: []string{"target_region"},
		},
		ParamsSchema: &schema.ParamSchema{
			Version: "1",
			Fields: []schema.FieldSchema{
				{Key: "region", Aliases: []string{"rgn"}, Label: "Region", Type: schema.FieldEnum, Enum: []string{"us", "eu", "ap"}, Required: true},
				{Key: "days", Label: "Days", Type: schema.FieldInt, TimeWindowRole: "lookback_days"},
				{Key: "api_key", Label: "API Key", Type: schema.FieldString, Sensitive: true},
			},
		},
	}}, nil
}

func TestM2AuthzSchemaBoundsPolicyCookieCSRFAudit(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	var lifecycleLog []string
	mockPlug := &passiveMockPlugin{fullMockPlugin: fullMockPlugin{lifecycleLog: &lifecycleLog}}
	depAlpha := topoDepPlugin{orderStopPlugin: orderStopPlugin{id: "alpha-dep", log: &lifecycleLog}, deps: []string{"zz-base"}}
	baseZ := orderStopPlugin{id: "zz-base", log: &lifecycleLog}

	cfg := app.Config{
		Env:                 "development",
		HTTPAddr:            ":0",
		AccessToken:         "sekret",
		RegistryTTL:         10 * time.Second,
		TriggerLockTTL:      time.Minute,
		ExecutorHTTPTimeout: 2 * time.Second,
		Timezone:            "UTC",
		CSRFEnabled:         true,
		InstanceID:          "m2-test",
		SessionTTL:          time.Hour,
		AdminUser:           "admin",
		AdminPassword:       "admin-pass-1",
	}
	a, err := app.New(
		context.Background(),
		app.WithConfig(cfg),
		app.WithInMemoryStore(),
		app.WithRedisClient(rdb),
		app.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
		app.WithPlugin(mockPlug),
		app.WithPlugin(depAlpha),
		app.WithPlugin(baseZ),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	defer a.Close(context.Background())

	// 1. Topological dependency order: zz-base must start BEFORE alpha-dep even though "alpha-dep" < "zz-base".
	if slices.Index(lifecycleLog, "start:zz-base") > slices.Index(lifecycleLog, "start:alpha-dep") {
		t.Fatalf("expected zz-base to start before alpha-dep, got %v", lifecycleLog)
	}

	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)

	adminTok := login(t, srv.URL, "admin", "admin-pass-1")

	// 2. Reject unregistered executorType; job inherits app.executorType when omitted.
	st, _ := doReq(t, http.MethodPost, srv.URL+"/api/apps", adminTok, map[string]any{
		"appName": "badapp", "title": "Bad", "executorType": "unknown", "addressType": 0,
	})
	if st != http.StatusBadRequest {
		t.Fatalf("expected 400 for unregistered executorType, got %d", st)
	}
	st, _ = doReq(t, http.MethodPost, srv.URL+"/api/apps", adminTok, map[string]any{
		"appName": "mockapp", "title": "Mock App", "executorType": "mock", "addressType": 0,
	})
	if st != http.StatusCreated {
		t.Fatalf("create mockapp: %d", st)
	}
	st, raw := doReq(t, http.MethodPost, srv.URL+"/api/jobs", adminTok, map[string]any{
		"appName":         "mockapp",
		"jobDesc":         "inherited-type-job",
		"cron":            "0 0 * * * ?",
		"routeStrategy":   "APP_ROUND",
		"executorHandler": "demoTask",
		"executorParam":   `{"region":"ap","days":2,"api_key":"secret-xyz"}`,
		"policyJson":      map[string]any{"maxConcurrency": 1},
	})
	if st != http.StatusCreated {
		t.Fatalf("create job: %d %s", st, raw)
	}
	var createdJob store.Job
	_ = json.Unmarshal(raw, &createdJob)
	if createdJob.ExecutorType != "mock" {
		t.Fatalf("expected job to inherit app executorType=mock, got %q", createdJob.ExecutorType)
	}

	st, rawEmpty := doReq(t, http.MethodPost, srv.URL+"/api/jobs", adminTok, map[string]any{
		"appName":         "mockapp",
		"jobDesc":         "empty-default-job",
		"cron":            "0 0 * * * ?",
		"routeStrategy":   "APP_ROUND",
		"executorHandler": "demoTask",
		"executorParam":   "",
	})
	if st != http.StatusCreated {
		t.Fatalf("create empty-default job: %d %s", st, rawEmpty)
	}
	var emptyDefaultJob store.Job
	_ = json.Unmarshal(rawEmpty, &emptyDefaultJob)

	// 3. Create local:bob (VIEWER) and external oidc:bob (same subject name across providers).
	repoVal, _ := a.Plugins().Service(store.ServiceKeyRepo)
	repo := repoVal.(*mem.Store)
	hash, _ := bcrypt.GenerateFromPassword([]byte("bob-pass"), bcrypt.MinCost)
	if err := repo.CreateUser(context.Background(), "bob", string(hash), "VIEWER"); err != nil {
		t.Fatal(err)
	}
	extBob, err := repo.UpsertExternalUser(context.Background(), "oidc", "bob", "bob", "External Bob", "PENDING")
	if err != nil {
		t.Fatal(err)
	}

	// Mint token for a local PENDING user -> operational endpoints return 403, /api/me returns 200.
	if err := repo.CreateUser(context.Background(), "pendinguser", string(hash), "PENDING"); err != nil {
		t.Fatal(err)
	}
	pendingTok := login(t, srv.URL, "pendinguser", "bob-pass")
	st, _ = doReq(t, http.MethodGet, srv.URL+"/api/me", pendingTok, nil)
	if st != http.StatusOK {
		t.Fatalf("PENDING user should read /api/me, got %d", st)
	}
	st, _ = doReq(t, http.MethodGet, srv.URL+"/api/jobs", pendingTok, nil)
	if st != http.StatusForbidden {
		t.Fatalf("PENDING user must be rejected on /api/jobs, got %d", st)
	}

	// Cross-provider token isolation: token minted for "oidc" is rejected with 401 by local AuthProvider.
	sm := pkgauth.NewSessionManager("dev-only-session-secret-change-me", time.Hour, "")
	oidcBobTok, _, _ := sm.SignToken(pkgauth.Principal{
		Subject: "bob", Username: extBob.Username, Role: "VIEWER", Provider: "oidc",
	})
	st, _ = doReq(t, http.MethodGet, srv.URL+"/api/me", oidcBobTok, nil)
	if st != http.StatusUnauthorized {
		t.Fatalf("expected 401 when presenting oidc token to local AuthProvider, got %d", st)
	}

	// Activate oidc:bob as VIEWER and grant local:bob ONLY (testing cross-provider grant isolation).
	if _, err := repo.UpdateUserRoleAndStatus(context.Background(), extBob.ID, "VIEWER", true); err != nil {
		t.Fatal(err)
	}

	// Admin creates dynamic grant for local:bob with ParamBounds.
	st, grantRaw := doReq(t, http.MethodPost, srv.URL+"/api/grants", adminTok, map[string]any{
		"provider":   "local",
		"subject":    "bob",
		"pluginId":   "mock",
		"appPattern": "mockapp",
		"jobPattern": "demoTask",
		"actions":    []string{"job:trigger"},
		"paramBoundsJson": map[string]any{
			"allowedValues":     map[string][]string{"region": {"us", "eu"}},
			"maxTimeWindowDays": 5,
		},
	})
	if st != http.StatusCreated {
		t.Fatalf("create grant: %d %s", st, grantRaw)
	}
	var grantObj store.UserGrant
	_ = json.Unmarshal(grantRaw, &grantObj)

	bobTok := login(t, srv.URL, "bob", "bob-pass")

	// Cross-provider grant isolation: oidc:bob MUST NOT inherit local:bob's grant!
	okOIDC, _, authzErr := mockPlug.rt.Services.Authorize(context.Background(), &pkgauth.Principal{
		Subject: "bob", Username: extBob.Username, Role: "VIEWER", Provider: "oidc",
	}, pkgauth.ResourceScope{PluginID: "mock", AppName: "mockapp", Handler: "demoTask", JobID: createdJob.ID}, "job:trigger")
	if authzErr != nil {
		t.Fatalf("Authorize oidc:bob err: %v", authzErr)
	}
	if okOIDC {
		t.Fatal("cross-provider grant leak: expected oidc:bob NOT to inherit local:bob's grant")
	}

	// Plugin RequireAction route checks dynamic grants.
	st, _ = doReq(t, http.MethodPost, srv.URL+"/api/plugins/mock/act?app=mockapp&handler=demoTask", bobTok, nil)
	if st != http.StatusOK {
		t.Fatalf("expected plugin RequireAction to allow local:bob, got %d", st)
	}

	// GET /api/jobs/{id}/trigger-spec returns schema + bounds.
	var specResp struct {
		CanTrigger  bool                `json:"canTrigger"`
		ParamBounds *pkgauth.ParamBounds `json:"paramBounds"`
	}
	getJSON(t, srv.URL+"/api/jobs/"+itoa(createdJob.ID)+"/trigger-spec", bobTok, &specResp)
	if !specResp.CanTrigger || specResp.ParamBounds == nil || specResp.ParamBounds.MaxTimeWindowDays != 5 {
		t.Fatalf("unexpected trigger-spec: %+v", specResp)
	}

	// 4. Anti-bypass checks on /trigger: empty/omitted/alias/out-of-bounds must return 403.
	for _, targetID := range []int64{createdJob.ID, emptyDefaultJob.ID} {
		for _, bad := range []string{
			`{}`,
			`{"days":2}`,
			`{"region":"","days":2}`,
			`{"region":"ap","days":2}`,
			`{"rgn":"ap","days":2}`,
			`{"target_region":"ap","days":2}`,
			`{"region":"us","days":12}`,
		} {
			st, _ = doReq(t, http.MethodPost, srv.URL+"/api/jobs/"+itoa(targetID)+"/trigger", bobTok, map[string]any{
				"executorParam": bad,
			})
			if st != http.StatusForbidden && st != http.StatusBadRequest {
				t.Fatalf("expected 403/400 for bypass payload %s on job %d, got %d", bad, targetID, st)
			}
			if st == http.StatusOK {
				t.Fatalf("bypass payload %s on job %d unexpectedly succeeded", bad, targetID)
			}
		}
	}

	// Valid trigger by local:bob -> 200 OK.
	st, trigRaw := doReq(t, http.MethodPost, srv.URL+"/api/jobs/"+itoa(createdJob.ID)+"/trigger", bobTok, map[string]any{
		"executorParam": `{"region":"us","days":3,"api_key":"bob-secret"}`,
	})
	if st != http.StatusOK {
		t.Fatalf("valid trigger failed: %d %s", st, trigRaw)
	}
	var activeLog store.JobLog
	_ = json.Unmarshal(trigRaw, &activeLog)
	if activeLog.TriggeredBy != "local:bob" {
		t.Fatalf("expected triggeredBy local:bob, got %q", activeLog.TriggeredBy)
	}

	// 5. JobPolicy maxConcurrency=1 blocks concurrent trigger while activeLog has handleCode=0.
	st, _ = doReq(t, http.MethodPost, srv.URL+"/api/jobs/"+itoa(createdJob.ID)+"/trigger", bobTok, map[string]any{
		"executorParam": `{"region":"us","days":2}`,
	})
	if st != http.StatusConflict {
		t.Fatalf("expected 409 concurrency_limit while first log is active, got %d", st)
	}

	// Complete first run so retry can execute.
	if err := repo.UpdateHandleResult(context.Background(), activeLog.ID, 200, "done", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	// Narrow local:bob grant to ONLY ["eu"], then try retrying old "us" log -> 403!
	st, _ = doReq(t, http.MethodPut, srv.URL+"/api/grants/"+itoa(grantObj.ID), adminTok, map[string]any{
		"provider":   "local",
		"subject":    "bob",
		"pluginId":   "mock",
		"appPattern": "mockapp",
		"jobPattern": "demoTask",
		"actions":    []string{"job:trigger"},
		"paramBoundsJson": map[string]any{
			"allowedValues":     map[string][]string{"region": {"eu"}},
			"maxTimeWindowDays": 5,
		},
	})
	if st != http.StatusOK {
		t.Fatalf("update grant: %d", st)
	}
	st, _ = doReq(t, http.MethodPost, srv.URL+"/api/logs/"+itoa(activeLog.ID)+"/retry", bobTok, map[string]any{})
	if st != http.StatusForbidden {
		t.Fatalf("expected 403 retrying historical 'us' log under narrowed 'eu' grant, got %d", st)
	}
	st, retryRaw := doReq(t, http.MethodPost, srv.URL+"/api/logs/"+itoa(activeLog.ID)+"/retry", bobTok, map[string]any{
		"executorParam": `{"region":"eu","days":1}`,
	})
	if st != http.StatusOK {
		t.Fatalf("expected retry with authorized 'eu' override to succeed, got %d %s", st, retryRaw)
	}

	// 6. Deactivate bob via PUT /api/users/{id} -> existing valid JWT immediately fails with 403!
	localBob, _ := repo.GetUser(context.Background(), "bob")
	st, _ = doReq(t, http.MethodPut, srv.URL+"/api/users/"+itoa(localBob.ID), adminTok, map[string]any{
		"role": "VIEWER", "isActive": false,
	})
	if st != http.StatusOK {
		t.Fatalf("deactivate user: %d", st)
	}
	st, _ = doReq(t, http.MethodGet, srv.URL+"/api/jobs", bobTok, nil)
	if st != http.StatusForbidden {
		t.Fatalf("expected 403 for deactivated user, got %d", st)
	}
	localAdmin, _ := repo.GetUser(context.Background(), "admin")
	if st, body := doReq(t, http.MethodPut, srv.URL+"/api/users/"+itoa(localAdmin.ID), adminTok, map[string]any{
		"role": "OPERATOR", "isActive": true,
	}); st != http.StatusBadRequest {
		t.Fatalf("expected 400 demoting last active ADMIN, got %d %s", st, body)
	}
	if st, body := doReq(t, http.MethodPut, srv.URL+"/api/users/"+itoa(localAdmin.ID), adminTok, map[string]any{
		"role": "ADMIN", "isActive": false,
	}); st != http.StatusBadRequest {
		t.Fatalf("expected 400 disabling last active ADMIN, got %d %s", st, body)
	}

	// 7. Cookie auth + CSRF verification across core /api and /api/plugins/*.
	loginReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/login", bytes.NewBufferString(`{"username":"admin","password":"admin-pass-1","setCookie":true}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginResp, err := http.DefaultClient.Do(loginReq)
	if err != nil {
		t.Fatal(err)
	}
	var cookieLogin struct {
		CSRFToken string `json:"csrfToken"`
	}
	_ = json.NewDecoder(loginResp.Body).Decode(&cookieLogin)
	loginResp.Body.Close()
	cookies := loginResp.Cookies()
	if len(cookies) < 2 || cookieLogin.CSRFToken == "" {
		t.Fatalf("expected session + csrf cookies, got %+v", cookies)
	}

	// Cookie POST without Origin/CSRF -> 403 on both /api/apps and /api/plugins/mock/ping.
	for _, targetPath := range []string{"/api/apps", "/api/plugins/mock/ping"} {
		badReq, _ := http.NewRequest(http.MethodPost, srv.URL+targetPath, bytes.NewBufferString(`{"appName":"c1","title":"C1","addressType":0}`))
		for _, c := range cookies {
			badReq.AddCookie(c)
		}
		badRes, err := http.DefaultClient.Do(badReq)
		if err != nil {
			t.Fatal(err)
		}
		badRes.Body.Close()
		if badRes.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 CSRF failure on %s, got %d", targetPath, badRes.StatusCode)
		}
	}

	// Cookie POST with matching Origin + X-CSRF-Token succeeds.
	goodReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/plugins/mock/ping", bytes.NewBufferString(`{}`))
	goodReq.Header.Set("Origin", srv.URL)
	goodReq.Header.Set("X-CSRF-Token", cookieLogin.CSRFToken)
	for _, c := range cookies {
		goodReq.AddCookie(c)
	}
	goodRes, err := http.DefaultClient.Do(goodReq)
	if err != nil {
		t.Fatal(err)
	}
	goodRes.Body.Close()
	if goodRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on cookie POST with CSRF, got %d", goodRes.StatusCode)
	}

	// 8. Audit logs record actions and redact sensitive params.
	var auditResp struct {
		Items []store.AuditLog `json:"items"`
		Total int              `json:"total"`
	}
	getJSON(t, srv.URL+"/api/audit-logs?pageSize=50", adminTok, &auditResp)
	if auditResp.Total < 5 {
		t.Fatalf("expected >= 5 audit logs, got %d", auditResp.Total)
	}
	rawAudits, _ := json.Marshal(auditResp.Items)
	if bytes.Contains(rawAudits, []byte("secret-xyz")) || bytes.Contains(rawAudits, []byte("bob-secret")) {
		t.Fatalf("sensitive parameters leaked into audit logs: %s", rawAudits)
	}
	if !bytes.Contains(rawAudits, []byte("***")) {
		t.Fatalf("expected redacted '***' marker in audit logs: %s", rawAudits)
	}

	// Verify reverse shutdown order on Close().
	if err := a.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if slices.Index(lifecycleLog, "stop:alpha-dep") > slices.Index(lifecycleLog, "stop:zz-base") {
		t.Fatalf("expected alpha-dep to stop before zz-base, got %v", lifecycleLog)
	}
}

type headerTestAuthProvider struct {
	id        string
	stateless bool
	rt        pkgauth.AuthRuntime
}

func (h *headerTestAuthProvider) ID() string { return h.id }
func (h *headerTestAuthProvider) Meta() pkgauth.ProviderMeta {
	return pkgauth.ProviderMeta{ID: h.id, Type: "external", DisplayName: "Test External"}
}
func (h *headerTestAuthProvider) Init(_ context.Context, rt pkgauth.AuthRuntime) error {
	h.rt = rt
	return nil
}
func (h *headerTestAuthProvider) Authenticate(_ context.Context, r *http.Request) (*pkgauth.Principal, error) {
	raw := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if raw == "" {
		return nil, nil
	}
	return h.rt.Sessions.ParseToken(raw)
}
func (h *headerTestAuthProvider) RegisterRoutes(chi.Router) {}
func (h *headerTestAuthProvider) Logout(http.ResponseWriter, *http.Request) error {
	return nil
}
func (h *headerTestAuthProvider) AllowStatelessPrincipals() bool { return h.stateless }

func TestM2BoundedJobWritePaginationAndAuthIsolation(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	// 1. Bounded job:write cannot loosen paramsSchema, policyJson, executorType, executorHandler, or appName.
	mockPlug := &fullMockPlugin{lifecycleLog: &[]string{}}
	cfg := app.Config{
		Env:           "development",
		HTTPAddr:      ":0",
		AccessToken:   "sekret",
		Timezone:      "UTC",
		InstanceID:    "m2-bounded-write",
		SessionTTL:    time.Hour,
		AdminUser:     "admin",
		AdminPassword: "admin-pass-1",
	}
	a, err := app.New(
		context.Background(),
		app.WithConfig(cfg),
		app.WithInMemoryStore(),
		app.WithRedisClient(rdb),
		app.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
		app.WithPlugin(mockPlug),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	defer a.Close(context.Background())

	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)

	adminTok := login(t, srv.URL, "admin", "admin-pass-1")
	repoVal, _ := a.Plugins().Service(store.ServiceKeyRepo)
	repo := repoVal.(*mem.Store)

	if st, raw := doReq(t, http.MethodPost, srv.URL+"/api/apps", adminTok, map[string]any{
		"appName": "mockapp", "title": "Mock", "executorType": "mock", "addressType": 0,
	}); st != http.StatusCreated {
		t.Fatalf("create mockapp: %d %s", st, raw)
	}
	if st, raw := doReq(t, http.MethodPost, srv.URL+"/api/apps", adminTok, map[string]any{
		"appName": "otherapp", "title": "Other", "executorType": "mock", "addressType": 0,
	}); st != http.StatusCreated {
		t.Fatalf("create otherapp: %d %s", st, raw)
	}

	hash, _ := bcrypt.GenerateFromPassword([]byte("writer-pass"), bcrypt.MinCost)
	if err := repo.CreateUser(context.Background(), "writer", string(hash), "OPERATOR"); err != nil {
		t.Fatal(err)
	}
	if st, raw := doReq(t, http.MethodPost, srv.URL+"/api/grants", adminTok, map[string]any{
		"provider":   "local",
		"subject":    "writer",
		"pluginId":   "*",
		"appPattern": "*",
		"jobPattern": "*",
		"actions":    []string{"job:write", "job:read"},
		"paramBoundsJson": map[string]any{
			"allowedValues": map[string][]string{"region": {"us", "eu"}},
		},
	}); st != http.StatusCreated {
		t.Fatalf("create writer grant: %d %s", st, raw)
	}
	writerTok := login(t, srv.URL, "writer", "writer-pass")

	// Reject custom paramsSchema, policyJson, or non-inherited executorType on create.
	for name, body := range map[string]map[string]any{
		"customSchema": {
			"appName": "mockapp", "jobDesc": "x", "cron": "0 0 * * * ?", "routeStrategy": "APP_ROUND",
			"executorHandler": "demoTask", "executorParam": `{"region":"us"}`,
			"paramsSchema": map[string]any{"version": "1", "fields": []map[string]any{{"key": "region", "type": "string"}}},
		},
		"customPolicy": {
			"appName": "mockapp", "jobDesc": "x", "cron": "0 0 * * * ?", "routeStrategy": "APP_ROUND",
			"executorHandler": "demoTask", "executorParam": `{"region":"us"}`,
			"policyJson": map[string]any{"maxConcurrency": 5},
		},
		"differentExec": {
			"appName": "mockapp", "executorType": "xxl", "jobDesc": "x", "cron": "0 0 * * * ?", "routeStrategy": "APP_ROUND",
			"executorHandler": "demoTask", "executorParam": `{"region":"us"}`,
		},
	} {
		if st, raw := doReq(t, http.MethodPost, srv.URL+"/api/jobs", writerTok, body); st != http.StatusForbidden {
			t.Fatalf("%s create should return 403, got %d %s", name, st, raw)
		}
	}

	// Valid bounded create inherits app's executorType and empty schema/policy -> 201.
	st, createdRaw := doReq(t, http.MethodPost, srv.URL+"/api/jobs", writerTok, map[string]any{
		"appName": "mockapp", "jobDesc": "bounded-job", "cron": "0 0 * * * ?", "routeStrategy": "APP_ROUND",
		"executorHandler": "demoTask", "executorParam": `{"region":"us"}`,
	})
	if st != http.StatusCreated {
		t.Fatalf("valid bounded create failed: %d %s", st, createdRaw)
	}
	var created store.Job
	_ = json.Unmarshal(createdRaw, &created)

	// Reject modifying paramsSchema, policyJson, executorType, executorHandler, or appName on update.
	for name, body := range map[string]map[string]any{
		"schema": {
			"appName": "mockapp", "executorType": "mock", "jobDesc": "bounded-job", "cron": "0 0 * * * ?", "routeStrategy": "APP_ROUND",
			"executorHandler": "demoTask", "executorParam": `{"region":"us"}`,
			"paramsSchema": map[string]any{"version": "1", "fields": []map[string]any{{"key": "extra", "type": "string"}}},
		},
		"policy": {
			"appName": "mockapp", "executorType": "mock", "jobDesc": "bounded-job", "cron": "0 0 * * * ?", "routeStrategy": "APP_ROUND",
			"executorHandler": "demoTask", "executorParam": `{"region":"us"}`,
			"policyJson": map[string]any{"maxConcurrency": 9},
		},
		"execType": {
			"appName": "mockapp", "executorType": "xxl", "jobDesc": "bounded-job", "cron": "0 0 * * * ?", "routeStrategy": "APP_ROUND",
			"executorHandler": "demoTask", "executorParam": `{"region":"us"}`,
		},
		"handler": {
			"appName": "mockapp", "executorType": "mock", "jobDesc": "bounded-job", "cron": "0 0 * * * ?", "routeStrategy": "APP_ROUND",
			"executorHandler": "otherTask", "executorParam": `{"region":"us"}`,
		},
		"appName": {
			"appName": "otherapp", "executorType": "mock", "jobDesc": "bounded-job", "cron": "0 0 * * * ?", "routeStrategy": "APP_ROUND",
			"executorHandler": "demoTask", "executorParam": `{"region":"us"}`,
		},
	} {
		if st, raw := doReq(t, http.MethodPut, srv.URL+"/api/jobs/"+itoa(created.ID), writerTok, body); st != http.StatusForbidden {
			t.Fatalf("%s update should return 403, got %d %s", name, st, raw)
		}
	}

	// Safe bounded update (jobDesc + authorized executorParam) -> 200.
	if st, raw := doReq(t, http.MethodPut, srv.URL+"/api/jobs/"+itoa(created.ID), writerTok, map[string]any{
		"appName": "mockapp", "executorType": "mock", "jobDesc": "bounded-job-v2", "cron": "0 0 * * * ?", "routeStrategy": "APP_ROUND",
		"executorHandler": "demoTask", "executorParam": `{"region":"eu"}`,
	}); st != http.StatusOK {
		t.Fatalf("valid bounded update failed: %d %s", st, raw)
	}

	// 2. Non-stateless external provider rejects unknown user not present in users store (401).
	extStrict := &headerTestAuthProvider{id: "ext", stateless: false}
	cfgStrict := app.Config{Env: "development", HTTPAddr: ":0", AccessToken: "sekret", Timezone: "UTC", InstanceID: "m2-ext-strict", SessionTTL: time.Hour, AuthProvider: "ext"}
	appStrict, err := app.New(context.Background(), app.WithConfig(cfgStrict), app.WithInMemoryStore(), app.WithRedisClient(rdb), app.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), app.WithAuthProvider(extStrict))
	if err != nil {
		t.Fatalf("appStrict: %v", err)
	}
	defer appStrict.Close(context.Background())
	srvStrict := httptest.NewServer(appStrict.Handler())
	t.Cleanup(srvStrict.Close)

	sm := pkgauth.NewSessionManager("dev-only-session-secret-change-me", time.Hour, "")
	ghostTok, _, _ := sm.SignToken(pkgauth.Principal{Subject: "ghost", Username: "ghost", Role: "OPERATOR", Provider: "ext"})
	if st, raw := doReq(t, http.MethodGet, srvStrict.URL+"/api/jobs", ghostTok, nil); st != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unprovisioned external user on non-stateless provider, got %d %s", st, raw)
	}

	// 3. Stateless provider + restricted Grant user pagination across 25 jobs / 25 logs.
	extStateless := &headerTestAuthProvider{id: "ext", stateless: true}
	appPaged, err := app.New(context.Background(), app.WithConfig(cfgStrict), app.WithInMemoryStore(), app.WithRedisClient(rdb), app.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), app.WithAuthProvider(extStateless))
	if err != nil {
		t.Fatalf("appPaged: %v", err)
	}
	defer appPaged.Close(context.Background())
	pagedRepoVal, _ := appPaged.Plugins().Service(store.ServiceKeyRepo)
	pagedRepo := pagedRepoVal.(*mem.Store)
	if _, err := pagedRepo.CreateApp(context.Background(), store.App{AppName: "pagedapp", Title: "Paged", AddressType: 0}); err != nil {
		t.Fatal(err)
	}
	var oldestJob store.Job
	for i := 1; i <= 25; i++ {
		jb, err := pagedRepo.CreateJob(context.Background(), store.Job{
			AppName: "pagedapp", JobDesc: "j" + itoa(int64(i)), Cron: "0 0 * * * ?",
			RouteStrategy: "APP_ROUND", BlockStrategy: "SERIAL_EXECUTION",
			ExecutorHandler: "h" + itoa(int64(i)), GlueType: "BEAN", MisfireStrategy: "DO_NOTHING",
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pagedRepo.InsertLog(context.Background(), store.JobLog{
			JobID: jb.ID, AppName: "pagedapp", ExecutorType: "xxl", ExecutorHandler: jb.ExecutorHandler,
			TriggerTime: time.Now().UTC(), TriggerTimeMs: int64(1000 + i), RouteStrategy: "APP_ROUND", Attempt: 1,
		}); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			oldestJob = jb
		}
	}
	actionsRaw, _ := json.Marshal([]string{"job:read"})
	if _, err := pagedRepo.CreateGrant(context.Background(), store.UserGrant{
		Provider: "ext", Subject: "contractor1", PluginID: "xxl",
		AppPattern: "pagedapp", JobPattern: oldestJob.ExecutorHandler,
		Actions: actionsRaw, ParamBoundsJSON: json.RawMessage(`{}`), Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	srvPaged := httptest.NewServer(appPaged.Handler())
	t.Cleanup(srvPaged.Close)

	contractorTok, _, _ := sm.SignToken(pkgauth.Principal{
		Subject: "contractor1", Username: "contractor1", Role: "CONTRACTOR", Provider: "ext",
	})

	var jobsResp struct {
		Items []store.Job `json:"items"`
		Total int         `json:"total"`
	}
	getJSON(t, srvPaged.URL+"/api/jobs?page=1&pageSize=10", contractorTok, &jobsResp)
	if jobsResp.Total != 1 || len(jobsResp.Items) != 1 || jobsResp.Items[0].ID != oldestJob.ID {
		t.Fatalf("expected 1 granted job (id=%d) on page 1 with total=1, got %+v", oldestJob.ID, jobsResp)
	}

	var logsResp struct {
		Items []store.JobLog `json:"items"`
		Total int            `json:"total"`
	}
	getJSON(t, srvPaged.URL+"/api/logs?page=1&pageSize=10", contractorTok, &logsResp)
	if logsResp.Total != 1 || len(logsResp.Items) != 1 || logsResp.Items[0].JobID != oldestJob.ID {
		t.Fatalf("expected 1 granted log (jobId=%d) on page 1 with total=1, got %+v", oldestJob.ID, logsResp)
	}
}

func TestM3WSAgentHTTPAPIAndSSEStream(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	wsPlug := wsagent.New(
		wsagent.WithPodID("m3-pod-1"),
		wsagent.WithHeartbeatTTL(5*time.Second),
		wsagent.WithRPCTimeout(3*time.Second),
	)
	cfg := app.Config{
		Env:            "development",
		HTTPAddr:       ":0",
		AccessToken:    "m3-sekret",
		Timezone:       "UTC",
		InstanceID:     "m3-app-test",
		SessionTTL:     time.Hour,
		AdminUser:      "admin",
		AdminPassword:  "admin-pass-m3",
		WSAgentEnabled: true,
	}
	a, err := app.New(
		context.Background(),
		app.WithConfig(cfg),
		app.WithInMemoryStore(),
		app.WithRedisClient(rdb),
		app.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
		app.WithPlugin(wsPlug),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	defer a.Close(context.Background())

	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)

	client := sdkws.NewClient(sdkws.Config{
		ServerURL:         srv.URL,
		Token:             "m3-sekret",
		NodeID:            "app-node-1",
		AppName:           "wsapp",
		Labels:            map[string]string{"env": "ci"},
		HeartbeatInterval: 200 * time.Millisecond,
		LogFlushInterval:  20 * time.Millisecond,
		Logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	client.RegisterHandler("streamDemo", func(_ context.Context, tc *sdkws.TaskContext) error {
		tc.Log("stream-line-1")
		time.Sleep(80 * time.Millisecond)
		tc.Log("stream-line-2")
		return nil
	})
	client.RegisterRPC("agent.ping", func(_ context.Context, _ json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`{"pong":true}`), nil
	})

	clientCtx, cancelClient := context.WithCancel(context.Background())
	clientDone := make(chan error, 1)
	go func() {
		clientDone <- client.Run(clientCtx)
	}()
	t.Cleanup(func() {
		cancelClient()
		<-clientDone
	})

	adminTok := login(t, srv.URL, "admin", "admin-pass-m3")

	// Wait for app-node-1 to register in GET /api/plugins/wsagent/nodes.
	deadline := time.Now().Add(4 * time.Second)
	for {
		var nodesResp struct {
			Items []wsagent.NodeInfo `json:"items"`
		}
		getJSON(t, srv.URL+"/api/plugins/wsagent/nodes?app=wsapp", adminTok, &nodesResp)
		if len(nodesResp.Items) == 1 && nodesResp.Items[0].NodeID == "app-node-1" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for app-node-1 in /api/plugins/wsagent/nodes")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Verify /rpc HTTP endpoint on wsagent plugin.
	if st, raw := doReq(t, http.MethodPost, srv.URL+"/api/plugins/wsagent/nodes/app-node-1/rpc", adminTok, map[string]any{
		"method": "agent.ping",
	}); st != http.StatusOK || !bytes.Contains(raw, []byte(`"pong":true`)) {
		t.Fatalf("RPC HTTP failed: %d %s", st, raw)
	}

	// Create wsapp & streamDemo job.
	if st, raw := doReq(t, http.MethodPost, srv.URL+"/api/apps", adminTok, map[string]any{
		"appName": "wsapp", "title": "WS App", "executorType": "wsagent", "addressType": 0,
	}); st != http.StatusCreated {
		t.Fatalf("create wsapp: %d %s", st, raw)
	}
	st, jobRaw := doReq(t, http.MethodPost, srv.URL+"/api/jobs", adminTok, map[string]any{
		"appName":         "wsapp",
		"jobDesc":         "ws-stream-job",
		"cron":            "0 0 * * * ?",
		"routeStrategy":   "APP_ROUND",
		"executorHandler": "streamDemo",
		"policyJson":      map[string]any{"maxConcurrency": 1},
	})
	if st != http.StatusCreated {
		t.Fatalf("create ws job: %d %s", st, jobRaw)
	}
	var wsJob store.Job
	_ = json.Unmarshal(jobRaw, &wsJob)

	// Trigger and stream SSE events via GET /api/logs/{id}/stream.
	st, trigRaw := doReq(t, http.MethodPost, srv.URL+"/api/jobs/"+itoa(wsJob.ID)+"/trigger", adminTok, map[string]any{})
	if st != http.StatusOK {
		t.Fatalf("trigger ws job: %d %s", st, trigRaw)
	}
	var wsLog store.JobLog
	_ = json.Unmarshal(trigRaw, &wsLog)
	if wsLog.ExecutorType != "wsagent" || wsLog.ExecutorAddress != "app-node-1" {
		t.Fatalf("unexpected ws log: %+v", wsLog)
	}

	// Unauthenticated SSE request rejected with 401.
	if st, _ := doReq(t, http.MethodGet, srv.URL+"/api/logs/"+itoa(wsLog.ID)+"/stream", "", nil); st != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated SSE stream, got %d", st)
	}

	streamCtx, cancelStream := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelStream()
	sseReq, err := http.NewRequestWithContext(streamCtx, http.MethodGet, srv.URL+"/api/logs/"+itoa(wsLog.ID)+"/stream?fromLineNum=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	sseReq.Header.Set("Authorization", "Bearer "+adminTok)
	sseRes, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseRes.Body.Close()
	if sseRes.StatusCode != http.StatusOK || !strings.HasPrefix(sseRes.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected SSE response: status=%d content-type=%q", sseRes.StatusCode, sseRes.Header.Get("Content-Type"))
	}

	var sseBody strings.Builder
	sc := bufio.NewScanner(sseRes.Body)
	for sc.Scan() {
		line := sc.Text()
		sseBody.WriteString(line)
		sseBody.WriteByte('\n')
		if strings.Contains(line, `"done":true`) {
			break
		}
	}
	if scErr := sc.Err(); scErr != nil {
		t.Fatalf("SSE read error: %v", scErr)
	}
	fullSSE := sseBody.String()
	if !strings.Contains(fullSSE, "stream-line-1") || !strings.Contains(fullSSE, "stream-line-2") || !strings.Contains(fullSSE, "event: done") {
		t.Fatalf("unexpected SSE content:\n%s", fullSSE)
	}

	// Confirm JobLog reached handleCode=200.
	deadline = time.Now().Add(3 * time.Second)
	for {
		var check store.JobLog
		getJSON(t, srv.URL+"/api/logs/"+itoa(wsLog.ID), adminTok, &check)
		if check.HandleCode == 200 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("ws log never transitioned to handleCode=200: %+v", check)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Non-streaming executor (xxl) returns 501 Not Implemented on /stream.
	repoVal, _ := a.Plugins().Service(store.ServiceKeyRepo)
	repo := repoVal.(*mem.Store)
	if _, err := repo.CreateApp(context.Background(), store.App{AppName: "xxlapp", Title: "XXL", AddressType: 0}); err != nil {
		t.Fatal(err)
	}
	xxlLog, err := repo.InsertLog(context.Background(), store.JobLog{
		JobID: 999, AppName: "xxlapp", ExecutorType: "xxl", ExecutorAddress: "http://127.0.0.1:9999/",
		ExecutorHandler: "demo", TriggerTime: time.Now().UTC(), TriggerTimeMs: time.Now().UTC().UnixMilli(),
		RouteStrategy: "RANDOM", Attempt: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := doReq(t, http.MethodGet, srv.URL+"/api/logs/"+itoa(xxlLog.ID)+"/stream", adminTok, nil); st != http.StatusNotImplemented {
		t.Fatalf("expected 501 Not Implemented for non-streaming xxl log, got %d", st)
	}

	// Terminal chunkless wsagent logs (timeout & no-target failed trigger) close SSE immediately.
	termLog, err := repo.InsertLog(context.Background(), store.JobLog{
		JobID: wsJob.ID, AppName: "wsapp", ExecutorType: "wsagent", ExecutorAddress: "app-node-1",
		ExecutorHandler: "streamDemo", TriggerTime: time.Now().UTC(), TriggerTimeMs: time.Now().UTC().UnixMilli(),
		TriggerCode: 200, HandleCode: 502, HandleMsg: "execution timeout", RouteStrategy: "APP_ROUND", Attempt: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	noTargetLog, err := repo.InsertLog(context.Background(), store.JobLog{
		JobID: wsJob.ID, AppName: "wsapp", ExecutorType: "wsagent", ExecutorAddress: "",
		ExecutorHandler: "streamDemo", TriggerTime: time.Now().UTC(), TriggerTimeMs: time.Now().UTC().UnixMilli() + 1,
		TriggerCode: 500, TriggerMsg: "no live executor", RouteStrategy: "APP_ROUND", Attempt: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, checkID := range []int64{termLog.ID, noTargetLog.ID} {
		tCtx, tCancel := context.WithTimeout(context.Background(), 2*time.Second)
		tReq, _ := http.NewRequestWithContext(tCtx, http.MethodGet, srv.URL+"/api/logs/"+itoa(checkID)+"/stream", nil)
		tReq.Header.Set("Authorization", "Bearer "+adminTok)
		tRes, err := http.DefaultClient.Do(tReq)
		if err != nil {
			tCancel()
			t.Fatalf("SSE request terminal log %d: %v", checkID, err)
		}
		rawSSE, _ := io.ReadAll(tRes.Body)
		tRes.Body.Close()
		tCancel()
		if tRes.StatusCode != http.StatusOK || !bytes.Contains(rawSSE, []byte("event: done")) {
			t.Fatalf("expected immediate event: done for terminal log %d, status=%d body=%s", checkID, tRes.StatusCode, rawSSE)
		}
	}

	// Node RPC scoping: OPERATOR without wsagent:rpc gets 403; explicit grant unlocks 200.
	opHash, _ := bcrypt.GenerateFromPassword([]byte("op-pass"), bcrypt.MinCost)
	if err := repo.CreateUser(context.Background(), "opuser", string(opHash), "OPERATOR"); err != nil {
		t.Fatal(err)
	}
	opTok := login(t, srv.URL, "opuser", "op-pass")
	var opManifestBefore struct {
		Capabilities map[string]bool `json:"capabilities"`
	}
	getJSON(t, srv.URL+"/api/plugins/manifest", opTok, &opManifestBefore)
	if opManifestBefore.Capabilities["wsagent:rpc"] {
		t.Fatalf("expected OPERATOR manifest.capabilities[\"wsagent:rpc\"] to be false before grant")
	}
	if st, raw := doReq(t, http.MethodPost, srv.URL+"/api/plugins/wsagent/nodes/app-node-1/rpc", opTok, map[string]any{
		"method": "agent.ping",
	}); st != http.StatusForbidden {
		t.Fatalf("expected 403 for OPERATOR without wsagent:rpc grant, got %d %s", st, raw)
	}
	if st, raw := doReq(t, http.MethodPost, srv.URL+"/api/grants", adminTok, map[string]any{
		"provider":   "local",
		"subject":    "opuser",
		"pluginId":   "wsagent",
		"appPattern": "wsapp",
		"jobPattern": "*",
		"actions":    []string{"wsagent:rpc"},
	}); st != http.StatusCreated {
		t.Fatalf("grant wsagent:rpc failed: %d %s", st, raw)
	}
	var opManifestAfter struct {
		Capabilities map[string]bool `json:"capabilities"`
	}
	getJSON(t, srv.URL+"/api/plugins/manifest", opTok, &opManifestAfter)
	if !opManifestAfter.Capabilities["wsagent:rpc"] {
		t.Fatalf("expected OPERATOR manifest.capabilities[\"wsagent:rpc\"] to be true after grant")
	}
	if st, raw := doReq(t, http.MethodPost, srv.URL+"/api/plugins/wsagent/nodes/app-node-1/rpc", opTok, map[string]any{
		"method": "agent.ping",
	}); st != http.StatusOK || !bytes.Contains(raw, []byte(`"pong":true`)) {
		t.Fatalf("expected 200 after wsagent:rpc grant, got %d %s", st, raw)
	}

	// Restricted Grant user node filtering across multiple apps.
	otherClient := sdkws.NewClient(sdkws.Config{
		ServerURL:         srv.URL,
		Token:             "m3-sekret",
		NodeID:            "other-node-1",
		AppName:           "otherapp",
		HeartbeatInterval: 200 * time.Millisecond,
		Logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	otherCtx, cancelOther := context.WithCancel(context.Background())
	otherDone := make(chan error, 1)
	go func() { otherDone <- otherClient.Run(otherCtx) }()
	t.Cleanup(func() {
		cancelOther()
		<-otherDone
	})
	deadline = time.Now().Add(4 * time.Second)
	for {
		var nodesResp struct {
			Items []wsagent.NodeInfo `json:"items"`
		}
		getJSON(t, srv.URL+"/api/plugins/wsagent/nodes", adminTok, &nodesResp)
		if len(nodesResp.Items) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for other-node-1: %+v", nodesResp)
		}
		time.Sleep(20 * time.Millisecond)
	}

	limHash, _ := bcrypt.GenerateFromPassword([]byte("lim-pass"), bcrypt.MinCost)
	if err := repo.CreateUser(context.Background(), "limited", string(limHash), "LIMITED"); err != nil {
		t.Fatal(err)
	}
	if st, raw := doReq(t, http.MethodPost, srv.URL+"/api/grants", adminTok, map[string]any{
		"provider":   "local",
		"subject":    "limited",
		"pluginId":   "wsagent",
		"appPattern": "wsapp",
		"jobPattern": "*",
		"actions":    []string{"job:read"},
	}); st != http.StatusCreated {
		t.Fatalf("grant limited job:read failed: %d %s", st, raw)
	}
	limTok := login(t, srv.URL, "limited", "lim-pass")
	var limNodes struct {
		Items []wsagent.NodeInfo `json:"items"`
	}
	getJSON(t, srv.URL+"/api/plugins/wsagent/nodes", limTok, &limNodes)
	if len(limNodes.Items) != 1 || limNodes.Items[0].NodeID != "app-node-1" {
		t.Fatalf("expected restricted Grant user to see only wsapp node [app-node-1], got %+v", limNodes.Items)
	}
	if st, _ := doReq(t, http.MethodGet, srv.URL+"/api/plugins/wsagent/nodes/other-node-1", limTok, nil); st != http.StatusForbidden {
		t.Fatalf("expected 403 accessing otherapp node, got %d", st)
	}
}

func login(t *testing.T, base, user, pass string) string {
	t.Helper()
	st, raw := doReq(t, http.MethodPost, base+"/api/login", "", map[string]any{"username": user, "password": pass})
	if st != 200 {
		t.Fatalf("login %d %s", st, raw)
	}
	var resp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || resp.Token == "" {
		t.Fatal(err)
	}
	return resp.Token
}

func doReq(t *testing.T, method, url, token string, body any) (int, []byte) {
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
	st, raw := doReq(t, http.MethodGet, url, token, nil)
	if st != 200 {
		t.Fatalf("GET %s %d %s", url, st, raw)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatalf("json %s: %v", raw, err)
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return strings.TrimSpace(string(b))
}

type forbiddenLogPlugin struct {
	forbid atomic.Bool
}

func (f *forbiddenLogPlugin) ID() string          { return "fmock" }
func (f *forbiddenLogPlugin) Name() string        { return "Forbidden Log Mock" }
func (f *forbiddenLogPlugin) Version() string     { return "0.2.1" }
func (f *forbiddenLogPlugin) Description() string { return "Tests ErrForbidden mapping" }
func (f *forbiddenLogPlugin) ExecutorType() string {
	return "fmock"
}
func (f *forbiddenLogPlugin) ResolveTargets(context.Context, plugin.TargetRequest) ([]plugin.TargetInstance, error) {
	return []plugin.TargetInstance{{Address: "fmock-1", TTLSeconds: 30}}, nil
}
func (f *forbiddenLogPlugin) Beat(context.Context, string) error { return nil }
func (f *forbiddenLogPlugin) Dispatch(context.Context, plugin.DispatchRequest) (plugin.DispatchResult, error) {
	return plugin.DispatchResult{Code: 200, Message: "ok"}, nil
}
func (f *forbiddenLogPlugin) Kill(context.Context, plugin.KillRequest) (plugin.KillResult, error) {
	return plugin.KillResult{Code: 200, Message: "ok"}, nil
}
func (f *forbiddenLogPlugin) FetchLog(context.Context, plugin.LogRequest) (plugin.LogChunk, error) {
	if f.forbid.Load() {
		return plugin.LogChunk{}, fmt.Errorf("tenant mismatch: %w", plugin.ErrForbidden)
	}
	return plugin.LogChunk{}, errors.New("backend unreachable")
}
func (f *forbiddenLogPlugin) StreamLog(context.Context, plugin.LogRequest) (<-chan plugin.LogEvent, error) {
	if f.forbid.Load() {
		return nil, fmt.Errorf("tenant stream denied: %w", plugin.ErrForbidden)
	}
	return nil, errors.New("stream backend unreachable")
}

func TestExecutorLogAndStreamErrForbidden(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	fp := &forbiddenLogPlugin{}
	fp.forbid.Store(true)

	a, err := app.New(
		context.Background(),
		app.WithConfig(app.Config{
			AccessToken:         "tok-forbid",
			SessionSecret:       "forbid-session-secret-1234567890",
			SessionTTL:          time.Hour,
			Timezone:            "UTC",
			InstanceID:          "forbid-test",
			AdminUser:     "admin",
			AdminPassword: "admin-pass-1",
			TriggerPath:   "/run",
		}),
		app.WithInMemoryStore(),
		app.WithRedisClient(rdb),
		app.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
		app.WithPlugin(fp),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })

	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)

	tok := login(t, srv.URL, "admin", "admin-pass-1")
	if st, raw := doReq(t, http.MethodPost, srv.URL+"/api/apps", tok, map[string]any{
		"appName": "fapp", "title": "F App", "executorType": "fmock",
	}); st != http.StatusCreated {
		t.Fatalf("create app: %d %s", st, raw)
	}
	st, jobRaw := doReq(t, http.MethodPost, srv.URL+"/api/jobs", tok, map[string]any{
		"appName": "fapp", "executorType": "fmock", "jobDesc": "fjob", "cron": "0 0 * * * ?",
		"routeStrategy": "APP_ROUND", "executorHandler": "run",
	})
	if st != http.StatusCreated {
		t.Fatalf("create job: %d %s", st, jobRaw)
	}
	var created store.Job
	_ = json.Unmarshal(jobRaw, &created)

	st, logRaw := doReq(t, http.MethodPost, srv.URL+"/api/jobs/"+itoa(created.ID)+"/trigger", tok, map[string]any{})
	if st != http.StatusOK {
		t.Fatalf("trigger job: %d %s", st, logRaw)
	}
	var logRow store.JobLog
	_ = json.Unmarshal(logRaw, &logRow)

	// plugin.ErrForbidden -> 403 Forbidden on both /executor-log and /stream.
	if st, body := doReq(t, http.MethodGet, srv.URL+"/api/logs/"+itoa(logRow.ID)+"/executor-log?fromLineNum=1", tok, nil); st != http.StatusForbidden {
		t.Fatalf("expected 403 for ErrForbidden on executor-log, got %d %s", st, body)
	}
	if st, body := doReq(t, http.MethodGet, srv.URL+"/api/logs/"+itoa(logRow.ID)+"/stream?fromLineNum=1", tok, nil); st != http.StatusForbidden {
		t.Fatalf("expected 403 for ErrForbidden on stream, got %d %s", st, body)
	}

	// Non-forbidden error still maps to 502 Bad Gateway.
	fp.forbid.Store(false)
	if st, body := doReq(t, http.MethodGet, srv.URL+"/api/logs/"+itoa(logRow.ID)+"/executor-log?fromLineNum=1", tok, nil); st != http.StatusBadGateway {
		t.Fatalf("expected 502 for generic error on executor-log, got %d %s", st, body)
	}
	if st, body := doReq(t, http.MethodGet, srv.URL+"/api/logs/"+itoa(logRow.ID)+"/stream?fromLineNum=1", tok, nil); st != http.StatusBadGateway {
		t.Fatalf("expected 502 for generic error on stream, got %d %s", st, body)
	}
}

func TestLogoutCSRFProtection(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	a, err := app.New(
		context.Background(),
		app.WithConfig(app.Config{
			AccessToken:         "tok-logout",
			SessionSecret:       "logout-session-secret-1234567890",
			SessionTTL:          time.Hour,
			Timezone:            "UTC",
			InstanceID:          "logout-csrf-test",
			AdminUser:     "admin",
			AdminPassword: "admin-pass-1",
			CSRFEnabled:   true,
			TriggerPath:   "/run",
		}),
		app.WithInMemoryStore(),
		app.WithRedisClient(rdb),
		app.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })

	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)

	// Cookie login.
	loginReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/login", bytes.NewBufferString(`{"username":"admin","password":"admin-pass-1","setCookie":true}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginResp, err := http.DefaultClient.Do(loginReq)
	if err != nil {
		t.Fatal(err)
	}
	var loginBody struct {
		Token     string `json:"token"`
		CSRFToken string `json:"csrfToken"`
	}
	_ = json.NewDecoder(loginResp.Body).Decode(&loginBody)
	loginResp.Body.Close()
	cookies := loginResp.Cookies()
	if loginResp.StatusCode != http.StatusOK || len(cookies) < 2 || loginBody.CSRFToken == "" || loginBody.Token == "" {
		t.Fatalf("unexpected cookie login response: %d cookies=%+v body=%+v", loginResp.StatusCode, cookies, loginBody)
	}

	// Cross-site / missing CSRF cookie logouts MUST be blocked with 403.
	for _, tc := range []struct {
		name   string
		origin string
		csrf   string
	}{
		{name: "missing origin and csrf"},
		{name: "evil origin with csrf", origin: "https://evil.example", csrf: loginBody.CSRFToken},
		{name: "valid origin wrong csrf", origin: srv.URL, csrf: "wrong-csrf"},
	} {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/logout", bytes.NewBufferString(`{}`))
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if tc.csrf != "" {
			req.Header.Set("X-CSRF-Token", tc.csrf)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("%s: expected 403 on cross-site/invalid CSRF logout, got %d", tc.name, res.StatusCode)
		}
	}

	// Cookie session must still be intact after blocked CSRF logouts.
	meReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/me", nil)
	for _, c := range cookies {
		meReq.AddCookie(c)
	}
	meRes, err := http.DefaultClient.Do(meReq)
	if err != nil {
		t.Fatal(err)
	}
	meRes.Body.Close()
	if meRes.StatusCode != http.StatusOK {
		t.Fatalf("expected session cookie to remain valid after blocked CSRF logouts, got %d", meRes.StatusCode)
	}

	// Same-origin Cookie logout with valid CSRF succeeds (200) and clears cookies.
	validReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/logout", bytes.NewBufferString(`{}`))
	validReq.Header.Set("Origin", srv.URL)
	validReq.Header.Set("X-CSRF-Token", loginBody.CSRFToken)
	for _, c := range cookies {
		validReq.AddCookie(c)
	}
	validRes, err := http.DefaultClient.Do(validReq)
	if err != nil {
		t.Fatal(err)
	}
	clearedCookies := validRes.Cookies()
	validRes.Body.Close()
	if validRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on valid CSRF logout, got %d", validRes.StatusCode)
	}
	var clearedSess, clearedCSRF bool
	for _, c := range clearedCookies {
		if c.Name == pkgauth.DefaultSessionCookieName && c.MaxAge < 0 {
			clearedSess = true
		}
		if c.Name == pkgauth.DefaultCSRFCookieName && c.MaxAge < 0 {
			clearedCSRF = true
		}
	}
	if !clearedSess || !clearedCSRF {
		t.Fatalf("expected session and csrf cookies cleared on logout, got %+v", clearedCookies)
	}

	// Bearer-authenticated logout is unaffected by CSRF checks (no Origin / no X-CSRF-Token -> 200).
	if st, raw := doReq(t, http.MethodPost, srv.URL+"/api/logout", loginBody.Token, map[string]any{}); st != http.StatusOK {
		t.Fatalf("expected 200 on Bearer logout without CSRF, got %d %s", st, raw)
	}
}
