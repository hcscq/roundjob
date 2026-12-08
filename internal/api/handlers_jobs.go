package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/roundjob/roundjob/internal/auth"
	"github.com/roundjob/roundjob/internal/cronexpr"
	"github.com/roundjob/roundjob/internal/job"
	"github.com/roundjob/roundjob/internal/metrics"
	"github.com/roundjob/roundjob/internal/redisstate"
	"github.com/roundjob/roundjob/internal/scheduler"
	"github.com/roundjob/roundjob/internal/store"
	"github.com/roundjob/roundjob/internal/version"
)

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	limited, err := s.limitLogin(r, body.Username)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "login unavailable")
		return
	}
	if limited {
		writeErr(w, http.StatusTooManyRequests, "too many login attempts")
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

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	c, _ := userFrom(r.Context())
	writeJSON(w, http.StatusOK, auth.Claims{Sub: c.Sub, Role: c.Role, Exp: c.Exp})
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
		"alertWebhook":        s.cfg.AlertWebhookURL != "",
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
	n, err := s.state.CountInstances(r.Context())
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
	items, err := s.repo.ListApps(r.Context())
	if err != nil {
		s.mapStore(w, err)
		return
	}
	if items == nil {
		items = []store.App{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) getApp(w http.ResponseWriter, r *http.Request) {
	a, err := s.repo.GetApp(r.Context(), chi.URLParam(r, "name"))
	if err != nil {
		s.mapStore(w, err)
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
	if !s.allowManualEdit(w, r, nil, a) {
		return
	}
	if a.AddressType == job.AddressManual {
		if err := s.addrPolicy.CheckManualAddresses(a.AddressList); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	out, err := s.repo.CreateApp(r.Context(), a)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	s.audit(r, "app.create", out.AppName)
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
	cur, err := s.repo.GetApp(r.Context(), a.AppName)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	if !s.allowManualEdit(w, r, &cur, a) {
		return
	}
	if a.AddressType == job.AddressManual {
		if err := s.addrPolicy.CheckManualAddresses(a.AddressList); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	out, err := s.repo.UpdateApp(r.Context(), a)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	s.audit(r, "app.update", out.AppName)
	writeJSON(w, http.StatusOK, out)
}

// allowManualEdit requires job:admin (ADMIN's "*") when a request introduces
// or changes a manual address list. Those addresses receive the cluster access token.
func (s *Server) allowManualEdit(w http.ResponseWriter, r *http.Request, prev *store.App, next store.App) bool {
	if next.AddressType != job.AddressManual {
		return true
	}
	if prev != nil && prev.AddressType == job.AddressManual && strings.Join(job.ManualAddresses(prev.AddressList), ",") == next.AddressList {
		return true
	}
	claims, ok := userFrom(r.Context())
	if !ok {
		writeErr(w, http.StatusUnauthorized, "login required")
		return false
	}
	allowed, err := s.authn.Allow(r.Context(), claims.Role, "job:admin")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "permission check failed")
		return false
	}
	if !allowed {
		writeErr(w, http.StatusForbidden, "manual executor addresses require ADMIN")
		return false
	}
	return true
}

func (s *Server) deleteApp(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if err := s.repo.DeleteApp(r.Context(), name); err != nil {
		s.mapStore(w, err)
		return
	}
	s.audit(r, "app.delete", name)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) instances(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	app, err := s.repo.GetApp(r.Context(), name)
	if err != nil {
		s.mapStore(w, err)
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
	page, size, ok := listPage(w, r)
	if !ok {
		return
	}
	items, total, err := s.repo.ListJobs(r.Context(), r.URL.Query().Get("app"), page, size)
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
	writeJSON(w, http.StatusOK, j)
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
	out, err := s.repo.CreateJob(r.Context(), j)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	s.audit(r, "job.create", strconv.FormatInt(out.ID, 10))
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) updateJob(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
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
	out, err := s.repo.UpdateJob(r.Context(), j)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	s.audit(r, "job.update", strconv.FormatInt(out.ID, 10))
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) deleteJob(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.repo.DeleteJob(r.Context(), id); err != nil {
		s.mapStore(w, err)
		return
	}
	s.audit(r, "job.delete", strconv.FormatInt(id, 10))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) enableJob(enabled bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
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
		action := "job.disable"
		if enabled {
			action = "job.enable"
		}
		s.audit(r, action, strconv.FormatInt(id, 10))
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
	res, err := s.sched.Trigger(r.Context(), id, body.ExecutorParam)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	if res.Skipped {
		writeErr(w, http.StatusConflict, "fire slot already taken ("+res.Reason+")")
		return
	}
	s.audit(r, "job.trigger", strconv.FormatInt(id, 10))
	writeJSON(w, http.StatusOK, res.Log)
}

func (s *Server) listLogs(w http.ResponseWriter, r *http.Request) {
	page, size, ok := listPage(w, r)
	if !ok {
		return
	}
	f := store.LogFilter{
		JobID:    int64(queryInt(r, "jobId", 0)),
		AppName:  r.URL.Query().Get("app"),
		Page:     page,
		PageSize: size,
	}
	if n, set, err := queryIntOptional(r, "triggerCode"); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid triggerCode")
		return
	} else if set {
		f.TriggerCode = &n
	}
	if n, set, err := queryIntOptional(r, "handleCode"); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid handleCode")
		return
	} else if set {
		f.HandleCode = &n
	}
	items, total, err := s.repo.ListLogs(r.Context(), f)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "page": f.Page, "pageSize": f.PageSize})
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
	writeJSON(w, http.StatusOK, l)
}

func (s *Server) executorLog(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	from := queryInt(r, "fromLineNum", 1)
	result, err := s.sched.ExecutorLog(r.Context(), id, from)
	if err != nil {
		s.writeProxyErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) killLog(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	code, msg, err := s.sched.Kill(r.Context(), id)
	if err != nil {
		s.writeProxyErr(w, err)
		return
	}
	s.audit(r, "log.kill", strconv.FormatInt(id, 10))
	writeJSON(w, http.StatusOK, map[string]any{"code": code, "message": msg})
}

// writeProxyErr maps a kill or executor-log failure.
// A missing log is 404. A log that never reached an executor is 409.
// A failed call to the executor is 502, without the dial error in the body.
func (s *Server) writeProxyErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "not found")
	case errors.Is(err, scheduler.ErrNoExecutorAddress):
		writeErr(w, http.StatusConflict, "log has no executor address")
	default:
		s.log.Error("executor", "err", err)
		writeErr(w, http.StatusBadGateway, "executor unavailable")
	}
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return 0, false
	}
	return id, true
}
