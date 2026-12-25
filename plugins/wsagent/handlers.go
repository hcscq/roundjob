package wsagent

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"

	pkgauth "github.com/roundjob/roundjob/pkg/auth"
	"github.com/roundjob/roundjob/pkg/plugin"
	sdkws "github.com/roundjob/roundjob/pkg/wsagent"
)

var wsUpgrader = websocket.Upgrader{
	HandshakeTimeout: 10 * time.Second,
	CheckOrigin:      func(*http.Request) bool { return true },
}

// RegisterRoutes mounts the public WebSocket connect endpoint and authenticated node management endpoints.
func (p *Plugin) RegisterRoutes(reg plugin.RouteRegistrar) {
	reg.Public(func(r chi.Router) {
		r.Get("/connect", p.handleWSConnect)
	})
	reg.Authenticated(func(r chi.Router) {
		r.Get("/nodes", p.handleListNodes)
		r.Get("/nodes/{nodeId}", p.handleGetNode)
		r.Post("/nodes/{nodeId}/beat", p.handleBeatNode)
		r.Post("/nodes/{nodeId}/rpc", p.handleRPCNode)
	})
}

func (p *Plugin) handleWSConnect(w http.ResponseWriter, r *http.Request) {
	if !p.enabled || p.router == nil {
		writeErr(w, http.StatusServiceUnavailable, "wsagent plugin disabled")
		return
	}
	if !p.checkAgentToken(r) {
		writeErr(w, http.StatusUnauthorized, "unauthorized agent token")
		return
	}

	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	_, regRaw, err := conn.ReadMessage()
	if err != nil {
		_ = conn.Close()
		return
	}
	var regEnv sdkws.Envelope
	if err := json.Unmarshal(regRaw, &regEnv); err != nil || regEnv.Type != sdkws.FrameRegister {
		_ = conn.Close()
		return
	}
	regPayload, err := sdkws.DecodePayload[sdkws.RegisterPayload](regEnv.Payload)
	if err != nil || strings.TrimSpace(regPayload.NodeID) == "" {
		_ = conn.Close()
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	now := time.Now().UTC()
	nodeID := strings.TrimSpace(regPayload.NodeID)
	appName := strings.TrimSpace(regPayload.AppName)
	if appName == "" {
		appName = "default"
	}

	info := NodeInfo{
		NodeID:       nodeID,
		AppName:      appName,
		PodID:        p.podID,
		Hostname:     regPayload.Hostname,
		OS:           regPayload.OS,
		Arch:         regPayload.Arch,
		Version:      regPayload.Version,
		Labels:       regPayload.Labels,
		Handlers:     regPayload.Handlers,
		Capabilities: regPayload.Capabilities,
		Status:       "ONLINE",
		ConnectedAt:  now,
		LastSeenAt:   now,
	}

	lc := &localConn{
		nodeID:  nodeID,
		connID:  randomTokenHex(8),
		appName: appName,
		conn:    conn,
		pending: map[string]chan sdkws.Envelope{},
	}
	owner := p.podID + ":" + lc.connID

	p.connsMu.Lock()
	oldConn := p.conns[nodeID]
	p.conns[nodeID] = lc
	p.connsMu.Unlock()
	if oldConn != nil {
		_ = oldConn.conn.Close()
	}

	hbSuggestMs := (p.heartbeatTTL / 3).Milliseconds()
	if hbSuggestMs < 1000 {
		hbSuggestMs = 1000
	}
	prevOwner, err := p.router.upsertNode(r.Context(), info, owner)
	if err != nil {
		p.removeLocalConnIfSame(nodeID, lc)
		_ = conn.Close()
		return
	}
	if prevOwner != "" && prevOwner != owner {
		if prevPod, prevConn := parseOwner(prevOwner); prevPod != "" && prevPod != p.podID {
			p.router.publishEvict(r.Context(), prevPod, nodeID, prevConn)
		}
	}
	p.upsertPGNode(r.Context(), info)

	if err := lc.writeEnvelope(sdkws.FrameRegisterAck, regEnv.ReqID, sdkws.RegisterAckPayload{
		Accepted:            true,
		HeartbeatIntervalMs: hbSuggestMs,
		Message:             "registered",
	}); err != nil {
		p.removeLocalConnIfSame(nodeID, lc)
		if p.router.markNodeDisconnectedIfOwned(context.Background(), nodeID, owner, time.Now().UTC()) {
			p.markPGNodeOffline(context.Background(), nodeID, p.podID)
		}
		_ = conn.Close()
		return
	}

	p.serveWSConn(lc, info, owner)
}

func (p *Plugin) serveWSConn(lc *localConn, info NodeInfo, owner string) {
	defer func() {
		removed := p.removeLocalConnIfSame(lc.nodeID, lc)
		if removed && p.router != nil {
			if p.router.markNodeDisconnectedIfOwned(context.Background(), lc.nodeID, owner, time.Now().UTC()) {
				p.markPGNodeOffline(context.Background(), lc.nodeID, p.podID)
			}
		}
		_ = lc.conn.Close()
	}()

	for {
		if p.heartbeatTTL > 0 {
			_ = lc.conn.SetReadDeadline(time.Now().Add(p.heartbeatTTL))
		}
		_, raw, err := lc.conn.ReadMessage()
		if err != nil {
			return
		}
		var env sdkws.Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			continue
		}
		switch env.Type {
		case sdkws.FrameHeartbeat:
			hb, err := sdkws.DecodePayload[sdkws.HeartbeatPayload](env.Payload)
			if err != nil {
				continue
			}
			now := time.Now().UTC()
			info.LastSeenAt = now
			info.ActiveLogIDs = hb.ActiveLogIDs
			prevOwner, err := p.router.upsertNode(context.Background(), info, owner)
			if err == nil && prevOwner != "" && prevOwner != owner {
				if prevPod, prevConn := parseOwner(prevOwner); prevPod != "" && prevPod != p.podID {
					p.router.publishEvict(context.Background(), prevPod, lc.nodeID, prevConn)
				}
			}
			p.upsertPGNode(context.Background(), info)
			_ = lc.writeEnvelope(sdkws.FrameHeartbeatAck, env.ReqID, sdkws.HeartbeatAckPayload{ServerTime: now})
			p.emitHeartbeatEvent(HeartbeatEvent{
				Node:         info,
				Metrics:      hb.Metrics,
				ActiveLogIDs: hb.ActiveLogIDs,
				ReceivedAt:   now,
			})

		case sdkws.FrameDispatchAck, sdkws.FrameKillAck, sdkws.FrameBeatAck, sdkws.FrameRPCResponse:
			lc.deliverReply(env)

		case sdkws.FrameLogBatch:
			batch, err := sdkws.DecodePayload[sdkws.LogBatchPayload](env.Payload)
			if err != nil || batch.LogID <= 0 {
				continue
			}
			if p.logStore != nil {
				outcome, err := p.logStore.AppendBatch(context.Background(), batch.LogID, batch.Seq, batch.Lines)
				if err == nil && outcome.Accepted && p.router != nil {
					p.router.publishLogEvent(context.Background(), batch.LogID, plugin.LogEvent{
						Seq:   batch.Seq,
						Lines: outcome.Lines,
					})
				}
			}

		case sdkws.FrameRunResult:
			rr, err := sdkws.DecodePayload[sdkws.RunResultPayload](env.Payload)
			if err != nil || rr.LogID <= 0 {
				continue
			}
			fin := rr.FinishedAt
			if fin.IsZero() {
				fin = time.Now().UTC()
			} else {
				fin = fin.UTC()
			}
			status := "failed"
			if rr.HandleCode == 200 {
				status = "success"
			}
			if p.logStore != nil {
				_ = p.logStore.MarkEnded(context.Background(), rr.LogID, status, fin)
			}
			if p.router != nil {
				p.router.clearMissingSince(context.Background(), rr.LogID)
				errMsg := ""
				if rr.HandleCode != 200 {
					errMsg = rr.HandleMsg
				}
				p.router.publishLogEvent(context.Background(), rr.LogID, plugin.LogEvent{
					Done:   true,
					Status: status,
					Error:  errMsg,
				})
			}
			if p.svc != nil {
				_ = p.svc.ReportExecutionResult(context.Background(), plugin.ExecutionResult{
					LogID:      rr.LogID,
					HandleCode: rr.HandleCode,
					HandleMsg:  rr.HandleMsg,
					FinishedAt: fin,
				})
			}
			p.emitRunFinishedEvent(RunFinishedEvent{
				LogID:      rr.LogID,
				JobID:      rr.JobID,
				NodeID:     lc.nodeID,
				HandleCode: rr.HandleCode,
				HandleMsg:  rr.HandleMsg,
				Orphaned:   false,
				FinishedAt: fin,
			})
		}
	}
}

func (p *Plugin) removeLocalConnIfSame(nodeID string, lc *localConn) bool {
	p.connsMu.Lock()
	defer p.connsMu.Unlock()
	if p.conns[nodeID] == lc {
		delete(p.conns, nodeID)
		return true
	}
	return false
}

func (p *Plugin) upsertPGNode(ctx context.Context, info NodeInfo) {
	if p.db == nil {
		return
	}
	lbls, _ := json.Marshal(info.Labels)
	hdrs, _ := json.Marshal(info.Handlers)
	caps, _ := json.Marshal(info.Capabilities)
	_, _ = p.db.Exec(ctx, `INSERT INTO p_wsagent_nodes(node_id, app_name, pod_id, hostname, os, arch, version, labels_json, handlers_json, capabilities_json, status, last_seen_at, connected_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8::jsonb,$9::jsonb,$10::jsonb,'ONLINE',$11,$12,$11)
		ON CONFLICT (node_id) DO UPDATE
		SET app_name=EXCLUDED.app_name, pod_id=EXCLUDED.pod_id, hostname=EXCLUDED.hostname,
		    os=EXCLUDED.os, arch=EXCLUDED.arch, version=EXCLUDED.version,
		    labels_json=EXCLUDED.labels_json, handlers_json=EXCLUDED.handlers_json,
		    capabilities_json=EXCLUDED.capabilities_json, status='ONLINE',
		    last_seen_at=EXCLUDED.last_seen_at, updated_at=EXCLUDED.updated_at`,
		info.NodeID, info.AppName, info.PodID, info.Hostname, info.OS, info.Arch, info.Version,
		nonEmptyJSONStr(lbls, "{}"), nonEmptyJSONStr(hdrs, "[]"), nonEmptyJSONStr(caps, "{}"),
		info.LastSeenAt.UTC(), info.ConnectedAt.UTC(),
	)
}

func (p *Plugin) markPGNodeOffline(ctx context.Context, nodeID, podID string) {
	if p.db == nil {
		return
	}
	_, _ = p.db.Exec(ctx, `UPDATE p_wsagent_nodes SET status='OFFLINE', updated_at=now() WHERE node_id=$1 AND pod_id=$2`, nodeID, podID)
}

func (p *Plugin) checkAgentToken(r *http.Request) bool {
	if p.accessToken == "" {
		return true
	}
	tok := ""
	if h := strings.TrimSpace(r.Header.Get("Authorization")); len(h) >= 7 && strings.EqualFold(h[:6], "bearer") && (h[6] == ' ' || h[6] == '\t') {
		tok = strings.TrimSpace(h[7:])
	}
	if tok == "" {
		tok = strings.TrimSpace(r.Header.Get("X-Roundjob-Token"))
	}
	if len(tok) != len(p.accessToken) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(tok), []byte(p.accessToken)) == 1
}

func (p *Plugin) requirePrincipal(w http.ResponseWriter, r *http.Request) (*pkgauth.Principal, bool) {
	pr, ok := pkgauth.PrincipalFromContext(r.Context())
	if !ok || pr == nil {
		writeErr(w, http.StatusUnauthorized, "login required")
		return nil, false
	}
	role := strings.ToUpper(strings.TrimSpace(pr.Role))
	if role == "" || role == "PENDING" {
		writeErr(w, http.StatusForbidden, "account pending approval")
		return nil, false
	}
	return pr, true
}

func (p *Plugin) canAccessNode(ctx context.Context, pr *pkgauth.Principal, node NodeInfo, actions ...string) (bool, error) {
	if p.svc == nil {
		return false, nil
	}
	appName := node.AppName
	if appName == "" {
		appName = "*"
	}
	handlers := []string{"*"}
	for _, h := range node.Handlers {
		if h != "" && h != "*" {
			handlers = append(handlers, h)
		}
	}
	for _, act := range actions {
		for _, h := range handlers {
			ok, _, err := p.svc.Authorize(ctx, pr, pkgauth.ResourceScope{
				PluginID: PluginID,
				AppName:  appName,
				Handler:  h,
			}, act)
			if err != nil {
				return false, err
			}
			if ok {
				return true, nil
			}
		}
	}
	return false, nil
}

func (p *Plugin) handleListNodes(w http.ResponseWriter, r *http.Request) {
	pr, ok := p.requirePrincipal(w, r)
	if !ok {
		return
	}
	items, err := p.ListNodes(r.Context(), r.URL.Query().Get("app"))
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	globalRead := false
	if p.svc != nil {
		okGlobal, _, authErr := p.svc.Authorize(r.Context(), pr, pkgauth.ResourceScope{
			PluginID: PluginID, AppName: "*", Handler: "*",
		}, "job:read")
		if authErr != nil {
			writeErr(w, http.StatusInternalServerError, "permission check failed")
			return
		}
		globalRead = okGlobal
	}
	if !globalRead {
		filtered := make([]NodeInfo, 0, len(items))
		for _, item := range items {
			allowed, authErr := p.canAccessNode(r.Context(), pr, item, "job:read", "job:write", "job:trigger", "wsagent:rpc")
			if authErr != nil {
				writeErr(w, http.StatusInternalServerError, "permission check failed")
				return
			}
			if allowed {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}
	if items == nil {
		items = []NodeInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (p *Plugin) handleGetNode(w http.ResponseWriter, r *http.Request) {
	pr, ok := p.requirePrincipal(w, r)
	if !ok {
		return
	}
	nodeID := chi.URLParam(r, "nodeId")
	node, found, err := p.GetNode(r.Context(), nodeID)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if !found {
		globalRead := false
		if p.svc != nil {
			globalRead, _, _ = p.svc.Authorize(r.Context(), pr, pkgauth.ResourceScope{
				PluginID: PluginID, AppName: "*", Handler: "*",
			}, "job:read")
		}
		if !globalRead {
			writeErr(w, http.StatusForbidden, "forbidden")
			return
		}
		writeErr(w, http.StatusNotFound, "node not found or offline")
		return
	}
	allowed, authErr := p.canAccessNode(r.Context(), pr, node, "job:read", "job:write", "job:trigger", "wsagent:rpc")
	if authErr != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !allowed {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	writeJSON(w, http.StatusOK, node)
}

func (p *Plugin) handleBeatNode(w http.ResponseWriter, r *http.Request) {
	pr, ok := p.requirePrincipal(w, r)
	if !ok {
		return
	}
	nodeID := chi.URLParam(r, "nodeId")
	node, found, err := p.GetNode(r.Context(), nodeID)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if !found {
		globalTrig := false
		if p.svc != nil {
			globalTrig, _, _ = p.svc.Authorize(r.Context(), pr, pkgauth.ResourceScope{
				PluginID: PluginID, AppName: "*", Handler: "*",
			}, "job:trigger")
		}
		if !globalTrig {
			writeErr(w, http.StatusForbidden, "forbidden")
			return
		}
		writeErr(w, http.StatusNotFound, "node not found or offline")
		return
	}
	allowed, authErr := p.canAccessNode(r.Context(), pr, node, "job:trigger", "wsagent:rpc")
	if authErr != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !allowed {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	if err := p.BeatNode(r.Context(), nodeID); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "nodeId": nodeID})
}

func (p *Plugin) handleRPCNode(w http.ResponseWriter, r *http.Request) {
	pr, ok := p.requirePrincipal(w, r)
	if !ok {
		return
	}
	nodeID := chi.URLParam(r, "nodeId")
	node, found, err := p.GetNode(r.Context(), nodeID)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if !found {
		canAdmin := false
		if p.svc != nil {
			canAdmin, _, _ = p.svc.Authorize(r.Context(), pr, pkgauth.ResourceScope{
				PluginID: PluginID, AppName: "*", Handler: "*",
			}, "wsagent:rpc")
		}
		if !canAdmin {
			writeErr(w, http.StatusForbidden, "forbidden")
			return
		}
		writeErr(w, http.StatusNotFound, "node not found or offline")
		return
	}

	// Strictly scoped to ADMIN or an explicit "wsagent:rpc" grant matching node.AppName.
	allowed := false
	if p.svc != nil {
		allowed, _, err = p.svc.Authorize(r.Context(), pr, pkgauth.ResourceScope{
			PluginID: PluginID, AppName: node.AppName, Handler: "*",
		}, "wsagent:rpc")
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "permission check failed")
			return
		}
	}
	if !allowed {
		if p.svc != nil {
			_ = p.svc.AppendAudit(r.Context(), plugin.AuditEntry{
				ActorSubject: pr.CanonicalSubject(), ActorRole: pr.Role,
				Action: "wsagent.rpc", ResourceType: "wsagent_node", ResourceID: nodeID,
				PluginID: PluginID, AppName: node.AppName, Outcome: "DENIED",
			})
		}
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}

	var body struct {
		Method  string          `json:"method"`
		Payload json.RawMessage `json:"payload"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || strings.TrimSpace(body.Method) == "" {
		writeErr(w, http.StatusBadRequest, "invalid rpc request")
		return
	}
	if p.rpcTimeout > 0 {
		rc := http.NewResponseController(w)
		_ = rc.SetWriteDeadline(time.Now().Add(p.rpcTimeout + 15*time.Second))
	}
	res, err := p.SendRPC(r.Context(), nodeID, body.Method, body.Payload)
	if p.svc != nil {
		outcome := "SUCCESS"
		detail := body.Method
		if err != nil {
			outcome = "FAILED"
			detail = body.Method + ": " + err.Error()
		}
		_ = p.svc.AppendAudit(r.Context(), plugin.AuditEntry{
			ActorSubject: pr.CanonicalSubject(), ActorRole: pr.Role,
			Action: "wsagent.rpc", ResourceType: "wsagent_node", ResourceID: nodeID,
			PluginID: PluginID, AppName: node.AppName, Outcome: outcome, Detail: detail,
		})
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodeId": nodeID, "method": body.Method, "payload": res})
}

func nonEmptyJSONStr(b []byte, def string) string {
	if len(b) == 0 || string(b) == "null" {
		return def
	}
	return string(b)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
