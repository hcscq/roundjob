package wsagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Config configures a RoundJob outbound WebSocket agent Client.
type Config struct {
	ServerURL           string
	Token               string
	NodeID              string
	AppName             string
	Labels              map[string]string
	Capabilities        map[string]any
	HeartbeatMetrics    func() map[string]any
	Version             string
	HeartbeatInterval   time.Duration
	ReconnectMinBackoff time.Duration
	ReconnectMaxBackoff time.Duration
	LogFlushInterval    time.Duration
	LogMaxLines         int
	LogMaxBytes         int
	Logger              *slog.Logger
}

func (c Config) withDefaults() Config {
	if strings.TrimSpace(c.NodeID) == "" {
		host, _ := os.Hostname()
		if host == "" {
			host = "ws-agent"
		}
		c.NodeID = host
	}
	if strings.TrimSpace(c.AppName) == "" {
		c.AppName = "default"
	}
	if c.HeartbeatInterval <= 0 {
		c.HeartbeatInterval = 15 * time.Second
	}
	if c.ReconnectMinBackoff <= 0 {
		c.ReconnectMinBackoff = 500 * time.Millisecond
	}
	if c.ReconnectMaxBackoff <= 0 {
		c.ReconnectMaxBackoff = 30 * time.Second
	}
	if c.LogFlushInterval <= 0 {
		c.LogFlushInterval = 200 * time.Millisecond
	}
	if c.LogMaxLines <= 0 {
		c.LogMaxLines = 50
	}
	if c.LogMaxBytes <= 0 {
		c.LogMaxBytes = 32 * 1024
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	return c
}

// Client maintains an outbound WebSocket session with RoundJob and runs registered handlers.
type Client struct {
	cfg Config

	mu          sync.RWMutex
	handlers    map[string]HandlerFunc
	rpcHandlers map[string]RPCHandlerFunc
	activeRuns  map[int64]context.CancelFunc

	runsWG sync.WaitGroup

	sendMu         sync.Mutex
	activeSender   *sessionSender
	pendingLogs    []LogBatchPayload
	pendingResults []RunResultPayload
}

type sessionSender struct {
	send   func(FrameType, string, any) error
	cancel context.CancelFunc
}

// NewClient constructs a reconnect-capable WebSocket agent Client.
func NewClient(cfg Config) *Client {
	return &Client{
		cfg:         cfg.withDefaults(),
		handlers:    map[string]HandlerFunc{},
		rpcHandlers: map[string]RPCHandlerFunc{},
		activeRuns:  map[int64]context.CancelFunc{},
	}
}

// RegisterHandler registers a task handler under the given executorHandler name.
func (c *Client) RegisterHandler(name string, fn HandlerFunc) {
	n := strings.TrimSpace(name)
	if n == "" || fn == nil {
		return
	}
	c.mu.Lock()
	c.handlers[n] = fn
	c.mu.Unlock()
}

// RegisterRPC registers a control-plane RPC method handler for SendRPC calls.
func (c *Client) RegisterRPC(method string, fn RPCHandlerFunc) {
	m := strings.TrimSpace(method)
	if m == "" || fn == nil {
		return
	}
	c.mu.Lock()
	c.rpcHandlers[m] = fn
	c.mu.Unlock()
}

// Run maintains the WebSocket connection with exponential backoff until ctx is cancelled.
func (c *Client) Run(ctx context.Context) error {
	defer c.runsWG.Wait()
	wsURL, err := resolveWebSocketURL(c.cfg.ServerURL)
	if err != nil {
		return err
	}
	backoff := c.cfg.ReconnectMinBackoff
	for {
		if ctx.Err() != nil {
			return nil
		}
		err := c.connectAndServe(ctx, wsURL, func() {
			backoff = c.cfg.ReconnectMinBackoff
		})
		if ctx.Err() != nil {
			return nil
		}
		c.cfg.Logger.Warn("wsagent disconnected, scheduling reconnect", "nodeId", c.cfg.NodeID, "err", err, "backoff", backoff)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		backoff *= 2
		if backoff > c.cfg.ReconnectMaxBackoff {
			backoff = c.cfg.ReconnectMaxBackoff
		}
	}
}

func (c *Client) setSessionSender(ss *sessionSender) error {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	c.activeSender = ss
	for len(c.pendingLogs) > 0 {
		item := c.pendingLogs[0]
		if err := ss.send(FrameLogBatch, "", item); err != nil {
			c.activeSender = nil
			if ss.cancel != nil {
				ss.cancel()
			}
			return err
		}
		c.pendingLogs = c.pendingLogs[1:]
	}
	c.pendingLogs = nil
	for len(c.pendingResults) > 0 {
		item := c.pendingResults[0]
		if err := ss.send(FrameRunResult, "", item); err != nil {
			c.activeSender = nil
			if ss.cancel != nil {
				ss.cancel()
			}
			return err
		}
		c.pendingResults = c.pendingResults[1:]
	}
	c.pendingResults = nil
	return nil
}

func (c *Client) clearSessionSender(ss *sessionSender) {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if c.activeSender == ss {
		c.activeSender = nil
	}
}

func (c *Client) sendRunFrame(frameType FrameType, _ string, payload any) error {
	c.sendMu.Lock()
	var cancel context.CancelFunc
	if c.activeSender != nil {
		ss := c.activeSender
		if err := ss.send(frameType, "", payload); err == nil {
			c.sendMu.Unlock()
			return nil
		}
		c.activeSender = nil
		cancel = ss.cancel
	}
	switch p := payload.(type) {
	case LogBatchPayload:
		if len(c.pendingLogs) >= 256 {
			copy(c.pendingLogs, c.pendingLogs[1:])
			c.pendingLogs[len(c.pendingLogs)-1] = p
		} else {
			c.pendingLogs = append(c.pendingLogs, p)
		}
	case RunResultPayload:
		if len(c.pendingResults) >= 1024 {
			copy(c.pendingResults, c.pendingResults[1:])
			c.pendingResults[len(c.pendingResults)-1] = p
		} else {
			c.pendingResults = append(c.pendingResults, p)
		}
	}
	c.sendMu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

func (c *Client) connectAndServe(ctx context.Context, wsURL string, onRegistered func()) error {
	hdr := http.Header{}
	if tok := strings.TrimSpace(c.cfg.Token); tok != "" {
		hdr.Set("Authorization", "Bearer "+tok)
	}
	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
		Proxy:            http.ProxyFromEnvironment,
	}
	conn, _, err := dialer.DialContext(ctx, wsURL, hdr)
	if err != nil {
		return err
	}

	sessionCtx, cancelSession := context.WithCancel(ctx)
	defer cancelSession()

	var writeMu sync.Mutex
	sendEnvelope := func(frameType FrameType, reqID string, payload any) error {
		raw, err := EncodeEnvelope(frameType, reqID, payload)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteMessage(websocket.TextMessage, raw)
	}

	// Ensure connection closes when sessionCtx cancels so blocking ReadMessage wakes up.
	closedByCancel := make(chan struct{})
	go func() {
		defer close(closedByCancel)
		<-sessionCtx.Done()
		writeMu.Lock()
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
		writeMu.Unlock()
		_ = conn.Close()
	}()

	host, _ := os.Hostname()
	regPayload := RegisterPayload{
		NodeID:       c.cfg.NodeID,
		AppName:      c.cfg.AppName,
		Hostname:     host,
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		Version:      c.cfg.Version,
		Labels:       cloneLabels(c.cfg.Labels),
		Handlers:     c.handlerNames(),
		Capabilities: c.cfg.Capabilities,
	}
	if err := sendEnvelope(FrameRegister, "reg-1", regPayload); err != nil {
		cancelSession()
		<-closedByCancel
		return fmt.Errorf("send register: %w", err)
	}

	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	_, ackRaw, err := conn.ReadMessage()
	if err != nil {
		cancelSession()
		<-closedByCancel
		return fmt.Errorf("read register_ack: %w", err)
	}
	var ackEnv Envelope
	if err := json.Unmarshal(ackRaw, &ackEnv); err != nil || ackEnv.Type != FrameRegisterAck {
		cancelSession()
		<-closedByCancel
		return fmt.Errorf("expected register_ack frame")
	}
	ack, err := DecodePayload[RegisterAckPayload](ackEnv.Payload)
	if err != nil || !ack.Accepted {
		cancelSession()
		<-closedByCancel
		msg := ack.Message
		if err != nil {
			msg = err.Error()
		}
		return fmt.Errorf("register rejected: %s", msg)
	}
	if onRegistered != nil {
		onRegistered()
	}

	ss := &sessionSender{send: sendEnvelope, cancel: cancelSession}
	if err := c.setSessionSender(ss); err != nil {
		cancelSession()
		<-closedByCancel
		return fmt.Errorf("flush pending frames: %w", err)
	}
	defer c.clearSessionSender(ss)

	var initHBMetrics map[string]any
	if c.cfg.HeartbeatMetrics != nil {
		initHBMetrics = c.cfg.HeartbeatMetrics()
	}
	if err := sendEnvelope(FrameHeartbeat, "", HeartbeatPayload{
		NodeID:       c.cfg.NodeID,
		Metrics:      initHBMetrics,
		ActiveLogIDs: c.activeLogIDs(),
	}); err != nil {
		c.clearSessionSender(ss)
		cancelSession()
		<-closedByCancel
		return fmt.Errorf("send initial heartbeat: %w", err)
	}

	hbInterval := c.cfg.HeartbeatInterval
	if ack.HeartbeatIntervalMs > 0 {
		hint := time.Duration(ack.HeartbeatIntervalMs) * time.Millisecond
		if hint < hbInterval {
			hbInterval = hint
		}
	}
	readTimeout := 3 * hbInterval
	if readTimeout <= 0 {
		readTimeout = 45 * time.Second
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		t := time.NewTicker(hbInterval)
		defer t.Stop()
		for {
			select {
			case <-sessionCtx.Done():
				return
			case <-t.C:
				var hbMetrics map[string]any
				if c.cfg.HeartbeatMetrics != nil {
					hbMetrics = c.cfg.HeartbeatMetrics()
				}
				if err := sendEnvelope(FrameHeartbeat, "", HeartbeatPayload{
					NodeID:       c.cfg.NodeID,
					Metrics:      hbMetrics,
					ActiveLogIDs: c.activeLogIDs(),
				}); err != nil {
					cancelSession()
					return
				}
			}
		}
	}()

	var readErr error
	for {
		_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
		_, data, err := conn.ReadMessage()
		if err != nil {
			readErr = err
			break
		}
		var env Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		switch env.Type {
		case FrameHeartbeatAck:
			// alive
		case FrameBeat:
			_ = sendEnvelope(FrameBeatAck, env.ReqID, BeatAckPayload{OK: true, Message: "alive"})
		case FrameDispatch:
			req, err := DecodePayload[DispatchPayload](env.Payload)
			if err != nil {
				_ = sendEnvelope(FrameDispatchAck, env.ReqID, DispatchAckPayload{Code: 500, Message: "invalid dispatch payload"})
				continue
			}
			handler := c.getHandler(req.Handler)
			if handler == nil {
				_ = sendEnvelope(FrameDispatchAck, env.ReqID, DispatchAckPayload{Code: 500, Message: fmt.Sprintf("handler %q not registered", req.Handler)})
				continue
			}
			runCtx, runCancel := c.registerRun(ctx, req.LogID, req.TimeoutSeconds)
			if runCancel == nil {
				_ = sendEnvelope(FrameDispatchAck, env.ReqID, DispatchAckPayload{Code: 500, Message: fmt.Sprintf("logId %d already active", req.LogID)})
				continue
			}
			if err := sendEnvelope(FrameDispatchAck, env.ReqID, DispatchAckPayload{Code: 200, Message: "accepted"}); err != nil {
				runCancel()
				c.unregisterRun(req.LogID)
				continue
			}
			c.runsWG.Add(1)
			go func(p DispatchPayload, fn HandlerFunc, rCtx context.Context, rCancel context.CancelFunc) {
				defer c.runsWG.Done()
				defer rCancel()
				defer c.unregisterRun(p.LogID)
				c.executeRun(rCtx, p, fn, c.sendRunFrame)
			}(req, handler, runCtx, runCancel)

		case FrameKill:
			req, err := DecodePayload[KillPayload](env.Payload)
			if err != nil {
				_ = sendEnvelope(FrameKillAck, env.ReqID, KillAckPayload{Code: 500, Message: "invalid kill payload"})
				continue
			}
			if c.cancelRun(req.LogID) {
				_ = sendEnvelope(FrameKillAck, env.ReqID, KillAckPayload{Code: 200, Message: "kill signal delivered"})
			} else {
				_ = sendEnvelope(FrameKillAck, env.ReqID, KillAckPayload{Code: 500, Message: fmt.Sprintf("execution logId=%d not active", req.LogID)})
			}

		case FrameRPCRequest:
			req, err := DecodePayload[RPCRequestPayload](env.Payload)
			if err != nil {
				_ = sendEnvelope(FrameRPCResponse, env.ReqID, RPCResponsePayload{Error: "invalid rpc payload"})
				continue
			}
			fn := c.getRPCHandler(req.Method)
			if fn == nil {
				_ = sendEnvelope(FrameRPCResponse, env.ReqID, RPCResponsePayload{Error: fmt.Sprintf("rpc method %q not registered", req.Method)})
				continue
			}
			wg.Add(1)
			go func(reqID string, p RPCRequestPayload, h RPCHandlerFunc) {
				defer wg.Done()
				respPayload, callErr := h(sessionCtx, p.Payload)
				out := RPCResponsePayload{Payload: respPayload}
				if callErr != nil {
					out.Error = callErr.Error()
				}
				_ = sendEnvelope(FrameRPCResponse, reqID, out)
			}(env.ReqID, req, fn)
		}
	}

	c.clearSessionSender(ss)
	cancelSession()
	<-closedByCancel
	wg.Wait()
	return readErr
}

func (c *Client) executeRun(
	ctx context.Context,
	req DispatchPayload,
	fn HandlerFunc,
	sendEnvelope func(FrameType, string, any) error,
) {
	batcher := newLogBatcher(req.LogID, c.cfg.LogFlushInterval, c.cfg.LogMaxLines, c.cfg.LogMaxBytes, func(batch LogBatchPayload) error {
		return sendEnvelope(FrameLogBatch, "", batch)
	})
	tc := &TaskContext{
		JobID:   req.JobID,
		LogID:   req.LogID,
		AppName: req.AppName,
		Handler: req.Handler,
		Params:  req.Params,
		Timeout: time.Duration(req.TimeoutSeconds) * time.Second,
		logFn:   batcher.Append,
	}

	runErr := fn(ctx, tc)
	batcher.FlushAndClose()

	code := 200
	msg := "ok"
	if runErr != nil {
		code = 500
		msg = runErr.Error()
	} else if err := ctx.Err(); err != nil {
		code = 500
		msg = err.Error()
	}

	_ = sendEnvelope(FrameRunResult, "", RunResultPayload{
		LogID:      req.LogID,
		JobID:      req.JobID,
		HandleCode: code,
		HandleMsg:  msg,
		FinishedAt: time.Now().UTC(),
	})
}

func (c *Client) handlerNames() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	names := make([]string, 0, len(c.handlers))
	for k := range c.handlers {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

func (c *Client) getHandler(name string) HandlerFunc {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.handlers[name]
}

func (c *Client) getRPCHandler(method string) RPCHandlerFunc {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.rpcHandlers[method]
}

func (c *Client) registerRun(parent context.Context, logID int64, timeoutSec int) (context.Context, context.CancelFunc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.activeRuns[logID]; exists {
		return nil, nil
	}
	var runCtx context.Context
	var cancel context.CancelFunc
	if timeoutSec > 0 {
		runCtx, cancel = context.WithTimeout(parent, time.Duration(timeoutSec)*time.Second)
	} else {
		runCtx, cancel = context.WithCancel(parent)
	}
	c.activeRuns[logID] = cancel
	return runCtx, cancel
}

func (c *Client) unregisterRun(logID int64) {
	c.mu.Lock()
	delete(c.activeRuns, logID)
	c.mu.Unlock()
}

func (c *Client) cancelRun(logID int64) bool {
	c.mu.RLock()
	cancel, ok := c.activeRuns[logID]
	c.mu.RUnlock()
	if ok && cancel != nil {
		cancel()
		return true
	}
	return false
}

func (c *Client) activeLogIDs() []int64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]int64, 0, len(c.activeRuns))
	for id := range c.activeRuns {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func cloneLabels(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func resolveWebSocketURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("wsagent client: ServerURL is required")
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("wsagent client: invalid ServerURL: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("wsagent client: unsupported scheme %q", u.Scheme)
	}
	p := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(p, "/connect") {
		u.Path = p + "/api/plugins/wsagent/public/connect"
	}
	return u.String(), nil
}
