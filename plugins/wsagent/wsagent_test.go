package wsagent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"

	"github.com/roundjob/roundjob/pkg/auth"
	"github.com/roundjob/roundjob/pkg/plugin"
	sdkws "github.com/roundjob/roundjob/pkg/wsagent"
	"github.com/roundjob/roundjob/plugins/wsagent"
)

type mockCoreServices struct {
	mu      sync.Mutex
	active  map[int64]plugin.ActiveLogSnapshot
	results map[int64]plugin.ExecutionResult
	doneCh  chan plugin.ExecutionResult
}

func newMockCoreServices() *mockCoreServices {
	return &mockCoreServices{
		active:  map[int64]plugin.ActiveLogSnapshot{},
		results: map[int64]plugin.ExecutionResult{},
		doneCh:  make(chan plugin.ExecutionResult, 32),
	}
}

func (m *mockCoreServices) AddActive(logID, jobID int64, appName, nodeID string) {
	m.mu.Lock()
	m.active[logID] = plugin.ActiveLogSnapshot{
		LogID:           logID,
		JobID:           jobID,
		AppName:         appName,
		ExecutorType:    wsagent.PluginID,
		ExecutorAddress: nodeID,
		TriggerTime:     time.Now().UTC(),
	}
	m.mu.Unlock()
}

func (m *mockCoreServices) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.active)
}

func (m *mockCoreServices) Result(logID int64) (plugin.ExecutionResult, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.results[logID]
	return r, ok
}

func (m *mockCoreServices) ReportExecutionResult(_ context.Context, res plugin.ExecutionResult) error {
	m.mu.Lock()
	m.results[res.LogID] = res
	delete(m.active, res.LogID)
	m.mu.Unlock()
	select {
	case m.doneCh <- res:
	default:
	}
	return nil
}

func (m *mockCoreServices) SetRegistryInstanceCount(int) {}
func (m *mockCoreServices) GetApp(context.Context, string) (plugin.AppSnapshot, error) {
	return plugin.AppSnapshot{}, nil
}
func (m *mockCoreServices) GetJob(context.Context, int64) (plugin.JobSnapshot, error) {
	return plugin.JobSnapshot{}, nil
}
func (m *mockCoreServices) ListActiveLogs(_ context.Context, execType string) ([]plugin.ActiveLogSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []plugin.ActiveLogSnapshot
	for _, item := range m.active {
		if item.ExecutorType == execType {
			out = append(out, item)
		}
	}
	return out, nil
}
func (m *mockCoreServices) TriggerJob(context.Context, *auth.Principal, int64, *string) (plugin.TriggerResult, error) {
	return plugin.TriggerResult{}, nil
}
func (m *mockCoreServices) Authorize(context.Context, *auth.Principal, auth.ResourceScope, string) (bool, *auth.ParamBounds, error) {
	return true, nil, nil
}
func (m *mockCoreServices) AppendAudit(context.Context, plugin.AuditEntry) error { return nil }

type testRegistrar struct {
	root chi.Router
}

func (t *testRegistrar) Authenticated(fn func(r chi.Router)) {
	if fn != nil {
		t.root.Route("/api/plugins/wsagent", fn)
	}
}
func (t *testRegistrar) Public(fn func(r chi.Router)) {
	if fn != nil {
		t.root.Route("/api/plugins/wsagent/public", fn)
	}
}
func (t *testRegistrar) CustomRoot(string, plugin.RootMountOptions, func(chi.Router)) {}
func (t *testRegistrar) RequirePerm(string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler { return next }
}
func (t *testRegistrar) RequireAction(string, func(*http.Request) auth.ResourceScope) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler { return next }
}

func startTestPod(
	t *testing.T,
	podID string,
	rdb *redis.Client,
	svc *mockCoreServices,
	opts ...wsagent.Option,
) (*wsagent.Plugin, plugin.Runtime, *httptest.Server) {
	t.Helper()
	allOpts := append([]wsagent.Option{wsagent.WithPodID(podID)}, opts...)
	plug := wsagent.New(allOpts...)
	reg := plugin.NewRegistry()
	_ = reg.Add(plug)
	rt := (plugin.Runtime{
		InstanceID: podID,
		Env:        "test",
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Redis:      rdb,
		Config: plugin.ConfigView{
			InstanceID:              podID,
			AccessToken:             "pod-secret-token",
			WSAgentEnabled:          true,
			WSAgentHeartbeatTTL:     2 * time.Second,
			WSAgentOrphanGrace:      2 * time.Second,
			WSAgentMaxLogBytes:      1024 * 1024,
			WSAgentLogRetentionDays: 7,
		},
		Services: svc,
	}).AttachRegistry(reg)
	if err := plug.Start(context.Background(), rt); err != nil {
		t.Fatalf("start pod %s: %v", podID, err)
	}
	r := chi.NewRouter()
	plug.RegisterRoutes(&testRegistrar{root: r})
	srv := httptest.NewServer(r)
	t.Cleanup(func() {
		srv.Close()
		_ = plug.Stop(context.Background())
	})
	return plug, rt, srv
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestTwoReplicaCrossPodRoutingKillRPCAndStream(t *testing.T) {
	mr := miniredis.RunT(t)
	rdbA := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	rdbB := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() {
		_ = rdbA.Close()
		_ = rdbB.Close()
	})

	svc := newMockCoreServices()
	_, _, srvA := startTestPod(t, "pod-a", rdbA, svc, wsagent.WithRPCTimeout(3*time.Second))
	podB, _, _ := startTestPod(t, "pod-b", rdbB, svc, wsagent.WithRPCTimeout(3*time.Second))

	client := sdkws.NewClient(sdkws.Config{
		ServerURL:         srvA.URL,
		Token:             "pod-secret-token",
		NodeID:            "node-1",
		AppName:           "edge",
		Labels:            map[string]string{"zone": "ap", "tier": "edge"},
		HeartbeatInterval: 100 * time.Millisecond,
		LogFlushInterval:  20 * time.Millisecond,
		Logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	client.RegisterHandler("echo", func(_ context.Context, tc *sdkws.TaskContext) error {
		tc.Log("echo start: " + tc.Params)
		time.Sleep(25 * time.Millisecond)
		tc.Log("echo done")
		return nil
	})
	quickRelease := make(chan struct{})
	client.RegisterHandler("quick", func(ctx context.Context, tc *sdkws.TaskContext) error {
		tc.Log("quick started")
		select {
		case <-quickRelease:
		case <-ctx.Done():
			return ctx.Err()
		}
		tc.Log("quick completed cleanly")
		return nil
	})
	client.RegisterHandler("slow", func(ctx context.Context, tc *sdkws.TaskContext) error {
		tc.Log("slow started")
		<-ctx.Done()
		tc.Log("slow cancelled")
		return ctx.Err()
	})
	client.RegisterRPC("agent.echo", func(_ context.Context, payload json.RawMessage) (json.RawMessage, error) {
		return payload, nil
	})

	ctx, cancelClient := context.WithCancel(context.Background())
	clientDone := make(chan error, 1)
	go func() {
		clientDone <- client.Run(ctx)
	}()
	t.Cleanup(func() {
		cancelClient()
		<-clientDone
	})

	waitUntil(t, 3*time.Second, "node-1 visible on podB", func() bool {
		_, ok, _ := podB.GetNode(context.Background(), "node-1")
		return ok
	})

	// 1. Target resolution with label & handler affinity evaluated from podB.
	targets, err := podB.ResolveTargets(context.Background(), plugin.TargetRequest{
		AppName:         "edge",
		Job:             &plugin.JobSnapshot{ExecutorHandler: "echo"},
		EffectiveParams: `{"nodeLabels":{"zone":"ap"}}`,
	})
	if err != nil || len(targets) != 1 || targets[0].Address != "node-1" {
		t.Fatalf("expected [node-1] on matching labels, got %+v err=%v", targets, err)
	}
	miss, err := podB.ResolveTargets(context.Background(), plugin.TargetRequest{
		AppName:         "edge",
		Job:             &plugin.JobSnapshot{ExecutorHandler: "echo"},
		EffectiveParams: `{"nodeLabels":{"zone":"eu"}}`,
	})
	if err != nil || len(miss) != 0 {
		t.Fatalf("expected 0 targets on mismatched labels, got %+v err=%v", miss, err)
	}

	// 2. Cross-pod Beat & SendRPC routed from podB -> Redis Pub/Sub -> podA -> WS agent -> podB.
	if err := podB.Beat(context.Background(), "node-1"); err != nil {
		t.Fatalf("cross-pod Beat failed: %v", err)
	}
	rpcOut, err := podB.SendRPC(context.Background(), "node-1", "agent.echo", json.RawMessage(`{"ping":42}`))
	if err != nil || !strings.Contains(string(rpcOut), `"ping":42`) {
		t.Fatalf("cross-pod SendRPC mismatch: out=%s err=%v", rpcOut, err)
	}

	// 3. Cross-pod Dispatch + live SSE StreamLog + persisted FetchLog on podB.
	streamCtx, cancelStream := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancelStream()
	evCh, err := podB.StreamLog(streamCtx, plugin.LogRequest{LogID: 100, FromLineNum: 1})
	if err != nil {
		t.Fatalf("podB.StreamLog: %v", err)
	}
	svc.AddActive(100, 1, "edge", "node-1")
	dRes, err := podB.Dispatch(context.Background(), plugin.DispatchRequest{
		JobID: 1, LogID: 100, AppName: "edge", Target: "node-1", Handler: "echo", Params: `{"ok":true}`,
	})
	if err != nil || dRes.Code != 200 {
		t.Fatalf("cross-pod Dispatch failed: %+v err=%v", dRes, err)
	}

	var streamedLines []string
	var gotDone bool
	for ev := range evCh {
		streamedLines = append(streamedLines, ev.Lines...)
		if ev.Done {
			gotDone = true
			if ev.Status != "success" {
				t.Fatalf("expected terminal stream status success, got %+v", ev)
			}
		}
	}
	joined := strings.Join(streamedLines, "\n")
	if !gotDone || !strings.Contains(joined, "echo start:") || !strings.Contains(joined, "echo done") {
		t.Fatalf("stream output mismatch: done=%v lines=%q", gotDone, joined)
	}

	chunk, err := podB.FetchLog(context.Background(), plugin.LogRequest{LogID: 100, FromLineNum: 1})
	if err != nil || !chunk.IsEnd || !strings.Contains(chunk.LogContent, "echo start:") || !strings.Contains(chunk.LogContent, "echo done") {
		t.Fatalf("FetchLog mismatch: %+v err=%v", chunk, err)
	}
	chunkFrom2, err := podB.FetchLog(context.Background(), plugin.LogRequest{LogID: 100, FromLineNum: 2})
	if err != nil || strings.Contains(chunkFrom2.LogContent, "echo start:") || !strings.Contains(chunkFrom2.LogContent, "echo done") {
		t.Fatalf("FetchLog from line 2 mismatch: %+v err=%v", chunkFrom2, err)
	}

	// 4. Exact LogID Kill across replicas: kill 101 without affecting concurrent 102.
	svc.AddActive(101, 2, "edge", "node-1")
	svc.AddActive(102, 2, "edge", "node-1")
	if _, err := podB.Dispatch(context.Background(), plugin.DispatchRequest{
		JobID: 2, LogID: 101, AppName: "edge", Target: "node-1", Handler: "slow",
	}); err != nil {
		t.Fatalf("dispatch 101: %v", err)
	}
	if _, err := podB.Dispatch(context.Background(), plugin.DispatchRequest{
		JobID: 2, LogID: 102, AppName: "edge", Target: "node-1", Handler: "quick",
	}); err != nil {
		t.Fatalf("dispatch 102: %v", err)
	}
	time.Sleep(40 * time.Millisecond)

	kRes, err := podB.Kill(context.Background(), plugin.KillRequest{
		LogID: 101, JobID: 2, AppName: "edge", Target: "node-1",
	})
	if err != nil || kRes.Code != 200 {
		t.Fatalf("exact LogID kill failed: %+v err=%v", kRes, err)
	}
	close(quickRelease)

	waitUntil(t, 4*time.Second, "101 killed and 102 succeeded", func() bool {
		r1, ok1 := svc.Result(101)
		r2, ok2 := svc.Result(102)
		return ok1 && ok2 && r1.HandleCode == 500 && r2.HandleCode == 200
	})
}

func TestOrphanRunReapingAndConcurrencyRelease(t *testing.T) {
	mr := miniredis.RunT(t)
	rdbA := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	rdbB := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() {
		_ = rdbA.Close()
		_ = rdbB.Close()
	})

	svc := newMockCoreServices()
	podA, _, srvA := startTestPod(t, "pod-a", rdbA, svc,
		wsagent.WithHeartbeatTTL(250*time.Millisecond),
		wsagent.WithOrphanGrace(120*time.Millisecond),
		wsagent.WithReaperInterval(25*time.Millisecond),
	)
	podB, _, _ := startTestPod(t, "pod-b", rdbB, svc,
		wsagent.WithHeartbeatTTL(250*time.Millisecond),
		wsagent.WithOrphanGrace(120*time.Millisecond),
		wsagent.WithReaperInterval(25*time.Millisecond),
	)

	var finishMu sync.Mutex
	var finishEvents []wsagent.RunFinishedEvent
	collectFinish := func(ev wsagent.RunFinishedEvent) {
		finishMu.Lock()
		finishEvents = append(finishEvents, ev)
		finishMu.Unlock()
	}
	unsubA := podA.OnRunFinished(collectFinish)
	defer unsubA()
	unsubB := podB.OnRunFinished(collectFinish)
	defer unsubB()

	client := sdkws.NewClient(sdkws.Config{
		ServerURL:         srvA.URL,
		Token:             "pod-secret-token",
		NodeID:            "node-orphan",
		AppName:           "edge",
		HeartbeatInterval: 60 * time.Millisecond,
		LogFlushInterval:  15 * time.Millisecond,
		Logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	startedCh := make(chan struct{}, 1)
	client.RegisterHandler("hang", func(ctx context.Context, tc *sdkws.TaskContext) error {
		tc.Log("hang running")
		select {
		case startedCh <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return ctx.Err()
	})

	clientCtx, cancelClient := context.WithCancel(context.Background())
	go func() { _ = client.Run(clientCtx) }()

	waitUntil(t, 3*time.Second, "node-orphan online", func() bool {
		_, ok, _ := podB.GetNode(context.Background(), "node-orphan")
		return ok
	})

	streamCtx, cancelStream := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancelStream()
	evCh, err := podB.StreamLog(streamCtx, plugin.LogRequest{LogID: 201, FromLineNum: 1})
	if err != nil {
		t.Fatal(err)
	}
	svc.AddActive(201, 10, "edge", "node-orphan")
	if _, err := podB.Dispatch(context.Background(), plugin.DispatchRequest{
		JobID: 10, LogID: 201, AppName: "edge", Target: "node-orphan", Handler: "hang",
	}); err != nil {
		t.Fatal(err)
	}
	<-startedCh

	// Simulate abrupt client loss while task is still active.
	cancelClient()

	waitUntil(t, 4*time.Second, "orphan reaped and active concurrency slot released", func() bool {
		res, ok := svc.Result(201)
		finishMu.Lock()
		nFin := len(finishEvents)
		finishMu.Unlock()
		return ok && res.HandleCode == 500 && svc.ActiveCount() == 0 && nFin > 0
	})

	var sawOrphanDone bool
	for ev := range evCh {
		if ev.Done && ev.Status == "orphaned" {
			sawOrphanDone = true
		}
	}
	if !sawOrphanDone {
		t.Fatal("expected SSE stream to emit terminal orphaned done event")
	}

	finishMu.Lock()
	defer finishMu.Unlock()
	if len(finishEvents) == 0 || !finishEvents[0].Orphaned || finishEvents[0].LogID != 201 {
		t.Fatalf("expected OnRunFinished(Orphaned=true), got %+v", finishEvents)
	}
}

func TestLogTruncationAndBatching(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	svc := newMockCoreServices()
	plug, _, srv := startTestPod(t, "pod-cap", rdb, svc, wsagent.WithMaxLogBytes(80))

	client := sdkws.NewClient(sdkws.Config{
		ServerURL:         srv.URL,
		Token:             "pod-secret-token",
		NodeID:            "node-cap",
		AppName:           "edge",
		HeartbeatInterval: 100 * time.Millisecond,
		LogFlushInterval:  15 * time.Millisecond,
		LogMaxLines:       5,
		Logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	client.RegisterHandler("noisy", func(_ context.Context, tc *sdkws.TaskContext) error {
		for i := 0; i < 12; i++ {
			tc.Log(fmt.Sprintf("line-%02d-payload-exceeding-limit", i))
		}
		return nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = client.Run(ctx) }()

	waitUntil(t, 3*time.Second, "node-cap online", func() bool {
		_, ok, _ := plug.GetNode(context.Background(), "node-cap")
		return ok
	})

	svc.AddActive(301, 20, "edge", "node-cap")
	if _, err := plug.Dispatch(context.Background(), plugin.DispatchRequest{
		JobID: 20, LogID: 301, AppName: "edge", Target: "node-cap", Handler: "noisy",
	}); err != nil {
		t.Fatal(err)
	}

	waitUntil(t, 3*time.Second, "noisy run finished", func() bool {
		res, ok := svc.Result(301)
		return ok && res.HandleCode == 200
	})

	chunk, err := plug.FetchLog(context.Background(), plugin.LogRequest{LogID: 301, FromLineNum: 1})
	if err != nil {
		t.Fatal(err)
	}
	if count := strings.Count(chunk.LogContent, "log truncated"); count != 1 {
		t.Fatalf("expected exactly 1 truncation marker, got %d in:\n%s", count, chunk.LogContent)
	}
}

func TestSiblingPluginServiceHooksAndMigrations(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	svc := newMockCoreServices()
	plug, rt, srv := startTestPod(t, "pod-svc", rdb, svc)

	// 1. Sibling plugin lookup via ServiceKey returns wsagent.Service.
	found, ok := plugin.LookupService[wsagent.Service](rt, wsagent.ServiceKey)
	if !ok || found == nil {
		t.Fatal("expected sibling plugin lookup via wsagent.ServiceKey to succeed")
	}

	// 2. Migrations DDL uses p_wsagent_* prefix.
	migs := plug.Migrations()
	if len(migs) == 0 || !strings.Contains(migs[0].SQL, "p_wsagent_nodes") ||
		!strings.Contains(migs[0].SQL, "p_wsagent_log_chunks") ||
		!strings.Contains(migs[0].SQL, "p_wsagent_log_meta") {
		t.Fatalf("unexpected wsagent migrations: %+v", migs)
	}

	// 3. Unauthorized WebSocket upgrade rejected with 401.
	badReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/plugins/wsagent/public/connect", nil)
	badReq.Header.Set("Authorization", "Bearer wrong-token")
	resp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong token, got %d", resp.StatusCode)
	}

	// 4. OnHeartbeat fires when client connects and beats.
	var hbMu sync.Mutex
	var hbCount int
	unsub := found.OnHeartbeat(func(ev wsagent.HeartbeatEvent) {
		hbMu.Lock()
		if ev.Node.NodeID == "node-hb" {
			hbCount++
		}
		hbMu.Unlock()
	})
	defer unsub()

	client := sdkws.NewClient(sdkws.Config{
		ServerURL:         srv.URL,
		Token:             "pod-secret-token",
		NodeID:            "node-hb",
		AppName:           "edge",
		HeartbeatInterval: 40 * time.Millisecond,
		Logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = client.Run(ctx) }()

	waitUntil(t, 3*time.Second, "OnHeartbeat callback", func() bool {
		hbMu.Lock()
		defer hbMu.Unlock()
		return hbCount > 0
	})
}

func TestCrossPodReconnectEvictionAndHalfOpenTimeout(t *testing.T) {
	mr := miniredis.RunT(t)
	rdbA := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	rdbB := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() {
		_ = rdbA.Close()
		_ = rdbB.Close()
	})

	svc := newMockCoreServices()
	_, _, srvA := startTestPod(t, "pod-a", rdbA, svc, wsagent.WithRPCTimeout(2*time.Second))
	podB, _, srvB := startTestPod(t, "pod-b", rdbB, svc, wsagent.WithRPCTimeout(2*time.Second))

	// Connect raw WS client (node-move) to podA first so it stays open only until evicted.
	wsURLA := "ws" + strings.TrimPrefix(srvA.URL, "http") + "/api/plugins/wsagent/public/connect"
	hdr := http.Header{"Authorization": []string{"Bearer pod-secret-token"}}
	rawConnA, _, err := websocket.DefaultDialer.Dial(wsURLA, hdr)
	if err != nil {
		t.Fatalf("dial podA: %v", err)
	}
	defer rawConnA.Close()
	regRaw, _ := sdkws.EncodeEnvelope(sdkws.FrameRegister, "r1", sdkws.RegisterPayload{
		NodeID: "node-move", AppName: "edge",
	})
	if err := rawConnA.WriteMessage(websocket.TextMessage, regRaw); err != nil {
		t.Fatal(err)
	}
	if _, _, err := rawConnA.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	evictedCh := make(chan error, 1)
	go func() {
		_, _, rErr := rawConnA.ReadMessage()
		evictedCh <- rErr
	}()

	// Reconnect same nodeID ("node-move") via real client onto podB.
	clientB := sdkws.NewClient(sdkws.Config{
		ServerURL:         srvB.URL,
		Token:             "pod-secret-token",
		NodeID:            "node-move",
		AppName:           "edge",
		HeartbeatInterval: 100 * time.Millisecond,
		Logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ctxB, cancelB := context.WithCancel(context.Background())
	go func() { _ = clientB.Run(ctxB) }()
	defer cancelB()

	// podA must receive cross-pod evict command and close old WS promptly.
	select {
	case err := <-evictedCh:
		if err == nil {
			t.Fatal("expected evicted podA WS read error")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for podA old WS eviction on podB reconnect")
	}

	// Ensure podA disconnect cleanup did NOT remove podB's live node registration.
	time.Sleep(50 * time.Millisecond)
	node, alive, err := podB.GetNode(context.Background(), "node-move")
	if err != nil || !alive || node.PodID != "pod-b" {
		t.Fatalf("expected node-move owned by pod-b after eviction, got node=%+v alive=%v err=%v", node, alive, err)
	}
	if err := podB.Beat(context.Background(), "node-move"); err != nil {
		t.Fatalf("podB Beat after cross-pod reconnect failed: %v", err)
	}

	// Part B: half-open silent connection exceeds heartbeatTTL and is closed by server.
	rdbHalf := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdbHalf.Close() })
	_, _, srvHalf := startTestPod(t, "pod-half", rdbHalf, svc, wsagent.WithHeartbeatTTL(150*time.Millisecond))
	wsURLHalf := "ws" + strings.TrimPrefix(srvHalf.URL, "http") + "/api/plugins/wsagent/public/connect"
	silentConn, _, err := websocket.DefaultDialer.Dial(wsURLHalf, hdr)
	if err != nil {
		t.Fatalf("dial pod-half: %v", err)
	}
	defer silentConn.Close()
	regSilent, _ := sdkws.EncodeEnvelope(sdkws.FrameRegister, "r-silent", sdkws.RegisterPayload{
		NodeID: "node-silent", AppName: "edge",
	})
	_ = silentConn.WriteMessage(websocket.TextMessage, regSilent)
	_, _, _ = silentConn.ReadMessage() // register_ack

	closedHalf := make(chan error, 1)
	go func() {
		_, _, rErr := silentConn.ReadMessage()
		closedHalf <- rErr
	}()
	select {
	case err := <-closedHalf:
		if err == nil {
			t.Fatal("expected silent half-open connection to be closed")
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("timed out waiting for server to close silent half-open connection")
	}
}

func TestStreamLogTerminalWithoutChunks(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	svc := newMockCoreServices()
	plug, _, _ := startTestPod(t, "pod-term", rdb, svc)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	evCh, err := plug.StreamLog(ctx, plugin.LogRequest{
		LogID:       9991,
		Terminal:    true,
		HandleCode:  502,
		HandleMsg:   "execution timeout",
		FromLineNum: 1,
	})
	if err != nil {
		t.Fatalf("StreamLog terminal without chunks: %v", err)
	}
	var events []plugin.LogEvent
	for ev := range evCh {
		events = append(events, ev)
	}
	if len(events) != 1 || !events[0].Done || events[0].Status != "failed" || events[0].Error != "execution timeout" {
		t.Fatalf("expected immediate terminal done event, got %+v", events)
	}
}
