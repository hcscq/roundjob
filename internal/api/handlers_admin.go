package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/roundjob/roundjob/internal/store"
	pkgauth "github.com/roundjob/roundjob/pkg/auth"
	"github.com/roundjob/roundjob/pkg/plugin"
	"github.com/roundjob/roundjob/pkg/schema"
)

var allConsoleActions = []string{
	"job:read", "job:write", "job:trigger",
	"wsagent:rpc",
	"k8s:read", "k8s:write",
	"grant:read", "grant:write",
	"audit:read",
	"user:read", "user:write",
}

func (s *Server) currentPrincipal(r *http.Request) (*pkgauth.Principal, bool) {
	p, ok := pkgauth.PrincipalFromContext(r.Context())
	if !ok {
		return nil, false
	}
	isActive := true
	if v, okAct := r.Context().Value(userActiveKey{}).(bool); okAct {
		isActive = v
	}
	return p, isActive
}

func (s *Server) pluginIDForExecutor(execType string) string {
	et := store.EffectiveExecutorType(execType)
	if s.executors != nil {
		return s.executors.PluginIDForType(et)
	}
	return et
}

func (s *Server) loadGrantModels(ctx context.Context, p *pkgauth.Principal) ([]pkgauth.Grant, error) {
	if p == nil {
		return nil, nil
	}
	rows, err := s.repo.ListActiveGrantsForPrincipal(ctx, p.Provider, p.Subject, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	out := make([]pkgauth.Grant, 0, len(rows))
	for _, g := range rows {
		var acts []string
		if len(g.Actions) > 0 {
			_ = json.Unmarshal(g.Actions, &acts)
		}
		pb, _ := pkgauth.ParseParamBounds(g.ParamBoundsJSON)
		out = append(out, pkgauth.Grant{
			ID:          g.ID,
			Provider:    g.Provider,
			Subject:     g.Subject,
			PluginID:    g.PluginID,
			AppPattern:  g.AppPattern,
			JobPattern:  g.JobPattern,
			Actions:     acts,
			ParamBounds: pb,
			Enabled:     g.Enabled,
			ExpiresAt:   g.ExpiresAt,
		})
	}
	return out, nil
}

func (s *Server) authorizeScope(ctx context.Context, p *pkgauth.Principal, isActive bool, scope pkgauth.ResourceScope, action string) (bool, *pkgauth.ParamBounds, error) {
	if p == nil {
		return false, nil, nil
	}
	baseAllowed, err := s.repo.HasPermission(ctx, p.Role, action)
	if err != nil {
		return false, nil, err
	}
	grants, err := s.loadGrantModels(ctx, p)
	if err != nil {
		return false, nil, err
	}
	ok, bounds := s.authorizer.Can(p, isActive, baseAllowed, grants, scope, action, time.Now().UTC())
	return ok, bounds, nil
}

func (s *Server) effectiveCapabilities(ctx context.Context, p *pkgauth.Principal, isActive bool) map[string]bool {
	if p == nil {
		return map[string]bool{}
	}
	grants, err := s.loadGrantModels(ctx, p)
	if err != nil {
		return map[string]bool{}
	}
	return s.authorizer.EffectiveCapabilities(p, isActive, func(act string) bool {
		ok, err := s.repo.HasPermission(ctx, p.Role, act)
		return err == nil && ok
	}, grants, allConsoleActions, time.Now().UTC())
}

func (s *Server) effectiveJobSchemaAndOpts(ctx context.Context, j store.Job) ([]byte, schema.ValidationOptions, *plugin.TaskDescriptor) {
	opts := schema.ValidationOptions{
		SupportsParams: true,
		SupportsDryRun: true,
	}
	execType := store.EffectiveExecutorType(j.ExecutorType)
	var matched *plugin.TaskDescriptor
	if s.plugins != nil {
		for _, p := range s.plugins.All() {
			cp, ok := p.(plugin.TaskCatalogProvider)
			if !ok {
				continue
			}
			items, err := cp.TaskCatalog(ctx)
			if err != nil {
				continue
			}
			for i := range items {
				if store.EffectiveExecutorType(items[i].ExecutorType) == execType && items[i].Handler == j.ExecutorHandler {
					desc := items[i]
					matched = &desc
					opts = schema.ValidationOptions{
						SupportsParams:    desc.Capabilities.SupportsParams,
						SupportsDryRun:    desc.Capabilities.SupportsDryRun,
						ScopeParamKey:     desc.Capabilities.ScopeParamKey,
						ScopeParamAliases: desc.Capabilities.ScopeParamAliases,
						ScopeSingleValue:  desc.Capabilities.ScopeSingleValue,
					}
					break
				}
			}
			if matched != nil {
				break
			}
		}
	}

	rawSchema := bytes.TrimSpace(j.ParamsSchema)
	if len(rawSchema) > 2 && !bytes.Equal(rawSchema, []byte("null")) {
		return rawSchema, opts, matched
	}
	if matched != nil && matched.ParamsSchema != nil {
		if b, err := json.Marshal(matched.ParamsSchema); err == nil {
			return b, opts, matched
		}
	}
	return nil, opts, matched
}

func isBoundsErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "authorized") ||
		strings.Contains(msg, "permission bounds") ||
		strings.Contains(msg, "authorization bounds")
}

func (s *Server) recordAudit(ctx context.Context, r *http.Request, p *pkgauth.Principal, entry store.AuditLog) {
	entry.OccurredAt = time.Now().UTC()
	if p != nil {
		entry.ActorSubject = p.CanonicalSubject()
		entry.ActorRole = p.Role
	} else if entry.ActorSubject == "" {
		entry.ActorSubject = "anonymous"
	}
	if r != nil {
		entry.ClientIP = r.RemoteAddr
		entry.RequestID = middleware.GetReqID(r.Context())
	}
	entry.InstanceID = s.cfg.InstanceID
	if entry.Outcome == "" {
		entry.Outcome = "SUCCESS"
	}
	if _, err := s.repo.InsertAuditLog(ctx, entry); err != nil {
		s.log.Warn("audit insert failed", "action", entry.Action, "err", err)
	}
}

func (s *Server) redactJobAuditJSON(ctx context.Context, j store.Job) json.RawMessage {
	schemaBytes, _, _ := s.effectiveJobSchemaAndOpts(ctx, j)
	cp := j
	cp.ExecutorParam = schema.MaskSensitiveParams(schemaBytes, j.ExecutorParam)
	b, _ := json.Marshal(cp)
	return b
}

type grantBody struct {
	Provider        string          `json:"provider"`
	Subject         string          `json:"subject"`
	PluginID        string          `json:"pluginId"`
	AppPattern      string          `json:"appPattern"`
	JobPattern      string          `json:"jobPattern"`
	Actions         []string        `json:"actions"`
	ParamBoundsJSON json.RawMessage `json:"paramBoundsJson"`
	Enabled         *bool           `json:"enabled"`
	ExpiresAt       *time.Time      `json:"expiresAt"`
	Note            string          `json:"note"`
}

func (s *Server) parseGrantBody(w http.ResponseWriter, r *http.Request, createdBy string) (store.UserGrant, bool) {
	var body grantBody
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return store.UserGrant{}, false
	}
	prov := strings.TrimSpace(body.Provider)
	if prov == "" {
		prov = "local"
	}
	sub := strings.TrimSpace(body.Subject)
	if sub == "" {
		writeErr(w, http.StatusBadRequest, "subject is required")
		return store.UserGrant{}, false
	}
	pid := strings.TrimSpace(body.PluginID)
	if pid == "" {
		pid = "*"
	}
	if err := pkgauth.ValidatePattern(pid); err != nil {
		writeErr(w, http.StatusBadRequest, "pluginId: "+err.Error())
		return store.UserGrant{}, false
	}
	appPat := strings.TrimSpace(body.AppPattern)
	if appPat == "" {
		appPat = "*"
	}
	if err := pkgauth.ValidatePattern(appPat); err != nil {
		writeErr(w, http.StatusBadRequest, "appPattern: "+err.Error())
		return store.UserGrant{}, false
	}
	jobPat := strings.TrimSpace(body.JobPattern)
	if jobPat == "" {
		jobPat = "*"
	}
	if err := pkgauth.ValidatePattern(jobPat); err != nil {
		writeErr(w, http.StatusBadRequest, "jobPattern: "+err.Error())
		return store.UserGrant{}, false
	}
	var actions []string
	for _, act := range body.Actions {
		a := strings.TrimSpace(act)
		if a != "" && !slices.Contains(actions, a) {
			actions = append(actions, a)
		}
	}
	if len(actions) == 0 {
		writeErr(w, http.StatusBadRequest, "at least one action is required")
		return store.UserGrant{}, false
	}
	if _, err := pkgauth.ParseParamBounds(body.ParamBoundsJSON); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return store.UserGrant{}, false
	}
	actionsJSON, _ := json.Marshal(actions)
	boundsRaw := bytes.TrimSpace(body.ParamBoundsJSON)
	if len(boundsRaw) == 0 || bytes.Equal(boundsRaw, []byte("null")) {
		boundsRaw = json.RawMessage(`{}`)
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	var exp *time.Time
	if body.ExpiresAt != nil {
		u := body.ExpiresAt.UTC()
		exp = &u
	}
	return store.UserGrant{
		Provider:        prov,
		Subject:         sub,
		PluginID:        pid,
		AppPattern:      appPat,
		JobPattern:      jobPat,
		Actions:         actionsJSON,
		ParamBoundsJSON: boundsRaw,
		Enabled:         enabled,
		ExpiresAt:       exp,
		Note:            strings.TrimSpace(body.Note),
		CreatedBy:       createdBy,
	}, true
}

func (s *Server) listGrants(w http.ResponseWriter, r *http.Request) {
	items, err := s.repo.ListGrants(r.Context(), r.URL.Query().Get("provider"), r.URL.Query().Get("subject"))
	if err != nil {
		s.mapStore(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) createGrant(w http.ResponseWriter, r *http.Request) {
	p, _ := s.currentPrincipal(r)
	actor := ""
	if p != nil {
		actor = p.CanonicalSubject()
	}
	g, ok := s.parseGrantBody(w, r, actor)
	if !ok {
		return
	}
	out, err := s.repo.CreateGrant(r.Context(), g)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	after, _ := json.Marshal(out)
	s.recordAudit(r.Context(), r, p, store.AuditLog{
		Action:       "grant.create",
		ResourceType: "grant",
		ResourceID:   strconv.FormatInt(out.ID, 10),
		PluginID:     out.PluginID,
		AfterJSON:    after,
	})
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) updateGrant(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	prev, err := s.repo.GetGrant(r.Context(), id)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	p, _ := s.currentPrincipal(r)
	g, valid := s.parseGrantBody(w, r, prev.CreatedBy)
	if !valid {
		return
	}
	g.ID = id
	out, err := s.repo.UpdateGrant(r.Context(), g)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	before, _ := json.Marshal(prev)
	after, _ := json.Marshal(out)
	s.recordAudit(r.Context(), r, p, store.AuditLog{
		Action:       "grant.update",
		ResourceType: "grant",
		ResourceID:   strconv.FormatInt(id, 10),
		PluginID:     out.PluginID,
		BeforeJSON:   before,
		AfterJSON:    after,
	})
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) deleteGrant(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	prev, err := s.repo.GetGrant(r.Context(), id)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	if err := s.repo.DeleteGrant(r.Context(), id); err != nil {
		s.mapStore(w, err)
		return
	}
	p, _ := s.currentPrincipal(r)
	before, _ := json.Marshal(prev)
	s.recordAudit(r.Context(), r, p, store.AuditLog{
		Action:       "grant.delete",
		ResourceType: "grant",
		ResourceID:   strconv.FormatInt(id, 10),
		PluginID:     prev.PluginID,
		BeforeJSON:   before,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listAuditLogs(w http.ResponseWriter, r *http.Request) {
	loc, err := s.cfg.Location()
	if err != nil || loc == nil {
		loc = time.UTC
	}
	startT, _, err := parseQueryTime(r.URL.Query().Get("startTime"), loc, false)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid startTime: "+err.Error())
		return
	}
	endT, _, err := parseQueryTime(r.URL.Query().Get("endTime"), loc, true)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid endTime: "+err.Error())
		return
	}
	if startT != nil && endT != nil && startT.After(*endT) {
		writeErr(w, http.StatusBadRequest, "startTime cannot be later than endTime")
		return
	}
	f := store.AuditFilter{
		ActorSubject: strings.TrimSpace(r.URL.Query().Get("actor")),
		Action:       strings.TrimSpace(r.URL.Query().Get("action")),
		ResourceType: strings.TrimSpace(r.URL.Query().Get("resourceType")),
		AppName:      strings.TrimSpace(r.URL.Query().Get("app")),
		Outcome:      strings.TrimSpace(r.URL.Query().Get("outcome")),
		StartTime:    startT,
		EndTime:      endT,
		Page:         queryInt(r, "page", 1),
		PageSize:     queryInt(r, "pageSize", 20),
	}
	items, total, err := s.repo.ListAuditLogs(r.Context(), f)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items, "total": total, "page": f.Page, "pageSize": f.PageSize,
	})
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	items, err := s.repo.ListUsers(r.Context())
	if err != nil {
		s.mapStore(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	prev, err := s.repo.GetUserByID(r.Context(), id)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	var body struct {
		Role     string `json:"role"`
		IsActive *bool  `json:"isActive"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	role := strings.ToUpper(strings.TrimSpace(body.Role))
	if role == "" {
		role = prev.Role
	}
	switch role {
	case "ADMIN", "OPERATOR", "VIEWER", "PENDING":
	default:
		writeErr(w, http.StatusBadRequest, "role must be ADMIN, OPERATOR, VIEWER, or PENDING")
		return
	}
	active := prev.IsActive
	if body.IsActive != nil {
		active = *body.IsActive
	}
	if prev.Role == "ADMIN" && prev.IsActive && (role != "ADMIN" || !active) {
		users, err := s.repo.ListUsers(r.Context())
		if err != nil {
			s.mapStore(w, err)
			return
		}
		activeAdmins := 0
		for _, u := range users {
			if u.Role == "ADMIN" && u.IsActive {
				activeAdmins++
			}
		}
		if activeAdmins <= 1 {
			writeErr(w, http.StatusBadRequest, "cannot demote or disable the last active ADMIN")
			return
		}
	}
	out, err := s.repo.UpdateUserRoleAndStatus(r.Context(), id, role, active)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	p, _ := s.currentPrincipal(r)
	before, _ := json.Marshal(prev)
	after, _ := json.Marshal(out)
	s.recordAudit(r.Context(), r, p, store.AuditLog{
		Action:       "user.update",
		ResourceType: "user",
		ResourceID:   strconv.FormatInt(id, 10),
		BeforeJSON:   before,
		AfterJSON:    after,
	})
	writeJSON(w, http.StatusOK, out)
}
