package wsagent_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/roundjob/roundjob/pkg/wsagent"
)

func TestClientBackoffResetAndReadTimeout(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	var attempt atomic.Int32
	var mu sync.Mutex
	var dialTimes []time.Time
	resetSignal := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		dialTimes = append(dialTimes, time.Now())
		mu.Unlock()
		n := attempt.Add(1)
		switch n {
		case 1, 2:
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		case 3:
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var env wsagent.Envelope
			_ = json.Unmarshal(raw, &env)
			ack, _ := wsagent.EncodeEnvelope(wsagent.FrameRegisterAck, env.ReqID, wsagent.RegisterAckPayload{
				Accepted:            true,
				HeartbeatIntervalMs: 40, // readTimeout = 120ms; do NOT ack heartbeats -> test silent timeout
			})
			_ = conn.WriteMessage(websocket.TextMessage, ack)
			// Keep socket open and silent until client hits read deadline timeout and closes.
			for {
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
			}
		case 4:
			http.Error(w, "unavailable again", http.StatusServiceUnavailable)
		default:
			http.Error(w, "stopping", http.StatusServiceUnavailable)
			select {
			case <-resetSignal:
			default:
				close(resetSignal)
			}
		}
	}))
	defer srv.Close()

	client := wsagent.NewClient(wsagent.Config{
		ServerURL:           srv.URL,
		Token:               "tok",
		NodeID:              "client-backoff-node",
		AppName:             "edge",
		HeartbeatInterval:   40 * time.Millisecond,
		ReconnectMinBackoff: 20 * time.Millisecond,
		ReconnectMaxBackoff: 300 * time.Millisecond,
		Logger:              slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- client.Run(ctx) }()

	select {
	case <-resetSignal:
		cancel()
	case <-ctx.Done():
		t.Fatalf("timed out waiting for backoff cycle; attempts=%d", attempt.Load())
	}
	<-done

	mu.Lock()
	times := append([]time.Time(nil), dialTimes...)
	mu.Unlock()
	if len(times) < 5 {
		t.Fatalf("expected >= 5 dial attempts, got %d", len(times))
	}
	// Between attempt 4 (first fail after registered session 3 timed out) and attempt 5:
	// because session 3 reset backoff to ReconnectMinBackoff (20ms), the wait should be ~20ms (far < 80ms = grown backoff 20->40->80).
	gapAfterReset := times[4].Sub(times[3])
	if gapAfterReset > 75*time.Millisecond {
		t.Fatalf("expected backoff reset to ~20ms after registered session, got gap %v", gapAfterReset)
	}
}

func TestClientHeartbeatMetrics(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	hbCh := make(chan wsagent.HeartbeatPayload, 4)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var env wsagent.Envelope
		_ = json.Unmarshal(raw, &env)
		ack, _ := wsagent.EncodeEnvelope(wsagent.FrameRegisterAck, env.ReqID, wsagent.RegisterAckPayload{
			Accepted:            true,
			HeartbeatIntervalMs: 30,
		})
		_ = conn.WriteMessage(websocket.TextMessage, ack)

		for {
			_, frameRaw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var inEnv wsagent.Envelope
			if err := json.Unmarshal(frameRaw, &inEnv); err != nil {
				continue
			}
			if inEnv.Type == wsagent.FrameHeartbeat {
				hb, err := wsagent.DecodePayload[wsagent.HeartbeatPayload](inEnv.Payload)
				if err == nil {
					select {
					case hbCh <- hb:
					default:
					}
				}
				ackHB, _ := wsagent.EncodeEnvelope(wsagent.FrameHeartbeatAck, inEnv.ReqID, wsagent.HeartbeatAckPayload{
					ServerTime: time.Now().UTC(),
				})
				_ = conn.WriteMessage(websocket.TextMessage, ackHB)
			}
		}
	}))
	defer srv.Close()

	client := wsagent.NewClient(wsagent.Config{
		ServerURL:         srv.URL,
		Token:             "tok",
		NodeID:            "metrics-node",
		AppName:           "edge",
		HeartbeatInterval: 30 * time.Millisecond,
		HeartbeatMetrics: func() map[string]any {
			return map[string]any{"cpuLoad": 0.42, "queueDepth": 3}
		},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- client.Run(ctx) }()

	select {
	case hb := <-hbCh:
		cancel()
		if hb.NodeID != "metrics-node" {
			t.Fatalf("unexpected nodeId: %q", hb.NodeID)
		}
		if hb.Metrics["cpuLoad"] != 0.42 || hb.Metrics["queueDepth"] != float64(3) {
			t.Fatalf("unexpected heartbeat metrics: %+v", hb.Metrics)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for heartbeat frame with metrics")
	}
	<-done
}

func TestClientReconnectPreservesInFlightRunAndDeliversResult(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	var connCount atomic.Int32
	var handlerCtxCancelled atomic.Bool
	logCh := make(chan wsagent.LogBatchPayload, 8)
	resCh := make(chan wsagent.RunResultPayload, 2)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		n := connCount.Add(1)

		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var env wsagent.Envelope
		_ = json.Unmarshal(raw, &env)
		ack, _ := wsagent.EncodeEnvelope(wsagent.FrameRegisterAck, env.ReqID, wsagent.RegisterAckPayload{
			Accepted:            true,
			HeartbeatIntervalMs: 1000,
		})
		if err := conn.WriteMessage(websocket.TextMessage, ack); err != nil {
			return
		}

		if n == 1 {
			disp, _ := wsagent.EncodeEnvelope(wsagent.FrameDispatch, "d-1", wsagent.DispatchPayload{
				JobID:          99,
				LogID:          9901,
				AppName:        "cs_crawler",
				Handler:        "long.job",
				Params:         `{}`,
				TimeoutSeconds: 10,
			})
			if err := conn.WriteMessage(websocket.TextMessage, disp); err != nil {
				return
			}
			// Wait for dispatch_ack (tolerating any immediate FrameHeartbeat), collect any log batch sent before disconnect, then close conn #1 abruptly.
			_ = conn.SetReadDeadline(time.Now().Add(time.Second))
			for {
				_, frameRaw, rErr := conn.ReadMessage()
				if rErr != nil {
					break
				}
				var inEnv wsagent.Envelope
				if json.Unmarshal(frameRaw, &inEnv) != nil {
					continue
				}
				if inEnv.Type == wsagent.FrameLogBatch {
					if lb, dErr := wsagent.DecodePayload[wsagent.LogBatchPayload](inEnv.Payload); dErr == nil {
						logCh <- lb
					}
				}
				if inEnv.Type == wsagent.FrameDispatchAck {
					_ = conn.SetReadDeadline(time.Now().Add(25 * time.Millisecond))
				}
			}
			_ = conn.Close()
			return
		}

		// Connection #2: collect buffered log batches and run result.
		for {
			_, frameRaw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var inEnv wsagent.Envelope
			if err := json.Unmarshal(frameRaw, &inEnv); err != nil {
				continue
			}
			switch inEnv.Type {
			case wsagent.FrameHeartbeat:
				ackHB, _ := wsagent.EncodeEnvelope(wsagent.FrameHeartbeatAck, inEnv.ReqID, wsagent.HeartbeatAckPayload{
					ServerTime: time.Now().UTC(),
				})
				_ = conn.WriteMessage(websocket.TextMessage, ackHB)
			case wsagent.FrameLogBatch:
				if lb, err := wsagent.DecodePayload[wsagent.LogBatchPayload](inEnv.Payload); err == nil {
					logCh <- lb
				}
			case wsagent.FrameRunResult:
				if rr, err := wsagent.DecodePayload[wsagent.RunResultPayload](inEnv.Payload); err == nil {
					resCh <- rr
					return
				}
			}
		}
	}))
	defer srv.Close()

	client := wsagent.NewClient(wsagent.Config{
		ServerURL:           srv.URL,
		Token:               "tok",
		NodeID:              "reconnect-run-node",
		AppName:             "cs_crawler",
		HeartbeatInterval:   time.Second,
		ReconnectMinBackoff: 20 * time.Millisecond,
		ReconnectMaxBackoff: 60 * time.Millisecond,
		LogFlushInterval:    15 * time.Millisecond,
		Logger:              slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	client.RegisterHandler("long.job", func(ctx context.Context, tc *wsagent.TaskContext) error {
		tc.Log("started-before-disconnect")
		select {
		case <-time.After(150 * time.Millisecond):
		case <-ctx.Done():
			handlerCtxCancelled.Store(true)
			return ctx.Err()
		}
		tc.Log("finished-after-reconnect")
		return nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- client.Run(ctx) }()

	select {
	case rr := <-resCh:
		cancel()
		if handlerCtxCancelled.Load() {
			t.Fatal("handler context was cancelled on WebSocket disconnect")
		}
		if rr.LogID != 9901 || rr.HandleCode != 200 {
			t.Fatalf("unexpected run result after reconnect: %+v", rr)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for FrameRunResult after reconnect")
	}
	<-done

	var lines []string
	for len(logCh) > 0 {
		lb := <-logCh
		lines = append(lines, lb.Lines...)
	}
	joined := ""
	for _, l := range lines {
		joined += l + "\n"
	}
	if !strings.Contains(joined, "started-before-disconnect") || !strings.Contains(joined, "finished-after-reconnect") {
		t.Fatalf("expected both log lines delivered across reconnect, got: %q", joined)
	}
}

func TestClientReconnectSendsImmediateHeartbeatWithActiveLogIDs(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	var connCount atomic.Int32
	conn2ImmediateHB := make(chan wsagent.HeartbeatPayload, 4)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		n := connCount.Add(1)

		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var env wsagent.Envelope
		_ = json.Unmarshal(raw, &env)
		ack, _ := wsagent.EncodeEnvelope(wsagent.FrameRegisterAck, env.ReqID, wsagent.RegisterAckPayload{
			Accepted:            true,
			HeartbeatIntervalMs: 10000, // 10s periodic interval — immediate HB must arrive long before this
		})
		if err := conn.WriteMessage(websocket.TextMessage, ack); err != nil {
			return
		}

		if n == 1 {
			disp, _ := wsagent.EncodeEnvelope(wsagent.FrameDispatch, "d-hb", wsagent.DispatchPayload{
				JobID:          77,
				LogID:          7701,
				AppName:        "cs_crawler",
				Handler:        "hold.job",
				Params:         `{}`,
				TimeoutSeconds: 10,
			})
			_ = conn.WriteMessage(websocket.TextMessage, disp)
			_ = conn.SetReadDeadline(time.Now().Add(time.Second))
			for {
				_, frameRaw, rErr := conn.ReadMessage()
				if rErr != nil {
					break
				}
				var inEnv wsagent.Envelope
				if json.Unmarshal(frameRaw, &inEnv) == nil && inEnv.Type == wsagent.FrameDispatchAck {
					break
				}
			}
			_ = conn.Close()
			return
		}

		for {
			_, frameRaw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var inEnv wsagent.Envelope
			if json.Unmarshal(frameRaw, &inEnv) == nil && inEnv.Type == wsagent.FrameHeartbeat {
				if hb, err := wsagent.DecodePayload[wsagent.HeartbeatPayload](inEnv.Payload); err == nil {
					select {
					case conn2ImmediateHB <- hb:
					default:
					}
					return
				}
			}
		}
	}))
	defer srv.Close()

	jobStarted := make(chan struct{})
	releaseJob := make(chan struct{})
	client := wsagent.NewClient(wsagent.Config{
		ServerURL:           srv.URL,
		Token:               "tok",
		NodeID:              "reconnect-hb-node",
		AppName:             "cs_crawler",
		HeartbeatInterval:   10 * time.Second,
		ReconnectMinBackoff: 20 * time.Millisecond,
		ReconnectMaxBackoff: 50 * time.Millisecond,
		Logger:              slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	client.RegisterHandler("hold.job", func(ctx context.Context, _ *wsagent.TaskContext) error {
		close(jobStarted)
		select {
		case <-releaseJob:
		case <-ctx.Done():
		}
		return nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- client.Run(ctx) }()

	<-jobStarted
	select {
	case hb := <-conn2ImmediateHB:
		close(releaseJob)
		cancel()
		found := false
		for _, id := range hb.ActiveLogIDs {
			if id == 7701 {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected immediate reconnect heartbeat to contain ActiveLogID 7701, got %v", hb.ActiveLogIDs)
		}
	case <-time.After(900 * time.Millisecond):
		close(releaseJob)
		cancel()
		t.Fatal("timed out waiting for immediate heartbeat with ActiveLogIDs after reconnect")
	}
	<-done
}

func TestClientPendingFlushFailureReconnectsAndDeliversResult(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	var connCount atomic.Int32
	jobDone := make(chan struct{})
	resCh := make(chan wsagent.RunResultPayload, 2)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		n := connCount.Add(1)

		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var env wsagent.Envelope
		_ = json.Unmarshal(raw, &env)
		ack, _ := wsagent.EncodeEnvelope(wsagent.FrameRegisterAck, env.ReqID, wsagent.RegisterAckPayload{
			Accepted:            true,
			HeartbeatIntervalMs: 10000,
		})
		if err := conn.WriteMessage(websocket.TextMessage, ack); err != nil {
			return
		}

		if n == 1 {
			disp, _ := wsagent.EncodeEnvelope(wsagent.FrameDispatch, "d-flush", wsagent.DispatchPayload{
				JobID:          88,
				LogID:          8801,
				AppName:        "cs_crawler",
				Handler:        "finish.job",
				Params:         `{}`,
				TimeoutSeconds: 10,
			})
			_ = conn.WriteMessage(websocket.TextMessage, disp)
			_ = conn.SetReadDeadline(time.Now().Add(time.Second))
			for {
				_, frameRaw, rErr := conn.ReadMessage()
				if rErr != nil {
					break
				}
				var inEnv wsagent.Envelope
				if json.Unmarshal(frameRaw, &inEnv) == nil && inEnv.Type == wsagent.FrameDispatchAck {
					break
				}
			}
			_ = conn.Close()
			return
		}

		if n == 2 {
			// Immediately drop conn #2 as soon as register_ack is sent so pending flush fails or disconnects promptly.
			_ = conn.Close()
			return
		}

		for {
			_, frameRaw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var inEnv wsagent.Envelope
			if json.Unmarshal(frameRaw, &inEnv) == nil && inEnv.Type == wsagent.FrameRunResult {
				if rr, err := wsagent.DecodePayload[wsagent.RunResultPayload](inEnv.Payload); err == nil {
					resCh <- rr
					return
				}
			}
		}
	}))
	defer srv.Close()

	client := wsagent.NewClient(wsagent.Config{
		ServerURL:           srv.URL,
		Token:               "tok",
		NodeID:              "pending-flush-fail-node",
		AppName:             "cs_crawler",
		HeartbeatInterval:   10 * time.Second,
		ReconnectMinBackoff: 20 * time.Millisecond,
		ReconnectMaxBackoff: 50 * time.Millisecond,
		Logger:              slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	client.RegisterHandler("finish.job", func(_ context.Context, _ *wsagent.TaskContext) error {
		time.Sleep(150 * time.Millisecond)
		close(jobDone)
		return nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- client.Run(ctx) }()

	<-jobDone
	select {
	case rr := <-resCh:
		cancel()
		if rr.LogID != 8801 || rr.HandleCode != 200 {
			t.Fatalf("unexpected run result after reconnect: %+v", rr)
		}
	case <-time.After(1500 * time.Millisecond):
		cancel()
		t.Fatal("timed out waiting for FrameRunResult delivery after conn #2 drop")
	}
	<-done
}
