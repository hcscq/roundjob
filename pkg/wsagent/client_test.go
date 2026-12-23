package wsagent_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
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
