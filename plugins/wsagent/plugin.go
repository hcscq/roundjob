package wsagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/roundjob/roundjob/internal/job"
	"github.com/roundjob/roundjob/internal/router"
	"github.com/roundjob/roundjob/internal/version"
	"github.com/roundjob/roundjob/pkg/plugin"
	"github.com/roundjob/roundjob/pkg/schema"
	sdkws "github.com/roundjob/roundjob/pkg/wsagent"
)

func init() {
	plugin.Register(PluginID, func() plugin.Plugin {
		return New()
	})
}

// Option customizes plugins/wsagent configuration (primarily for tests).
type Option func(*Plugin)

// WithHeartbeatTTL overrides Redis node heartbeat TTL.
func WithHeartbeatTTL(d time.Duration) Option {
	return func(p *Plugin) { p.optHeartbeatTTL = d }
}

// WithOrphanGrace overrides the offline grace period before reaping active orphan runs.
func WithOrphanGrace(d time.Duration) Option {
	return func(p *Plugin) { p.optOrphanGrace = d }
}

// WithMaxLogBytes overrides the per-execution log byte cap before truncation.
func WithMaxLogBytes(n int64) Option {
	return func(p *Plugin) { p.optMaxLogBytes = n }
}

// WithLogRetentionDays overrides log cleanup retention days.
func WithLogRetentionDays(days int) Option {
	return func(p *Plugin) { p.optRetentionDays = days }
}

// WithReaperInterval overrides how frequently the orphan reaper polls active runs.
func WithReaperInterval(d time.Duration) Option {
	return func(p *Plugin) { p.optReaperInterval = d }
}

// WithRPCTimeout overrides the timeout waiting for an agent RPC/dispatch/kill acknowledgement.
func WithRPCTimeout(d time.Duration) Option {
	return func(p *Plugin) { p.optRPCTimeout = d }
}

// WithPodID overrides this replica's Pod ID (primarily for deterministic multi-replica tests).
func WithPodID(podID string) Option {
	return func(p *Plugin) { p.optPodID = podID }
}

type localConn struct {
	nodeID    string
	connID    string
	appName   string
	conn      *websocket.Conn
	writeMu   sync.Mutex
	pendingMu sync.Mutex
	pending   map[string]chan sdkws.Envelope
}

func (c *localConn) writeEnvelope(frameType sdkws.FrameType, reqID string, payload any) error {
	raw, err := sdkws.EncodeEnvelope(frameType, reqID, payload)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return c.conn.WriteMessage(websocket.TextMessage, raw)
}

func (c *localConn) callControl(ctx context.Context, frameType sdkws.FrameType, payload any, wantAck sdkws.FrameType) (sdkws.Envelope, error) {
	reqID := randomTokenHex(8)
	ch := make(chan sdkws.Envelope, 1)
	c.pendingMu.Lock()
	c.pending[reqID] = ch
	c.pendingMu.Unlock()
	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, reqID)
		c.pendingMu.Unlock()
	}()

	if err := c.writeEnvelope(frameType, reqID, payload); err != nil {
		return sdkws.Envelope{}, err
	}

	select {
	case <-ctx.Done():
		return sdkws.Envelope{}, ctx.Err()
	case env := <-ch:
		if wantAck != "" && env.Type != wantAck {
			return env, fmt.Errorf("unexpected response frame %q (want %q)", env.Type, wantAck)
		}
		return env, nil
	}
}

func (c *localConn) deliverReply(env sdkws.Envelope) {
	if env.ReqID == "" {
		return
	}
	c.pendingMu.Lock()
	ch, ok := c.pending[env.ReqID]
	c.pendingMu.Unlock()
	if ok {
		select {
		case ch <- env:
		default:
		}
	}
}

// Plugin implements RoundJob's multi-replica outbound WebSocket Agent executor plugin.
type Plugin struct {
	optHeartbeatTTL   time.Duration
	optOrphanGrace    time.Duration
	optMaxLogBytes    int64
	optRetentionDays  int
	optReaperInterval time.Duration
	optRPCTimeout     time.Duration
	optPodID          string

	enabled       bool
	podID         string
	accessToken   string
	heartbeatTTL  time.Duration
	orphanGrace   time.Duration
	retentionDays int
	reaperIntv    time.Duration
	rpcTimeout    time.Duration

	logger   *slog.Logger
	db       *pgxpool.Pool
	rdb      *redis.Client
	svc      plugin.CoreServices
	router   *clusterRouter
	logStore *logStore

	connsMu sync.RWMutex
	conns   map[string]*localConn

	hooksMu        sync.RWMutex
	hbHooks        map[int]func(HeartbeatEvent)
	runFinishHooks map[int]func(RunFinishedEvent)
	nextHookID     int
	stopOnceMu     sync.Mutex
	bgCancel       context.CancelFunc
	wg             sync.WaitGroup
}

// New constructs a new wsagent Plugin.
func New(opts ...Option) *Plugin {
	p := &Plugin{
		conns:          map[string]*localConn{},
		hbHooks:        map[int]func(HeartbeatEvent){},
		runFinishHooks: map[int]func(RunFinishedEvent){},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	return p
}

func (p *Plugin) ID() string          { return PluginID }
func (p *Plugin) Name() string        { return "WebSocket Agent Executor" }
func (p *Plugin) Version() string     { return version.Version }
func (p *Plugin) Description() string { return "Multi-replica outbound WebSocket agent routing, RPC, and SSE log streaming." }

// ExecutorType returns "wsagent".
func (p *Plugin) ExecutorType() string { return PluginID }

// Start initializes Redis state, Pod Pub/Sub command subscriber, log store, and orphan reaper.
func (p *Plugin) Start(ctx context.Context, rt plugin.Runtime) error {
	p.logger = rt.Logger
	if p.logger == nil {
		p.logger = slog.Default()
	}
	p.db = rt.DB
	p.rdb = rt.Redis
	p.svc = rt.Services
	p.accessToken = rt.Config.AccessToken

	p.enabled = rt.Config.WSAgentEnabled
	if p.optHeartbeatTTL > 0 {
		p.heartbeatTTL = p.optHeartbeatTTL
	} else if rt.Config.WSAgentHeartbeatTTL > 0 {
		p.heartbeatTTL = rt.Config.WSAgentHeartbeatTTL
	} else {
		p.heartbeatTTL = 45 * time.Second
	}

	if p.optOrphanGrace > 0 {
		p.orphanGrace = p.optOrphanGrace
	} else if rt.Config.WSAgentOrphanGrace > 0 {
		p.orphanGrace = rt.Config.WSAgentOrphanGrace
	} else {
		p.orphanGrace = 60 * time.Second
	}

	maxLogBytes := rt.Config.WSAgentMaxLogBytes
	if p.optMaxLogBytes > 0 {
		maxLogBytes = p.optMaxLogBytes
	} else if maxLogBytes <= 0 {
		maxLogBytes = 2 * 1024 * 1024
	}

	if p.optRetentionDays > 0 {
		p.retentionDays = p.optRetentionDays
	} else if rt.Config.WSAgentLogRetentionDays > 0 {
		p.retentionDays = rt.Config.WSAgentLogRetentionDays
	} else {
		p.retentionDays = 14
	}

	if p.optReaperInterval > 0 {
		p.reaperIntv = p.optReaperInterval
	} else {
		p.reaperIntv = 10 * time.Second
	}

	if p.optRPCTimeout > 0 {
		p.rpcTimeout = p.optRPCTimeout
	} else {
		p.rpcTimeout = 10 * time.Second
	}

	if p.optPodID != "" {
		p.podID = p.optPodID
	} else {
		base := rt.InstanceID
		if base == "" {
			base = "pod"
		}
		p.podID = base + "-" + randomTokenHex(4)
	}

	p.logStore = newLogStore(p.db, p.rdb, maxLogBytes, p.retentionDays)

	if !p.enabled {
		rt.ProvideService(ServiceKey, p)
		return nil
	}
	if p.rdb == nil {
		return fmt.Errorf("wsagent plugin: redis client is required")
	}

	p.router = newClusterRouter(p.rdb, p.podID, p.heartbeatTTL, p.orphanGrace)

	sub := p.rdb.Subscribe(ctx, podCmdChannel(p.podID))
	if _, err := sub.Receive(ctx); err != nil {
		_ = sub.Close()
		return fmt.Errorf("wsagent subscribe pod cmd: %w", err)
	}

	bgCtx, cancel := context.WithCancel(context.Background())
	p.stopOnceMu.Lock()
	p.bgCancel = cancel
	p.stopOnceMu.Unlock()

	p.wg.Add(2)
	go p.podCmdLoop(bgCtx, sub)
	go p.reaperLoop(bgCtx)

	if p.db != nil {
		p.wg.Add(1)
		go p.retentionLoop(bgCtx)
	}

	rt.ProvideService(ServiceKey, p)
	return nil
}

// Stop tears down background loops, closes local WS connections, and clears owned Redis keys.
func (p *Plugin) Stop(ctx context.Context) error {
	p.stopOnceMu.Lock()
	cancel := p.bgCancel
	p.bgCancel = nil
	p.stopOnceMu.Unlock()
	if cancel != nil {
		cancel()
	}

	p.connsMu.Lock()
	conns := make([]*localConn, 0, len(p.conns))
	for _, lc := range p.conns {
		conns = append(conns, lc)
	}
	p.conns = map[string]*localConn{}
	p.connsMu.Unlock()

	now := time.Now().UTC()
	for _, lc := range conns {
		if p.router != nil {
			owner := p.podID + ":" + lc.connID
			if p.router.markNodeDisconnectedIfOwned(ctx, lc.nodeID, owner, now) {
				p.markPGNodeOffline(ctx, lc.nodeID, p.podID)
			}
		}
		_ = lc.conn.Close()
	}

	done := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *Plugin) podCmdLoop(ctx context.Context, sub *redis.PubSub) {
	defer p.wg.Done()
	defer sub.Close()
	var workers sync.WaitGroup
	defer workers.Wait()
	ch := sub.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			var cmd podCommand
			if err := json.Unmarshal([]byte(msg.Payload), &cmd); err != nil {
				continue
			}
			workers.Add(1)
			go func(c podCommand) {
				defer workers.Done()
				p.handlePodCommand(ctx, c)
			}(cmd)
		}
	}
}

func (p *Plugin) handlePodCommand(ctx context.Context, cmd podCommand) {
	callCtx, cancel := context.WithTimeout(ctx, p.rpcTimeout)
	defer cancel()

	var rep podReply
	rep.ReqID = cmd.ReqID

	switch cmd.Type {
	case "dispatch":
		var req plugin.DispatchRequest
		if err := json.Unmarshal(cmd.Payload, &req); err != nil {
			rep.Error = err.Error()
		} else {
			res, err := p.localDispatch(callCtx, cmd.NodeID, req)
			if err != nil {
				rep.Error = err.Error()
			} else {
				rep.OK = true
				rep.Data, _ = json.Marshal(res)
			}
		}
	case "kill":
		var req plugin.KillRequest
		if err := json.Unmarshal(cmd.Payload, &req); err != nil {
			rep.Error = err.Error()
		} else {
			res, err := p.localKill(callCtx, cmd.NodeID, req)
			if err != nil {
				rep.Error = err.Error()
			} else {
				rep.OK = true
				rep.Data, _ = json.Marshal(res)
			}
		}
	case "beat":
		if err := p.localBeat(callCtx, cmd.NodeID); err != nil {
			rep.Error = err.Error()
		} else {
			rep.OK = true
		}
	case "rpc":
		var w rpcPayloadWire
		if err := json.Unmarshal(cmd.Payload, &w); err != nil {
			rep.Error = err.Error()
		} else {
			out, err := p.localRPC(callCtx, cmd.NodeID, w.Method, w.Payload)
			if err != nil {
				rep.Error = err.Error()
			} else {
				rep.OK = true
				rep.Data = out
			}
		}
	case "evict":
		var w struct {
			ConnID string `json:"connId"`
		}
		_ = json.Unmarshal(cmd.Payload, &w)
		p.evictLocalConn(cmd.NodeID, w.ConnID)
		if cmd.ReplyChannel == "" {
			return
		}
		rep.OK = true
	default:
		rep.Error = fmt.Sprintf("unknown pod command %q", cmd.Type)
	}

	if cmd.ReplyChannel == "" {
		return
	}
	raw, _ := json.Marshal(rep)
	_ = p.rdb.Publish(ctx, cmd.ReplyChannel, raw).Err()
}

func (p *Plugin) evictLocalConn(nodeID, targetConnID string) {
	p.connsMu.Lock()
	lc := p.conns[nodeID]
	if lc == nil || (targetConnID != "" && lc.connID != targetConnID) {
		p.connsMu.Unlock()
		return
	}
	delete(p.conns, nodeID)
	p.connsMu.Unlock()
	_ = lc.conn.Close()
}

// ResolveTargets implements plugin.ExecutorProvider with handler capability and label/node affinity filtering.
func (p *Plugin) ResolveTargets(ctx context.Context, req plugin.TargetRequest) ([]plugin.TargetInstance, error) {
	if req.AddressType == job.AddressManual {
		addrs := router.SortAddresses(job.ManualAddresses(req.ManualList))
		out := make([]plugin.TargetInstance, 0, len(addrs))
		for _, addr := range addrs {
			out = append(out, plugin.TargetInstance{Address: addr, TTLSeconds: -1, Static: true})
		}
		return out, nil
	}
	if p.router == nil {
		return nil, fmt.Errorf("wsagent plugin not active")
	}
	nodes, err := p.router.listNodes(ctx, req.AppName)
	if err != nil {
		return nil, err
	}

	targetNode, wantLabels := extractAffinityParams(req.EffectiveParams)
	wantHandler := ""
	if req.Job != nil {
		wantHandler = req.Job.ExecutorHandler
	}

	out := make([]plugin.TargetInstance, 0, len(nodes))
	for _, n := range nodes {
		if targetNode != "" && n.NodeID != targetNode {
			continue
		}
		if wantHandler != "" && len(n.Handlers) > 0 && !slices.Contains(n.Handlers, wantHandler) {
			continue
		}
		if !labelsMatch(n.Labels, wantLabels) {
			continue
		}
		out = append(out, plugin.TargetInstance{
			Address:    n.NodeID,
			TTLSeconds: n.TTLSeconds,
			LastUnix:   n.LastSeenAt.Unix(),
			Labels:     n.Labels,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out, nil
}

// Beat implements plugin.ExecutorProvider.Beat using cross-Pod WS Ping/Beat frames.
func (p *Plugin) Beat(ctx context.Context, target string) error {
	return p.BeatNode(ctx, target)
}

// Dispatch implements plugin.ExecutorProvider.Dispatch using cross-Pod WS routing.
func (p *Plugin) Dispatch(ctx context.Context, req plugin.DispatchRequest) (plugin.DispatchResult, error) {
	return p.DispatchToNode(ctx, req.Target, req)
}

// Kill implements plugin.ExecutorProvider.Kill, sending exact LogID termination to the target node.
func (p *Plugin) Kill(ctx context.Context, req plugin.KillRequest) (plugin.KillResult, error) {
	return p.KillOnNode(ctx, req.Target, req)
}

// FetchLog retrieves persisted log chunks from PostgreSQL or Redis fallback.
func (p *Plugin) FetchLog(ctx context.Context, req plugin.LogRequest) (plugin.LogChunk, error) {
	if p.logStore == nil {
		return plugin.LogChunk{}, fmt.Errorf("wsagent log store not initialized")
	}
	return p.logStore.FetchChunk(ctx, req.LogID, req.FromLineNum)
}

// StreamLog implements plugin.LogStreamProvider: subscribes to live Redis Pub/Sub first,
// then replays persisted chunks so no lines or terminal events are missed across replicas.
func (p *Plugin) StreamLog(ctx context.Context, req plugin.LogRequest) (<-chan plugin.LogEvent, error) {
	if p.rdb == nil || p.logStore == nil {
		return nil, fmt.Errorf("wsagent plugin not active")
	}
	fromLine := req.FromLineNum
	if fromLine <= 0 {
		fromLine = 1
	}

	sub := p.rdb.Subscribe(ctx, logStreamChannel(req.LogID))
	if _, err := sub.Receive(ctx); err != nil {
		_ = sub.Close()
		return nil, fmt.Errorf("subscribe log stream: %w", err)
	}

	chunks, meta, err := p.logStore.ReadChunks(ctx, req.LogID, fromLine)
	if err != nil {
		_ = sub.Close()
		return nil, err
	}

	out := make(chan plugin.LogEvent, 64)
	go func() {
		defer close(out)
		defer sub.Close()

		var lastSeq int64
		for _, c := range chunks {
			if c.Seq > lastSeq {
				lastSeq = c.Seq
			}
			lines := sliceChunkFromLine(c, fromLine)
			if len(lines) == 0 {
				continue
			}
			select {
			case <-ctx.Done():
				return
			case out <- plugin.LogEvent{Seq: c.Seq, Lines: lines}:
			}
		}

		if meta.Ended || req.Terminal {
			status := meta.Status
			errMsg := ""
			if status == "" {
				if req.HandleCode == 200 {
					status = "success"
				} else {
					status = "failed"
				}
			}
			if status != "success" {
				errMsg = req.HandleMsg
				if errMsg == "" {
					errMsg = req.TriggerMsg
				}
			}
			select {
			case <-ctx.Done():
			case out <- plugin.LogEvent{Done: true, Status: status, Error: errMsg}:
			}
			return
		}

		ch := sub.Channel()
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					return
				}
				var ev plugin.LogEvent
				if err := json.Unmarshal([]byte(msg.Payload), &ev); err != nil {
					continue
				}
				if !ev.Done && ev.Seq > 0 && ev.Seq <= lastSeq {
					continue
				}
				if ev.Seq > lastSeq {
					lastSeq = ev.Seq
				}
				select {
				case <-ctx.Done():
					return
				case out <- ev:
				}
				if ev.Done {
					return
				}
			}
		}
	}()
	return out, nil
}

// SendRPC implements Service.SendRPC across Pod boundaries via Redis Pub/Sub.
func (p *Plugin) SendRPC(ctx context.Context, nodeID, method string, payload json.RawMessage) (json.RawMessage, error) {
	callCtx, cancel := p.withRPCTimeout(ctx)
	defer cancel()
	if lc := p.localConn(nodeID); lc != nil {
		return p.localRPC(callCtx, nodeID, method, payload)
	}
	node, ok, err := p.GetNode(callCtx, nodeID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("agent node %q is offline", nodeID)
	}
	if node.PodID == p.podID {
		return nil, fmt.Errorf("agent node %q connection not found on pod %s", nodeID, p.podID)
	}
	rep, err := p.router.forwardCommand(callCtx, node.PodID, "rpc", nodeID, rpcPayloadWire{
		Method: method, Payload: payload,
	})
	if err != nil {
		return nil, err
	}
	if !rep.OK {
		return nil, errors.New(rep.Error)
	}
	return rep.Data, nil
}

// DispatchToNode implements Service.DispatchToNode across Pod boundaries via Redis Pub/Sub.
func (p *Plugin) DispatchToNode(ctx context.Context, nodeID string, req plugin.DispatchRequest) (plugin.DispatchResult, error) {
	callCtx, cancel := p.withRPCTimeout(ctx)
	defer cancel()
	if lc := p.localConn(nodeID); lc != nil {
		return p.localDispatch(callCtx, nodeID, req)
	}
	node, ok, err := p.GetNode(callCtx, nodeID)
	if err != nil {
		return plugin.DispatchResult{Code: 500, Message: err.Error()}, err
	}
	if !ok {
		return plugin.DispatchResult{Code: 500, Message: "agent node offline"}, fmt.Errorf("agent node %q is offline", nodeID)
	}
	if node.PodID == p.podID {
		return plugin.DispatchResult{Code: 500, Message: "agent node unavailable"}, fmt.Errorf("agent node %q connection not found on pod %s", nodeID, p.podID)
	}
	rep, err := p.router.forwardCommand(callCtx, node.PodID, "dispatch", nodeID, req)
	if err != nil {
		return plugin.DispatchResult{Code: 500, Message: err.Error()}, err
	}
	if !rep.OK {
		return plugin.DispatchResult{Code: 500, Message: rep.Error}, errors.New(rep.Error)
	}
	var res plugin.DispatchResult
	_ = json.Unmarshal(rep.Data, &res)
	return res, nil
}

// KillOnNode implements Service.KillOnNode across Pod boundaries via Redis Pub/Sub.
func (p *Plugin) KillOnNode(ctx context.Context, nodeID string, req plugin.KillRequest) (plugin.KillResult, error) {
	callCtx, cancel := p.withRPCTimeout(ctx)
	defer cancel()
	if lc := p.localConn(nodeID); lc != nil {
		return p.localKill(callCtx, nodeID, req)
	}
	node, ok, err := p.GetNode(callCtx, nodeID)
	if err != nil {
		return plugin.KillResult{Code: 500, Message: err.Error()}, err
	}
	if !ok {
		return plugin.KillResult{Code: 500, Message: "agent node offline"}, fmt.Errorf("agent node %q is offline", nodeID)
	}
	if node.PodID == p.podID {
		return plugin.KillResult{Code: 500, Message: "agent node unavailable"}, fmt.Errorf("agent node %q connection not found on pod %s", nodeID, p.podID)
	}
	rep, err := p.router.forwardCommand(callCtx, node.PodID, "kill", nodeID, req)
	if err != nil {
		return plugin.KillResult{Code: 500, Message: err.Error()}, err
	}
	if !rep.OK {
		return plugin.KillResult{Code: 500, Message: rep.Error}, errors.New(rep.Error)
	}
	var res plugin.KillResult
	_ = json.Unmarshal(rep.Data, &res)
	return res, nil
}

// BeatNode implements Service.BeatNode across Pod boundaries via Redis Pub/Sub.
func (p *Plugin) BeatNode(ctx context.Context, nodeID string) error {
	callCtx, cancel := p.withRPCTimeout(ctx)
	defer cancel()
	if lc := p.localConn(nodeID); lc != nil {
		return p.localBeat(callCtx, nodeID)
	}
	node, ok, err := p.GetNode(callCtx, nodeID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("agent node %q is offline", nodeID)
	}
	if node.PodID == p.podID {
		return fmt.Errorf("agent node %q connection not found on pod %s", nodeID, p.podID)
	}
	rep, err := p.router.forwardCommand(callCtx, node.PodID, "beat", nodeID, struct{}{})
	if err != nil {
		return err
	}
	if !rep.OK {
		return errors.New(rep.Error)
	}
	return nil
}

// ListNodes returns currently live WS agent nodes optionally filtered by appName.
func (p *Plugin) ListNodes(ctx context.Context, appName string) ([]NodeInfo, error) {
	if p.router == nil {
		return nil, nil
	}
	return p.router.listNodes(ctx, appName)
}

// GetNode returns live metadata for a single WS agent node.
func (p *Plugin) GetNode(ctx context.Context, nodeID string) (NodeInfo, bool, error) {
	if p.router == nil {
		return NodeInfo{}, false, nil
	}
	return p.router.getNode(ctx, nodeID)
}

// OnHeartbeat registers a hook called whenever any agent node sends a heartbeat frame to this Pod.
func (p *Plugin) OnHeartbeat(fn func(HeartbeatEvent)) func() {
	if fn == nil {
		return func() {}
	}
	p.hooksMu.Lock()
	p.nextHookID++
	id := p.nextHookID
	p.hbHooks[id] = fn
	p.hooksMu.Unlock()
	return func() {
		p.hooksMu.Lock()
		delete(p.hbHooks, id)
		p.hooksMu.Unlock()
	}
}

// OnRunFinished registers a hook called when a WS agent run finishes or is orphan-reaped.
func (p *Plugin) OnRunFinished(fn func(RunFinishedEvent)) func() {
	if fn == nil {
		return func() {}
	}
	p.hooksMu.Lock()
	p.nextHookID++
	id := p.nextHookID
	p.runFinishHooks[id] = fn
	p.hooksMu.Unlock()
	return func() {
		p.hooksMu.Lock()
		delete(p.runFinishHooks, id)
		p.hooksMu.Unlock()
	}
}

func (p *Plugin) emitHeartbeatEvent(ev HeartbeatEvent) {
	p.hooksMu.RLock()
	fns := make([]func(HeartbeatEvent), 0, len(p.hbHooks))
	for _, fn := range p.hbHooks {
		fns = append(fns, fn)
	}
	p.hooksMu.RUnlock()
	for _, fn := range fns {
		fn(ev)
	}
}

func (p *Plugin) emitRunFinishedEvent(ev RunFinishedEvent) {
	p.hooksMu.RLock()
	fns := make([]func(RunFinishedEvent), 0, len(p.runFinishHooks))
	for _, fn := range p.runFinishHooks {
		fns = append(fns, fn)
	}
	p.hooksMu.RUnlock()
	for _, fn := range fns {
		fn(ev)
	}
}

func (p *Plugin) localDispatch(ctx context.Context, nodeID string, req plugin.DispatchRequest) (plugin.DispatchResult, error) {
	lc := p.localConn(nodeID)
	if lc == nil {
		return plugin.DispatchResult{Code: 500, Message: "node not locally connected"}, fmt.Errorf("node %q not connected to pod %s", nodeID, p.podID)
	}
	env, err := lc.callControl(ctx, sdkws.FrameDispatch, sdkws.DispatchPayload{
		JobID:          req.JobID,
		LogID:          req.LogID,
		AppName:        req.AppName,
		Handler:        req.Handler,
		Params:         req.Params,
		TimeoutSeconds: req.TimeoutSeconds,
		TriggerTimeMs:  req.TriggerTimeMs,
		Metadata:       req.Metadata,
	}, sdkws.FrameDispatchAck)
	if err != nil {
		return plugin.DispatchResult{Code: 500, Message: err.Error()}, err
	}
	ack, err := sdkws.DecodePayload[sdkws.DispatchAckPayload](env.Payload)
	if err != nil {
		return plugin.DispatchResult{Code: 500, Message: err.Error()}, err
	}
	return plugin.DispatchResult{Code: ack.Code, Message: ack.Message}, nil
}

func (p *Plugin) localKill(ctx context.Context, nodeID string, req plugin.KillRequest) (plugin.KillResult, error) {
	lc := p.localConn(nodeID)
	if lc == nil {
		return plugin.KillResult{Code: 500, Message: "node not locally connected"}, fmt.Errorf("node %q not connected to pod %s", nodeID, p.podID)
	}
	env, err := lc.callControl(ctx, sdkws.FrameKill, sdkws.KillPayload{
		LogID:  req.LogID,
		JobID:  req.JobID,
		Reason: req.Reason,
	}, sdkws.FrameKillAck)
	if err != nil {
		return plugin.KillResult{Code: 500, Message: err.Error()}, err
	}
	ack, err := sdkws.DecodePayload[sdkws.KillAckPayload](env.Payload)
	if err != nil {
		return plugin.KillResult{Code: 500, Message: err.Error()}, err
	}
	return plugin.KillResult{Code: ack.Code, Message: ack.Message}, nil
}

func (p *Plugin) localBeat(ctx context.Context, nodeID string) error {
	lc := p.localConn(nodeID)
	if lc == nil {
		return fmt.Errorf("node %q not connected to pod %s", nodeID, p.podID)
	}
	env, err := lc.callControl(ctx, sdkws.FrameBeat, sdkws.BeatPayload{SentAt: time.Now().UTC()}, sdkws.FrameBeatAck)
	if err != nil {
		return err
	}
	ack, err := sdkws.DecodePayload[sdkws.BeatAckPayload](env.Payload)
	if err != nil {
		return err
	}
	if !ack.OK {
		return fmt.Errorf("agent beat unhealthy: %s", ack.Message)
	}
	return nil
}

func (p *Plugin) localRPC(ctx context.Context, nodeID, method string, payload json.RawMessage) (json.RawMessage, error) {
	lc := p.localConn(nodeID)
	if lc == nil {
		return nil, fmt.Errorf("node %q not connected to pod %s", nodeID, p.podID)
	}
	env, err := lc.callControl(ctx, sdkws.FrameRPCRequest, sdkws.RPCRequestPayload{
		Method:  method,
		Payload: payload,
	}, sdkws.FrameRPCResponse)
	if err != nil {
		return nil, err
	}
	resp, err := sdkws.DecodePayload[sdkws.RPCResponsePayload](env.Payload)
	if err != nil {
		return nil, err
	}
	if resp.Error != "" {
		return nil, errors.New(resp.Error)
	}
	return resp.Payload, nil
}

func (p *Plugin) localConn(nodeID string) *localConn {
	p.connsMu.RLock()
	defer p.connsMu.RUnlock()
	return p.conns[nodeID]
}

func (p *Plugin) withRPCTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	d := p.rpcTimeout
	if d <= 0 {
		d = 10 * time.Second
	}
	return context.WithTimeout(ctx, d)
}

func (p *Plugin) reaperLoop(ctx context.Context) {
	defer p.wg.Done()
	t := time.NewTicker(p.reaperIntv)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			p.reapOrphansOnce(ctx)
		}
	}
}

func (p *Plugin) reapOrphansOnce(ctx context.Context) {
	if p.router == nil || p.svc == nil {
		return
	}
	acquired, err := p.router.acquireReaperLock(ctx, 10*time.Second)
	if err != nil || !acquired {
		return
	}
	defer p.router.releaseReaperLock(ctx)

	active, err := p.svc.ListActiveLogs(ctx, PluginID)
	if err != nil {
		return
	}
	now := time.Now().UTC()
	for _, item := range active {
		if item.ExecutorAddress == "" {
			continue
		}
		_, alive, err := p.GetNode(ctx, item.ExecutorAddress)
		if err != nil {
			continue
		}
		if alive {
			p.router.clearMissingSince(ctx, item.LogID)
			continue
		}

		offlineSince, hasDisc := p.router.disconnectedAt(ctx, item.ExecutorAddress)
		if !hasDisc {
			offlineSince, err = p.router.markOrReadMissingSince(ctx, item.LogID, now)
			if err != nil {
				continue
			}
		}
		if now.Sub(offlineSince) < p.orphanGrace {
			continue
		}

		if p.logStore != nil {
			_ = p.logStore.MarkEnded(ctx, item.LogID, "orphaned", now)
		}
		p.router.publishLogEvent(ctx, item.LogID, plugin.LogEvent{
			Done:   true,
			Status: "orphaned",
			Error:  "agent node offline past orphan grace period",
		})
		_ = p.svc.ReportExecutionResult(ctx, plugin.ExecutionResult{
			LogID:      item.LogID,
			HandleCode: 500,
			HandleMsg:  "agent node offline (orphan reaped)",
			FinishedAt: now,
		})
		p.router.clearMissingSince(ctx, item.LogID)
		p.emitRunFinishedEvent(RunFinishedEvent{
			LogID:      item.LogID,
			JobID:      item.JobID,
			NodeID:     item.ExecutorAddress,
			HandleCode: 500,
			HandleMsg:  "agent node offline (orphan reaped)",
			Orphaned:   true,
			FinishedAt: now,
		})
	}
}

func (p *Plugin) retentionLoop(ctx context.Context) {
	defer p.wg.Done()
	t := time.NewTicker(6 * time.Hour)
	defer t.Stop()
	cleanup := func() {
		if p.logStore == nil || p.retentionDays <= 0 {
			return
		}
		cutoff := time.Now().UTC().Add(-time.Duration(p.retentionDays) * 24 * time.Hour)
		if n, err := p.logStore.CleanupExpiredLogs(ctx, cutoff); err != nil && p.logger != nil {
			p.logger.Warn("wsagent log retention cleanup", "err", err)
		} else if n > 0 && p.logger != nil {
			p.logger.Info("wsagent expired logs pruned", "deletedMeta", n)
		}
	}
	cleanup()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			cleanup()
		}
	}
}

// TaskCatalog declares built-in generic handlers offered by the reference ws-agent binary.
func (p *Plugin) TaskCatalog(_ context.Context) ([]plugin.TaskDescriptor, error) {
	return []plugin.TaskDescriptor{
		{
			PluginID:     PluginID,
			ExecutorType: PluginID,
			Handler:      "echo",
			DisplayName:  "Echo Parameters",
			Description:  "Logs received parameters on the target agent node for health verification.",
			Capabilities: plugin.TaskCapabilities{
				SupportsParams:    true,
				SupportsDryRun:    true,
				SupportsKill:      true,
				SupportsLogStream: true,
			},
			ParamsSchema: &schema.ParamSchema{
				Version:           "1",
				AdditionalAllowed: true,
				Fields: []schema.FieldSchema{
					{Key: "message", Label: "Message", Type: schema.FieldString},
					{Key: "targetNode", Label: "Target Node ID", Type: schema.FieldString},
				},
			},
		},
		{
			PluginID:     PluginID,
			ExecutorType: PluginID,
			Handler:      "sleep",
			DisplayName:  "Timed Sleep",
			Description:  "Sleeps for the requested seconds while streaming progress logs.",
			Capabilities: plugin.TaskCapabilities{
				SupportsParams:    true,
				SupportsDryRun:    true,
				SupportsKill:      true,
				SupportsLogStream: true,
			},
			ParamsSchema: &schema.ParamSchema{
				Version:           "1",
				AdditionalAllowed: true,
				Fields: []schema.FieldSchema{
					{Key: "seconds", Label: "Duration (s)", Type: schema.FieldInt, Default: 5},
					{Key: "targetNode", Label: "Target Node ID", Type: schema.FieldString},
				},
			},
		},
	}, nil
}

// UIManifest declares the console menu and route entry for WS agent nodes.
func (p *Plugin) UIManifest() plugin.UIManifest {
	return plugin.UIManifest{
		PluginID:    PluginID,
		Name:        p.Name(),
		Version:     p.Version(),
		Description: p.Description(),
		Menus: []plugin.UIMenuItem{
			{
				Key:          "wsagent-nodes",
				Label:        "Agent 节点",
				LabelEn:      "Agent Nodes",
				Icon:         "CloudServerOutlined",
				Path:         "/plugins/wsagent/nodes",
				Group:        "执行器任务",
				Order:        40,
				RequiredPerm: "job:read",
			},
		},
		Routes: []plugin.UIRouteMeta{
			{
				Path:        "/plugins/wsagent/nodes",
				ComponentID: "wsagent.nodes",
				Title:       "Agent 节点",
				TitleEn:     "Agent Nodes",
			},
		},
	}
}

func extractAffinityParams(raw string) (targetNode string, labels map[string]string) {
	trimmed := json.RawMessage(raw)
	if len(trimmed) == 0 {
		return "", nil
	}
	var obj map[string]any
	if json.Unmarshal([]byte(raw), &obj) != nil || obj == nil {
		return "", nil
	}
	if s, ok := obj["targetNode"].(string); ok {
		targetNode = s
	}
	if lbls, ok := obj["nodeLabels"].(map[string]any); ok && len(lbls) > 0 {
		labels = make(map[string]string, len(lbls))
		for k, v := range lbls {
			labels[k] = fmt.Sprint(v)
		}
	}
	return targetNode, labels
}

func labelsMatch(nodeLabels, want map[string]string) bool {
	if len(want) == 0 {
		return true
	}
	for k, wv := range want {
		if nodeLabels[k] != wv {
			return false
		}
	}
	return true
}
