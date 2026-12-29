package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/roundjob/roundjob/internal/cronexpr"
	"github.com/roundjob/roundjob/internal/job"
	"github.com/roundjob/roundjob/internal/metrics"
	"github.com/roundjob/roundjob/internal/redisstate"
	"github.com/roundjob/roundjob/internal/scheduler"
	"github.com/roundjob/roundjob/internal/store"
	"github.com/roundjob/roundjob/internal/version"
	pkgauth "github.com/roundjob/roundjob/pkg/auth"
	"github.com/roundjob/roundjob/pkg/plugin"
	"github.com/roundjob/roundjob/pkg/schema"
)

type loginHandler interface {
	LoginHandler(w http.ResponseWriter, r *http.Request)
}

func (s *Server) authProviders(w http.ResponseWriter, _ *http.Request) {
	var providers []pkgauth.ProviderMeta
	if s.authProvider != nil {
		providers = append(providers, s.authProvider.Meta())
	} else {
		providers = append(providers, pkgauth.ProviderMeta{
			ID:          "local",
			Type:        "password",
			DisplayName: "Local Account",
			LoginPath:   "/api/login",
			LogoutPath:  "/api/logout",
			UsesCookie:  false,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": providers})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if s.authProvider != nil {
		if lh, ok := s.authProvider.(loginHandler); ok {
			lh.LoginHandler(w, r)
			return
		}
		writeErr(w, http.StatusNotFound, "password login is disabled")
		return
	}
	if s.authn == nil {
		writeErr(w, http.StatusNotFound, "password login is disabled")
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	token, exp, role, err := s.authn.Login(r.Context(), body.Username, body.Password)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token": token, "username": body.Username, "role": role, "expiresAt": exp,
	})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if s.authProvider != nil {
		if err := s.authProvider.Logout(w, r); err != nil {
			writeErr(w, http.StatusInternalServerError, "logout failed")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	if p, ok := pkgauth.PrincipalFromContext(r.Context()); ok {
		_, isActive := s.currentPrincipal(r)
		caps := s.effectiveCapabilities(r.Context(), p, isActive)
		writeJSON(w, http.StatusOK, map[string]any{
			"sub":          p.Subject,
			"subject":      p.Subject,
			"username":     p.Username,
			"displayName":  p.DisplayName,
			"role":         p.Role,
			"provider":     p.Provider,
			"isActive":     isActive,
			"capabilities": caps,
			"exp":          p.ExpiresAt.Unix(),
			"expiresAt":    p.ExpiresAt,
		})
		return
	}
	c, _ := userFrom(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"sub":       c.Sub,
		"subject":   c.Sub,
		"username":  c.Sub,
		"role":      c.Role,
		"provider":  "local",
		"exp":       c.Exp,
		"expiresAt": time.Unix(c.Exp, 0).UTC(),
	})
}

func (s *Server) pluginsManifest(w http.ResponseWriter, r *http.Request) {
	type pluginEntry struct {
		ID          string             `json:"id"`
		Name        string             `json:"name"`
		Version     string             `json:"version"`
		Description string             `json:"description"`
		UI          *plugin.UIManifest `json:"ui,omitempty"`
	}
	var pluginEntries []pluginEntry
	catalog := []plugin.TaskDescriptor{}
	if s.plugins != nil {
		for _, p := range s.plugins.All() {
			pe := pluginEntry{
				ID:          p.ID(),
				Name:        p.Name(),
				Version:     p.Version(),
				Description: p.Description(),
			}
			if up, ok := p.(plugin.UIProvider); ok {
				ui := up.UIManifest()
				pe.UI = &ui
			}
			pluginEntries = append(pluginEntries, pe)
			if cp, ok := p.(plugin.TaskCatalogProvider); ok {
				if items, err := cp.TaskCatalog(r.Context()); err == nil {
					catalog = append(catalog, items...)
				} else {
					s.log.Warn("plugin task catalog", "plugin", p.ID(), "err", err)
				}
			}
		}
	}
	executors := []plugin.ExecutorInfo{}
	if s.executors != nil {
		executors = s.executors.List()
	}
	var authMeta *pkgauth.ProviderMeta
	if s.authProvider != nil {
		m := s.authProvider.Meta()
		authMeta = &m
	}
	principal, isActive := s.currentPrincipal(r)
	caps := s.effectiveCapabilities(r.Context(), principal, isActive)
	writeJSON(w, http.StatusOK, map[string]any{
		"version":      version.Version,
		"auth":         authMeta,
		"plugins":      pluginEntries,
		"executors":    executors,
		"catalog":      catalog,
		"principal":    principal,
		"capabilities": caps,
	})
}

func (s *Server) system(w http.ResponseWriter, r *http.Request) {
	loc, _ := s.cfg.Location()
	writeJSON(w, http.StatusOK, map[string]any{
		"version":             version.Version,
		"instanceId":          s.cfg.InstanceID,
		"env":                 s.cfg.Env,
		"timezone":            loc.String(),
		"xxlPrefix":           s.cfg.XXLPrefix,
		"triggerPath":         s.cfg.TriggerPath,
		"registryTTLSeconds":  int(s.cfg.RegistryTTL / time.Second),
		"lockTTLSeconds":      int(s.cfg.TriggerLockTTL / time.Second),
		"k8sEnabled":          s.cfg.K8sEnabled,
		"accessTokenRequired": s.cfg.AccessToken != "",
	})
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	st, err := s.repo.Stats(r.Context(), time.Now().Add(-24*time.Hour))
	if err != nil {
		s.mapStore(w, err)
		return
	}
	var n int
	switch {
	case s.state != nil:
		n, err = s.state.CountInstances(r.Context())
	case s.redis != nil:
		n, err = redisstate.New(s.redis, s.cfg.RegistryTTL).CountInstances(r.Context())
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, "registry unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"apps": st.Apps, "jobs": st.Jobs, "enabledJobs": st.EnabledJobs,
		"registryInstances": n,
		"triggers24h":       st.Triggers24h,
		"failures24h":       st.Failures24h,
		"lockConflicts":     metrics.CounterValue(s.metrics.LockConflicts),
		"triggerFailures":   metrics.CounterValue(s.metrics.TriggerFailures),
		"instanceId":        s.cfg.InstanceID,
		"version":           version.Version,
	})
}

func (s *Server) cronNext(w http.ResponseWriter, r *http.Request) {
	expr, err := cronexpr.Parse(r.URL.Query().Get("expr"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	n := queryInt(r, "n", 5)
	if n < 1 {
		n = 1
	}
	if n > 8 {
		n = 8
	}
	loc, err := s.cfg.Location()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "timezone")
		return
	}
	times := expr.Next(time.Now().In(loc), n)
	out := make([]string, len(times))
	for i, ts := range times {
		out[i] = ts.Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, map[string]any{"next": out})
}

func (s *Server) listApps(w http.ResponseWriter, r *http.Request) {
	p, isActive := s.currentPrincipal(r)
	items, err := s.repo.ListApps(r.Context())
	if err != nil {
		s.mapStore(w, err)
		return
	}
	baseRead, err := s.repo.HasPermission(r.Context(), p.Role, "job:read")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !baseRead {
		grants, err := s.loadGrantModels(r.Context(), p)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "permission check failed")
			return
		}
		var filtered []store.App
		now := time.Now().UTC()
		for _, a := range items {
			pid := s.pluginIDForExecutor(a.ExecutorType)
			scope := pkgauth.ResourceScope{PluginID: pid, AppName: a.AppName, Handler: "*"}
			if s.appVisibleByGrants(p, isActive, grants, scope, now) {
				filtered = append(filtered, a)
			}
		}
		if len(filtered) == 0 {
			if ok, _, _ := s.authorizeScope(r.Context(), p, isActive, pkgauth.ResourceScope{PluginID: "*", AppName: "*", Handler: "*"}, "job:read"); !ok {
				items = filtered
			}
		} else {
			items = filtered
		}
	}
	if items == nil {
		items = []store.App{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) appVisibleByGrants(p *pkgauth.Principal, isActive bool, grants []pkgauth.Grant, scope pkgauth.ResourceScope, now time.Time) bool {
	for _, act := range []string{"job:read", "job:write", "job:trigger"} {
		if ok, _ := s.authorizer.Can(p, isActive, false, grants, scope, act, now); ok {
			return true
		}
	}
	// Also reveal apps when user holds a narrow handler-scoped grant within that app.
	for _, g := range grants {
		if !g.Enabled {
			continue
		}
		if g.ExpiresAt != nil && !g.ExpiresAt.UTC().After(now) {
			continue
		}
		gProv := strings.TrimSpace(g.Provider)
		if gProv == "" {
			gProv = "local"
		}
		if !strings.EqualFold(gProv, p.Provider) || g.Subject != p.Subject {
			continue
		}
		if pkgauth.MatchSegmentPattern(g.PluginID, scope.PluginID) && pkgauth.MatchSegmentPattern(g.AppPattern, scope.AppName) {
			return true
		}
	}
	return false
}

func (s *Server) getApp(w http.ResponseWriter, r *http.Request) {
	a, err := s.repo.GetApp(r.Context(), chi.URLParam(r, "name"))
	if err != nil {
		s.mapStore(w, err)
		return
	}
	p, isActive := s.currentPrincipal(r)
	pid := s.pluginIDForExecutor(a.ExecutorType)
	ok, _, err := s.authorizeScope(r.Context(), p, isActive, pkgauth.ResourceScope{PluginID: pid, AppName: a.AppName, Handler: "*"}, "job:read")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !ok {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	writeJSON(w, http.StatusOK, a)
}

func (s *Server) createApp(w http.ResponseWriter, r *http.Request) {
	var a store.App
	if err := readJSON(r, &a); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := job.NormalizeApp(&a); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.executors != nil {
		if _, exists := s.executors.Get(a.ExecutorType); !exists {
			writeErr(w, http.StatusBadRequest, "unsupported executorType: "+a.ExecutorType)
			return
		}
	}
	p, isActive := s.currentPrincipal(r)
	pid := s.pluginIDForExecutor(a.ExecutorType)
	allowed, _, err := s.authorizeScope(r.Context(), p, isActive, pkgauth.ResourceScope{PluginID: pid, AppName: a.AppName, Handler: "*"}, "job:write")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !allowed {
		s.recordAudit(r.Context(), r, p, store.AuditLog{
			Action: "app.create", ResourceType: "app", ResourceID: a.AppName, PluginID: pid, AppName: a.AppName, Outcome: "DENIED",
		})
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	out, err := s.repo.CreateApp(r.Context(), a)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	after, _ := json.Marshal(out)
	s.recordAudit(r.Context(), r, p, store.AuditLog{
		Action: "app.create", ResourceType: "app", ResourceID: out.AppName, PluginID: pid, AppName: out.AppName, AfterJSON: after,
	})
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) updateApp(w http.ResponseWriter, r *http.Request) {
	var a store.App
	if err := readJSON(r, &a); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	a.AppName = chi.URLParam(r, "name")
	if err := job.NormalizeApp(&a); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.executors != nil {
		if _, exists := s.executors.Get(a.ExecutorType); !exists {
			writeErr(w, http.StatusBadRequest, "unsupported executorType: "+a.ExecutorType)
			return
		}
	}
	prev, err := s.repo.GetApp(r.Context(), a.AppName)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	p, isActive := s.currentPrincipal(r)
	pid := s.pluginIDForExecutor(a.ExecutorType)
	allowed, _, err := s.authorizeScope(r.Context(), p, isActive, pkgauth.ResourceScope{PluginID: pid, AppName: a.AppName, Handler: "*"}, "job:write")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !allowed {
		s.recordAudit(r.Context(), r, p, store.AuditLog{
			Action: "app.update", ResourceType: "app", ResourceID: a.AppName, PluginID: pid, AppName: a.AppName, Outcome: "DENIED",
		})
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	out, err := s.repo.UpdateApp(r.Context(), a)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	before, _ := json.Marshal(prev)
	after, _ := json.Marshal(out)
	s.recordAudit(r.Context(), r, p, store.AuditLog{
		Action: "app.update", ResourceType: "app", ResourceID: out.AppName, PluginID: pid, AppName: out.AppName, BeforeJSON: before, AfterJSON: after,
	})
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) deleteApp(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	prev, err := s.repo.GetApp(r.Context(), name)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	p, isActive := s.currentPrincipal(r)
	pid := s.pluginIDForExecutor(prev.ExecutorType)
	allowed, _, err := s.authorizeScope(r.Context(), p, isActive, pkgauth.ResourceScope{PluginID: pid, AppName: name, Handler: "*"}, "job:write")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !allowed {
		s.recordAudit(r.Context(), r, p, store.AuditLog{
			Action: "app.delete", ResourceType: "app", ResourceID: name, PluginID: pid, AppName: name, Outcome: "DENIED",
		})
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	if err := s.repo.DeleteApp(r.Context(), name); err != nil {
		s.mapStore(w, err)
		return
	}
	before, _ := json.Marshal(prev)
	s.recordAudit(r.Context(), r, p, store.AuditLog{
		Action: "app.delete", ResourceType: "app", ResourceID: name, PluginID: pid, AppName: name, BeforeJSON: before,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) instances(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	app, err := s.repo.GetApp(r.Context(), name)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	p, isActive := s.currentPrincipal(r)
	pid := s.pluginIDForExecutor(app.ExecutorType)
	allowed, _, err := s.authorizeScope(r.Context(), p, isActive, pkgauth.ResourceScope{PluginID: pid, AppName: app.AppName, Handler: "*"}, "job:read")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !allowed {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	if s.sched != nil && s.executors != nil {
		items, err := s.sched.ResolveTargets(r.Context(), app)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		if items == nil {
			items = []plugin.TargetInstance{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	if app.AddressType == job.AddressManual {
		addrs := job.ManualAddresses(app.AddressList)
		items := make([]redisstate.Instance, 0, len(addrs))
		for _, addr := range addrs {
			items = append(items, redisstate.Instance{Address: addr, TTLSeconds: -1, Static: true})
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	if s.state == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []redisstate.Instance{}})
		return
	}
	items, err := s.state.List(r.Context(), name)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "registry unavailable")
		return
	}
	if items == nil {
		items = []redisstate.Instance{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) listJobs(w http.ResponseWriter, r *http.Request) {
	page, size := normalizeAPIPage(queryInt(r, "page", 1), queryInt(r, "pageSize", 20))
	appFilter := r.URL.Query().Get("app")
	p, isActive := s.currentPrincipal(r)
	baseRead, err := s.repo.HasPermission(r.Context(), p.Role, "job:read")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !baseRead {
		grants, err := s.loadGrantModels(r.Context(), p)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "permission check failed")
			return
		}
		now := time.Now().UTC()
		const batchSize = 100
		var matched []store.Job
		for batchPage := 1; ; batchPage++ {
			batch, repoTotal, err := s.repo.ListJobs(r.Context(), appFilter, batchPage, batchSize)
			if err != nil {
				s.mapStore(w, err)
				return
			}
			for _, j := range batch {
				scope := pkgauth.ResourceScope{
					PluginID: s.pluginIDForExecutor(j.ExecutorType),
					AppName:  j.AppName,
					Handler:  j.ExecutorHandler,
					JobID:    j.ID,
				}
				for _, act := range []string{"job:read", "job:write", "job:trigger"} {
					if ok, _ := s.authorizer.Can(p, isActive, false, grants, scope, act, now); ok {
						matched = append(matched, j)
						break
					}
				}
			}
			if len(batch) < batchSize || batchPage*batchSize >= repoTotal {
				break
			}
		}
		paged, total := slicePage(matched, page, size)
		writeJSON(w, http.StatusOK, map[string]any{"items": paged, "total": total, "page": page, "pageSize": size})
		return
	}
	items, total, err := s.repo.ListJobs(r.Context(), appFilter, page, size)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "page": page, "pageSize": size})
}

func (s *Server) getJob(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	j, err := s.repo.GetJob(r.Context(), id)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	p, isActive := s.currentPrincipal(r)
	allowed, _, err := s.authorizeScope(r.Context(), p, isActive, pkgauth.ResourceScope{
		PluginID: s.pluginIDForExecutor(j.ExecutorType),
		AppName:  j.AppName,
		Handler:  j.ExecutorHandler,
		JobID:    j.ID,
	}, "job:read")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !allowed {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (s *Server) triggerSpec(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	j, err := s.repo.GetJob(r.Context(), id)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	p, isActive := s.currentPrincipal(r)
	scope := pkgauth.ResourceScope{
		PluginID: s.pluginIDForExecutor(j.ExecutorType),
		AppName:  j.AppName,
		Handler:  j.ExecutorHandler,
		JobID:    j.ID,
	}
	canRead, _, err := s.authorizeScope(r.Context(), p, isActive, scope, "job:read")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	canTrig, bounds, err := s.authorizeScope(r.Context(), p, isActive, scope, "job:trigger")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !canRead && !canTrig {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	schemaBytes, opts, desc := s.effectiveJobSchemaAndOpts(r.Context(), j)
	ps, _ := schema.ParseParamSchema(schemaBytes)
	pol, _ := schema.ParseJobPolicy(j.PolicyJSON)

	var caps any = opts
	if desc != nil {
		caps = desc.Capabilities
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"jobId":           j.ID,
		"appName":         j.AppName,
		"executorType":    store.EffectiveExecutorType(j.ExecutorType),
		"executorHandler": j.ExecutorHandler,
		"defaultParam":    j.ExecutorParam,
		"paramsSchema":    ps,
		"jsonSchema":      ps.ToJSONSchema(),
		"policy":          pol,
		"capabilities":    caps,
		"canTrigger":      canTrig,
		"paramBounds":     bounds,
	})
}

func (s *Server) createJob(w http.ResponseWriter, r *http.Request) {
	var j store.Job
	if err := readJSON(r, &j); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := job.NormalizeJob(&j); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	requestedExecType := strings.TrimSpace(j.ExecutorType)
	app, err := s.repo.GetApp(r.Context(), j.AppName)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	appExecType := store.EffectiveExecutorType(app.ExecutorType)
	if j.ExecutorType == "" {
		j.ExecutorType = appExecType
	}
	if s.executors != nil {
		if _, exists := s.executors.Get(j.ExecutorType); !exists {
			writeErr(w, http.StatusBadRequest, "unsupported executorType: "+j.ExecutorType)
			return
		}
	}
	if _, err := schema.ParseParamSchema(j.ParamsSchema); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := schema.ParseJobPolicy(j.PolicyJSON); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(bytes.TrimSpace(j.ParamsSchema)) == 0 {
		j.ParamsSchema = json.RawMessage(`{}`)
	}
	if len(bytes.TrimSpace(j.PolicyJSON)) == 0 {
		j.PolicyJSON = json.RawMessage(`{}`)
	}

	p, isActive := s.currentPrincipal(r)
	pid := s.pluginIDForExecutor(j.ExecutorType)
	allowed, bounds, err := s.authorizeScope(r.Context(), p, isActive, pkgauth.ResourceScope{
		PluginID: pid, AppName: j.AppName, Handler: j.ExecutorHandler,
	}, "job:write")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !allowed {
		s.recordAudit(r.Context(), r, p, store.AuditLog{
			Action: "job.create", ResourceType: "job", PluginID: pid, AppName: j.AppName, Outcome: "DENIED",
		})
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	if bounds != nil && !bounds.IsEmpty() {
		if isNonEmptyJSONObject(j.ParamsSchema) || isNonEmptyJSONObject(j.PolicyJSON) || (requestedExecType != "" && requestedExecType != appExecType) {
			s.recordAudit(r.Context(), r, p, store.AuditLog{
				Action: "job.create", ResourceType: "job", PluginID: pid, AppName: j.AppName, Outcome: "DENIED",
				Detail: "bounded job:write permission cannot configure paramsSchema, policyJson, or executorType",
			})
			writeErr(w, http.StatusForbidden, "bounded job:write permission cannot modify paramsSchema, policyJson, or executorType")
			return
		}
	}

	if bounds != nil || strings.TrimSpace(j.ExecutorParam) != "" {
		schemaBytes, valOpts, _ := s.effectiveJobSchemaAndOpts(r.Context(), j)
		effParam, _, err := schema.ValidateParams(schemaBytes, valOpts, j.ExecutorParam, nil, bounds)
		if err != nil {
			s.recordAudit(r.Context(), r, p, store.AuditLog{
				Action: "job.create", ResourceType: "job", PluginID: pid, AppName: j.AppName, Outcome: "DENIED", Detail: err.Error(),
			})
			if isBoundsErr(err) {
				writeErr(w, http.StatusForbidden, err.Error())
			} else {
				writeErr(w, http.StatusBadRequest, err.Error())
			}
			return
		}
		j.ExecutorParam = effParam
	}

	out, err := s.repo.CreateJob(r.Context(), j)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	s.recordAudit(r.Context(), r, p, store.AuditLog{
		Action: "job.create", ResourceType: "job", ResourceID: strconv.FormatInt(out.ID, 10),
		PluginID: pid, AppName: out.AppName, AfterJSON: s.redactJobAuditJSON(r.Context(), out),
	})
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) updateJob(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	prev, err := s.repo.GetJob(r.Context(), id)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	var j store.Job
	if err := readJSON(r, &j); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	j.ID = id
	if err := job.NormalizeJob(&j); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	app, err := s.repo.GetApp(r.Context(), j.AppName)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	if j.ExecutorType == "" {
		j.ExecutorType = store.EffectiveExecutorType(app.ExecutorType)
	}
	if s.executors != nil {
		if _, exists := s.executors.Get(j.ExecutorType); !exists {
			writeErr(w, http.StatusBadRequest, "unsupported executorType: "+j.ExecutorType)
			return
		}
	}
	if _, err := schema.ParseParamSchema(j.ParamsSchema); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := schema.ParseJobPolicy(j.PolicyJSON); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(bytes.TrimSpace(j.ParamsSchema)) == 0 {
		j.ParamsSchema = json.RawMessage(`{}`)
	}
	if len(bytes.TrimSpace(j.PolicyJSON)) == 0 {
		j.PolicyJSON = json.RawMessage(`{}`)
	}

	p, isActive := s.currentPrincipal(r)
	prevPid := s.pluginIDForExecutor(prev.ExecutorType)
	prevOK, prevBounds, err := s.authorizeScope(r.Context(), p, isActive, pkgauth.ResourceScope{
		PluginID: prevPid, AppName: prev.AppName, Handler: prev.ExecutorHandler, JobID: prev.ID,
	}, "job:write")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	pid := s.pluginIDForExecutor(j.ExecutorType)
	nextOK, bounds, err := s.authorizeScope(r.Context(), p, isActive, pkgauth.ResourceScope{
		PluginID: pid, AppName: j.AppName, Handler: j.ExecutorHandler, JobID: id,
	}, "job:write")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !prevOK || !nextOK {
		s.recordAudit(r.Context(), r, p, store.AuditLog{
			Action: "job.update", ResourceType: "job", ResourceID: strconv.FormatInt(id, 10),
			PluginID: pid, AppName: j.AppName, Outcome: "DENIED",
		})
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	effBounds := pkgauth.IntersectBounds(prevBounds, bounds)
	if effBounds != nil && !effBounds.IsEmpty() {
		if !canonicalJSONEqual(prev.ParamsSchema, j.ParamsSchema) ||
			!canonicalJSONEqual(prev.PolicyJSON, j.PolicyJSON) ||
			store.EffectiveExecutorType(prev.ExecutorType) != store.EffectiveExecutorType(j.ExecutorType) ||
			prev.ExecutorHandler != j.ExecutorHandler ||
			prev.AppName != j.AppName {
			s.recordAudit(r.Context(), r, p, store.AuditLog{
				Action: "job.update", ResourceType: "job", ResourceID: strconv.FormatInt(id, 10),
				PluginID: pid, AppName: prev.AppName, Outcome: "DENIED",
				Detail: "bounded job:write permission cannot alter paramsSchema, policyJson, executorType, executorHandler, or appName",
			})
			writeErr(w, http.StatusForbidden, "bounded job:write permission cannot modify paramsSchema, policyJson, executorType, executorHandler, or appName")
			return
		}
	}

	if effBounds != nil || strings.TrimSpace(j.ExecutorParam) != "" {
		schemaBytes, valOpts, _ := s.effectiveJobSchemaAndOpts(r.Context(), j)
		effParam, _, err := schema.ValidateParams(schemaBytes, valOpts, j.ExecutorParam, nil, effBounds)
		if err != nil {
			s.recordAudit(r.Context(), r, p, store.AuditLog{
				Action: "job.update", ResourceType: "job", ResourceID: strconv.FormatInt(id, 10),
				PluginID: pid, AppName: j.AppName, Outcome: "DENIED", Detail: err.Error(),
			})
			if isBoundsErr(err) {
				writeErr(w, http.StatusForbidden, err.Error())
			} else {
				writeErr(w, http.StatusBadRequest, err.Error())
			}
			return
		}
		j.ExecutorParam = effParam
	}

	out, err := s.repo.UpdateJob(r.Context(), j)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	s.recordAudit(r.Context(), r, p, store.AuditLog{
		Action: "job.update", ResourceType: "job", ResourceID: strconv.FormatInt(id, 10),
		PluginID: pid, AppName: out.AppName, BeforeJSON: s.redactJobAuditJSON(r.Context(), prev), AfterJSON: s.redactJobAuditJSON(r.Context(), out),
	})
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) deleteJob(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	prev, err := s.repo.GetJob(r.Context(), id)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	p, isActive := s.currentPrincipal(r)
	pid := s.pluginIDForExecutor(prev.ExecutorType)
	allowed, _, err := s.authorizeScope(r.Context(), p, isActive, pkgauth.ResourceScope{
		PluginID: pid, AppName: prev.AppName, Handler: prev.ExecutorHandler, JobID: prev.ID,
	}, "job:write")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !allowed {
		s.recordAudit(r.Context(), r, p, store.AuditLog{
			Action: "job.delete", ResourceType: "job", ResourceID: strconv.FormatInt(id, 10),
			PluginID: pid, AppName: prev.AppName, Outcome: "DENIED",
		})
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	if err := s.repo.DeleteJob(r.Context(), id); err != nil {
		s.mapStore(w, err)
		return
	}
	s.recordAudit(r.Context(), r, p, store.AuditLog{
		Action: "job.delete", ResourceType: "job", ResourceID: strconv.FormatInt(id, 10),
		PluginID: pid, AppName: prev.AppName, BeforeJSON: s.redactJobAuditJSON(r.Context(), prev),
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) enableJob(enabled bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		prev, err := s.repo.GetJob(r.Context(), id)
		if err != nil {
			s.mapStore(w, err)
			return
		}
		p, isActive := s.currentPrincipal(r)
		pid := s.pluginIDForExecutor(prev.ExecutorType)
		actionName := "job.disable"
		if enabled {
			actionName = "job.enable"
		}
		allowed, _, err := s.authorizeScope(r.Context(), p, isActive, pkgauth.ResourceScope{
			PluginID: pid, AppName: prev.AppName, Handler: prev.ExecutorHandler, JobID: prev.ID,
		}, "job:write")
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "permission check failed")
			return
		}
		if !allowed {
			s.recordAudit(r.Context(), r, p, store.AuditLog{
				Action: actionName, ResourceType: "job", ResourceID: strconv.FormatInt(id, 10),
				PluginID: pid, AppName: prev.AppName, Outcome: "DENIED",
			})
			writeErr(w, http.StatusForbidden, "forbidden")
			return
		}
		if err := s.repo.SetJobEnabled(r.Context(), id, enabled); err != nil {
			s.mapStore(w, err)
			return
		}
		j, err := s.repo.GetJob(r.Context(), id)
		if err != nil {
			s.mapStore(w, err)
			return
		}
		s.recordAudit(r.Context(), r, p, store.AuditLog{
			Action: actionName, ResourceType: "job", ResourceID: strconv.FormatInt(id, 10),
			PluginID: pid, AppName: j.AppName, BeforeJSON: s.redactJobAuditJSON(r.Context(), prev), AfterJSON: s.redactJobAuditJSON(r.Context(), j),
		})
		writeJSON(w, http.StatusOK, j)
	}
}

func (s *Server) triggerJob(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		ExecutorParam *string `json:"executorParam"`
	}
	if err := readJSONOptional(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	j, err := s.repo.GetJob(r.Context(), id)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	p, isActive := s.currentPrincipal(r)
	pid := s.pluginIDForExecutor(j.ExecutorType)
	allowed, bounds, err := s.authorizeScope(r.Context(), p, isActive, pkgauth.ResourceScope{
		PluginID: pid, AppName: j.AppName, Handler: j.ExecutorHandler, JobID: j.ID,
	}, "job:trigger")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !allowed {
		s.recordAudit(r.Context(), r, p, store.AuditLog{
			Action: "job.trigger", ResourceType: "job", ResourceID: strconv.FormatInt(id, 10),
			PluginID: pid, AppName: j.AppName, Outcome: "DENIED",
		})
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}

	schemaBytes, valOpts, _ := s.effectiveJobSchemaAndOpts(r.Context(), j)
	effParam, _, err := schema.ValidateParams(schemaBytes, valOpts, j.ExecutorParam, body.ExecutorParam, bounds)
	if err != nil {
		s.recordAudit(r.Context(), r, p, store.AuditLog{
			Action: "job.trigger", ResourceType: "job", ResourceID: strconv.FormatInt(id, 10),
			PluginID: pid, AppName: j.AppName, Outcome: "DENIED", Detail: err.Error(),
		})
		if isBoundsErr(err) {
			writeErr(w, http.StatusForbidden, err.Error())
		} else {
			writeErr(w, http.StatusBadRequest, err.Error())
		}
		return
	}

	actor := "manual"
	if p != nil {
		actor = p.CanonicalSubject()
	}
	res, err := s.sched.TriggerWithActor(r.Context(), id, &effParam, actor)
	if err != nil {
		if errors.Is(err, plugin.ErrForbidden) {
			s.recordAudit(r.Context(), r, p, store.AuditLog{
				Action: "job.trigger", ResourceType: "job", ResourceID: strconv.FormatInt(id, 10),
				PluginID: pid, AppName: j.AppName, Outcome: "DENIED", Detail: err.Error(),
			})
			writeErr(w, http.StatusForbidden, err.Error())
			return
		}
		s.mapStore(w, err)
		return
	}
	maskedParam := schema.MaskSensitiveParams(schemaBytes, effParam)
	after, _ := json.Marshal(map[string]any{"logId": res.Log.ID, "param": maskedParam, "skipped": res.Skipped, "reason": res.Reason})
	outcome := "SUCCESS"
	if res.Skipped {
		outcome = "SKIPPED"
	}
	s.recordAudit(r.Context(), r, p, store.AuditLog{
		Action: "job.trigger", ResourceType: "job", ResourceID: strconv.FormatInt(id, 10),
		PluginID: pid, AppName: j.AppName, Outcome: outcome, AfterJSON: after, Detail: res.Reason,
	})
	if res.Skipped {
		writeErr(w, http.StatusConflict, "fire slot already taken ("+res.Reason+")")
		return
	}
	writeJSON(w, http.StatusOK, res.Log)
}

func (s *Server) listLogs(w http.ResponseWriter, r *http.Request) {
	page, size := normalizeAPIPage(queryInt(r, "page", 1), queryInt(r, "pageSize", 20))
	f := store.LogFilter{
		JobID:    int64(queryInt(r, "jobId", 0)),
		AppName:  r.URL.Query().Get("app"),
		Page:     page,
		PageSize: size,
	}
	if v := r.URL.Query().Get("triggerCode"); v != "" {
		n := queryInt(r, "triggerCode", 0)
		f.TriggerCode = &n
	}
	if v := r.URL.Query().Get("handleCode"); v != "" {
		n := queryInt(r, "handleCode", 0)
		f.HandleCode = &n
	}
	if status := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status"))); status != "" {
		switch status {
		case "running", "success", "failed":
			f.Status = status
		default:
			writeErr(w, http.StatusBadRequest, "invalid status (expected running, success, or failed)")
			return
		}
	}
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
	f.StartTime = startT
	f.EndTime = endT
	p, isActive := s.currentPrincipal(r)
	baseRead, err := s.repo.HasPermission(r.Context(), p.Role, "job:read")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !baseRead {
		grants, err := s.loadGrantModels(r.Context(), p)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "permission check failed")
			return
		}
		now := time.Now().UTC()
		const batchSize = 100
		const maxBatchPages = 100
		var matched []store.JobLog
		for batchPage := 1; batchPage <= maxBatchPages; batchPage++ {
			bf := f
			bf.Page = batchPage
			bf.PageSize = batchSize
			batch, repoTotal, err := s.repo.ListLogs(r.Context(), bf)
			if err != nil {
				s.mapStore(w, err)
				return
			}
			for _, l := range batch {
				scope := pkgauth.ResourceScope{
					PluginID: s.pluginIDForExecutor(l.ExecutorType),
					AppName:  l.AppName,
					Handler:  l.ExecutorHandler,
					JobID:    l.JobID,
				}
				for _, act := range []string{"job:read", "job:trigger"} {
					if ok, _ := s.authorizer.Can(p, isActive, false, grants, scope, act, now); ok {
						matched = append(matched, l)
						break
					}
				}
			}
			if len(batch) < batchSize || batchPage*batchSize >= repoTotal {
				break
			}
		}
		paged, total := slicePage(matched, page, size)
		writeJSON(w, http.StatusOK, map[string]any{"items": paged, "total": total, "page": page, "pageSize": size})
		return
	}
	items, total, err := s.repo.ListLogs(r.Context(), f)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "page": page, "pageSize": size})
}

func (s *Server) getLog(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	l, err := s.repo.GetLog(r.Context(), id)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	p, isActive := s.currentPrincipal(r)
	allowed, _, err := s.authorizeScope(r.Context(), p, isActive, pkgauth.ResourceScope{
		PluginID: s.pluginIDForExecutor(l.ExecutorType),
		AppName:  l.AppName,
		Handler:  l.ExecutorHandler,
		JobID:    l.JobID,
	}, "job:read")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !allowed {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	writeJSON(w, http.StatusOK, l)
}

func (s *Server) executorLog(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	l, err := s.repo.GetLog(r.Context(), id)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	p, isActive := s.currentPrincipal(r)
	allowed, _, err := s.authorizeScope(r.Context(), p, isActive, pkgauth.ResourceScope{
		PluginID: s.pluginIDForExecutor(l.ExecutorType),
		AppName:  l.AppName,
		Handler:  l.ExecutorHandler,
		JobID:    l.JobID,
	}, "job:read")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !allowed {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	from := queryInt(r, "fromLineNum", 1)
	result, err := s.sched.FetchLog(r.Context(), id, from)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			s.mapStore(w, err)
		case errors.Is(err, plugin.ErrForbidden):
			writeErr(w, http.StatusForbidden, err.Error())
		default:
			writeErr(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) streamLog(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	l, err := s.repo.GetLog(r.Context(), id)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	p, isActive := s.currentPrincipal(r)
	allowed, _, err := s.authorizeScope(r.Context(), p, isActive, pkgauth.ResourceScope{
		PluginID: s.pluginIDForExecutor(l.ExecutorType),
		AppName:  l.AppName,
		Handler:  l.ExecutorHandler,
		JobID:    l.JobID,
	}, "job:read")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !allowed {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	from := queryInt(r, "fromLineNum", 1)
	ch, err := s.sched.StreamLog(r.Context(), id, from)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			s.mapStore(w, err)
		case errors.Is(err, plugin.ErrForbidden):
			writeErr(w, http.StatusForbidden, err.Error())
		case errors.Is(err, scheduler.ErrLogStreamUnsupported):
			writeErr(w, http.StatusNotImplemented, err.Error())
		default:
			writeErr(w, http.StatusBadGateway, err.Error())
		}
		return
	}

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	flusher, hasFlusher := w.(http.Flusher)
	if hasFlusher {
		flusher.Flush()
	}

	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev, open := <-ch:
			if !open {
				return
			}
			data, mErr := json.Marshal(ev)
			if mErr != nil {
				continue
			}
			evName := "log"
			if ev.Done {
				evName = "done"
			}
			if ev.Seq > 0 {
				_, _ = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.Seq, evName, data)
			} else {
				_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", evName, data)
			}
			if hasFlusher {
				flusher.Flush()
			}
			if ev.Done {
				return
			}
		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			if hasFlusher {
				flusher.Flush()
			}
		}
	}
}

func (s *Server) killLog(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	l, err := s.repo.GetLog(r.Context(), id)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	p, isActive := s.currentPrincipal(r)
	pid := s.pluginIDForExecutor(l.ExecutorType)
	allowed, _, err := s.authorizeScope(r.Context(), p, isActive, pkgauth.ResourceScope{
		PluginID: pid, AppName: l.AppName, Handler: l.ExecutorHandler, JobID: l.JobID,
	}, "job:trigger")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !allowed {
		s.recordAudit(r.Context(), r, p, store.AuditLog{
			Action: "log.kill", ResourceType: "log", ResourceID: strconv.FormatInt(id, 10),
			PluginID: pid, AppName: l.AppName, Outcome: "DENIED",
		})
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	code, msg, err := s.sched.Kill(r.Context(), id)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	s.recordAudit(r.Context(), r, p, store.AuditLog{
		Action: "log.kill", ResourceType: "log", ResourceID: strconv.FormatInt(id, 10),
		PluginID: pid, AppName: l.AppName, Detail: msg,
	})
	writeJSON(w, http.StatusOK, map[string]any{"code": code, "message": msg})
}

func (s *Server) retryLog(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		ExecutorParam *string `json:"executorParam"`
	}
	if err := readJSONOptional(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	logRow, err := s.repo.GetLog(r.Context(), id)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	j, err := s.repo.GetJob(r.Context(), logRow.JobID)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	p, isActive := s.currentPrincipal(r)
	pid := s.pluginIDForExecutor(j.ExecutorType)
	allowed, bounds, err := s.authorizeScope(r.Context(), p, isActive, pkgauth.ResourceScope{
		PluginID: pid, AppName: j.AppName, Handler: j.ExecutorHandler, JobID: j.ID,
	}, "job:trigger")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !allowed {
		s.recordAudit(r.Context(), r, p, store.AuditLog{
			Action: "log.retry", ResourceType: "log", ResourceID: strconv.FormatInt(id, 10),
			PluginID: pid, AppName: j.AppName, Outcome: "DENIED",
		})
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}

	override := body.ExecutorParam
	if override == nil {
		lp := logRow.ExecutorParam
		override = &lp
	}
	schemaBytes, valOpts, _ := s.effectiveJobSchemaAndOpts(r.Context(), j)
	effParam, _, err := schema.ValidateParams(schemaBytes, valOpts, j.ExecutorParam, override, bounds)
	if err != nil {
		s.recordAudit(r.Context(), r, p, store.AuditLog{
			Action: "log.retry", ResourceType: "log", ResourceID: strconv.FormatInt(id, 10),
			PluginID: pid, AppName: j.AppName, Outcome: "DENIED", Detail: err.Error(),
		})
		if isBoundsErr(err) {
			writeErr(w, http.StatusForbidden, err.Error())
		} else {
			writeErr(w, http.StatusBadRequest, err.Error())
		}
		return
	}

	actor := "manual"
	if p != nil {
		actor = p.CanonicalSubject()
	}
	res, err := s.sched.TriggerWithActor(r.Context(), j.ID, &effParam, actor)
	if err != nil {
		if errors.Is(err, plugin.ErrForbidden) {
			s.recordAudit(r.Context(), r, p, store.AuditLog{
				Action: "log.retry", ResourceType: "log", ResourceID: strconv.FormatInt(id, 10),
				PluginID: pid, AppName: j.AppName, Outcome: "DENIED", Detail: err.Error(),
			})
			writeErr(w, http.StatusForbidden, err.Error())
			return
		}
		s.mapStore(w, err)
		return
	}
	maskedParam := schema.MaskSensitiveParams(schemaBytes, effParam)
	after, _ := json.Marshal(map[string]any{"sourceLogId": id, "newLogId": res.Log.ID, "param": maskedParam, "skipped": res.Skipped})
	outcome := "SUCCESS"
	if res.Skipped {
		outcome = "SKIPPED"
	}
	s.recordAudit(r.Context(), r, p, store.AuditLog{
		Action: "log.retry", ResourceType: "log", ResourceID: strconv.FormatInt(id, 10),
		PluginID: pid, AppName: j.AppName, Outcome: outcome, AfterJSON: after, Detail: res.Reason,
	})
	if res.Skipped {
		writeErr(w, http.StatusConflict, "fire slot already taken ("+res.Reason+")")
		return
	}
	writeJSON(w, http.StatusOK, res.Log)
}

func (s *Server) jobTrends(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	j, err := s.repo.GetJob(r.Context(), id)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	p, isActive := s.currentPrincipal(r)
	scope := pkgauth.ResourceScope{
		PluginID: s.pluginIDForExecutor(j.ExecutorType),
		AppName:  j.AppName,
		Handler:  j.ExecutorHandler,
		JobID:    j.ID,
	}
	canRead, _, err := s.authorizeScope(r.Context(), p, isActive, scope, "job:read")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	canTrig, _, err := s.authorizeScope(r.Context(), p, isActive, scope, "job:trigger")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return
	}
	if !canRead && !canTrig {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}

	cfgLoc, err := s.cfg.Location()
	if err != nil {
		cfgLoc = time.UTC
	}
	tzName, loc, err := resolveTrendLocation(r.URL.Query().Get("tz"), cfgLoc)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	q := r.URL.Query()
	startRaw := strings.TrimSpace(q.Get("startTime"))
	endRaw := strings.TrimSpace(q.Get("endTime"))
	var (
		from               time.Time
		rawTo              time.Time
		to                 time.Time
		rangeLabel         string
		hasExplicitEndTime bool
		endIsDateOnly      bool
	)
	if startRaw != "" || endRaw != "" {
		if startRaw == "" {
			writeErr(w, http.StatusBadRequest, "startTime is required when endTime is provided")
			return
		}
		startT, _, err := parseQueryTime(startRaw, loc, false)
		if err != nil || startT == nil {
			writeErr(w, http.StatusBadRequest, "invalid startTime")
			return
		}
		from = startT.In(loc)
		if endRaw == "" {
			rawTo = time.Now().In(loc)
		} else {
			endT, isDateOnly, err := parseQueryTime(endRaw, loc, false)
			if err != nil || endT == nil {
				writeErr(w, http.StatusBadRequest, "invalid endTime")
				return
			}
			hasExplicitEndTime = true
			endIsDateOnly = isDateOnly
			if isDateOnly {
				rawTo = endT.In(loc).AddDate(0, 0, 1)
			} else {
				rawTo = endT.In(loc)
			}
		}
		if !from.Before(rawTo) {
			writeErr(w, http.StatusBadRequest, "startTime must be before endTime")
			return
		}
		if rawTo.Sub(from) > 366*24*time.Hour {
			writeErr(w, http.StatusBadRequest, "custom time range cannot exceed 366 days")
			return
		}
		rangeLabel = "custom"
	} else {
		rangeParam := strings.ToLower(strings.TrimSpace(q.Get("range")))
		if rangeParam == "" {
			rangeParam = "7d"
		}
		nowLoc := time.Now().In(loc)
		tomorrow := time.Date(nowLoc.Year(), nowLoc.Month(), nowLoc.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, 1)
		switch rangeParam {
		case "24h":
			endHour := time.Date(nowLoc.Year(), nowLoc.Month(), nowLoc.Day(), nowLoc.Hour(), 0, 0, 0, loc).Add(time.Hour)
			from = endHour.Add(-24 * time.Hour)
			rawTo = endHour
		case "7d":
			from = tomorrow.AddDate(0, 0, -7)
			rawTo = tomorrow
		case "30d":
			from = tomorrow.AddDate(0, 0, -30)
			rawTo = tomorrow
		case "90d":
			from = tomorrow.AddDate(0, 0, -90)
			rawTo = tomorrow
		default:
			writeErr(w, http.StatusBadRequest, "invalid range (expected 24h, 7d, 30d, or 90d)")
			return
		}
		rangeLabel = rangeParam
	}

	gran := strings.ToLower(strings.TrimSpace(q.Get("granularity")))
	if gran == "" || gran == "auto" {
		if rawTo.Sub(from) <= 48*time.Hour {
			gran = "hour"
		} else {
			gran = "day"
		}
	} else if gran != "hour" && gran != "day" {
		writeErr(w, http.StatusBadRequest, "invalid granularity (expected auto, hour, or day)")
		return
	}
	if gran == "hour" && rawTo.Sub(from) > 7*24*time.Hour+time.Hour {
		writeErr(w, http.StatusBadRequest, "hourly granularity supports at most 7 days")
		return
	}

	if hasExplicitEndTime && !endIsDateOnly {
		bucketBase := store.TruncateToBucket(rawTo, gran, loc)
		if rawTo.Equal(bucketBase) {
			to = rawTo
		} else {
			var nextBound time.Time
			if gran == "hour" {
				nextBound = bucketBase.Add(time.Hour)
			} else {
				nextBound = bucketBase.AddDate(0, 0, 1)
			}
			to = rawTo.Add(time.Microsecond)
			if to.After(nextBound) {
				to = nextBound
			}
		}
	} else {
		to = rawTo
	}

	res, err := s.repo.JobTrend(r.Context(), store.JobTrendQuery{
		JobID:       j.ID,
		From:        from.UTC(),
		To:          to.UTC(),
		Granularity: gran,
		Timezone:    tzName,
		Location:    loc,
	})
	if err != nil {
		s.mapStore(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"jobId":           j.ID,
		"appName":         j.AppName,
		"jobDesc":         j.JobDesc,
		"executorHandler": j.ExecutorHandler,
		"executorType":    store.EffectiveExecutorType(j.ExecutorType),
		"range":           rangeLabel,
		"granularity":     gran,
		"timezone":        tzName,
		"startTime":       from.In(loc).Format(time.RFC3339),
		"endTime":         to.In(loc).Format(time.RFC3339),
		"summary":         res.Summary,
		"buckets":         res.Buckets,
	})
}

func parseQueryTime(raw string, loc *time.Location, endOfDay bool) (*time.Time, bool, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, false, nil
	}
	if loc == nil {
		loc = time.UTC
	}
	if len(s) == 10 {
		t, err := time.ParseInLocation("2006-01-02", s, loc)
		if err != nil || t.Format("2006-01-02") != s {
			return nil, false, fmt.Errorf("expected YYYY-MM-DD or RFC3339 timestamp")
		}
		if endOfDay {
			eod := time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 999999999, loc)
			return &eod, true, nil
		}
		return &t, true, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return &t, false, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return &t, false, nil
	}
	return nil, false, fmt.Errorf("expected YYYY-MM-DD or RFC3339 timestamp")
}

func resolveTrendLocation(tzParam string, cfgLoc *time.Location) (string, *time.Location, error) {
	tz := strings.TrimSpace(tzParam)
	if tz != "" {
		if strings.EqualFold(tz, "Local") {
			return "", nil, fmt.Errorf("tz cannot be 'Local'; specify an IANA timezone such as Asia/Shanghai or UTC")
		}
		loc, err := time.LoadLocation(tz)
		if err != nil {
			return "", nil, fmt.Errorf("invalid timezone %q", tz)
		}
		return tz, loc, nil
	}
	name, loc := store.NormalizeTrendLocation("", cfgLoc)
	return name, loc, nil
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return 0, false
	}
	return id, true
}

func normalizeAPIPage(page, pageSize int) (int, int) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	return page, pageSize
}

func slicePage[T any](all []T, page, pageSize int) ([]T, int) {
	total := len(all)
	start := (page - 1) * pageSize
	if start >= total {
		return []T{}, total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	out := make([]T, end-start)
	copy(out, all[start:end])
	return out, total
}

func isNonEmptyJSONObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		return false
	}
	var m map[string]any
	if err := json.Unmarshal(trimmed, &m); err == nil {
		return len(m) > 0
	}
	return true
}

func canonicalJSONEqual(a, b json.RawMessage) bool {
	return bytes.Equal(canonicalJSONBytes(a), canonicalJSONBytes(b))
}

func canonicalJSONBytes(raw json.RawMessage) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []byte("{}")
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil || v == nil {
		return []byte("{}")
	}
	out, err := json.Marshal(v)
	if err != nil {
		return trimmed
	}
	return out
}
