// Package api is the console HTTP API, the XXL-JOB admin protocol mount,
// metrics, and the embedded web console.
package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/roundjob/roundjob/internal/auth"
	"github.com/roundjob/roundjob/internal/config"
	"github.com/roundjob/roundjob/internal/job"
	"github.com/roundjob/roundjob/internal/k8s/cronjob"
	"github.com/roundjob/roundjob/internal/metrics"
	"github.com/roundjob/roundjob/internal/protocol/xxl"
	"github.com/roundjob/roundjob/internal/redisstate"
	"github.com/roundjob/roundjob/internal/scheduler"
	"github.com/roundjob/roundjob/internal/store"
	"github.com/roundjob/roundjob/internal/version"
	openapi "github.com/roundjob/roundjob/openapi"
	"github.com/roundjob/roundjob/web"
)

type userKey struct{}

// Server is one stateless replica.
type Server struct {
	cfg               config.Config
	log               *slog.Logger
	repo              store.Repository
	state             *redisstate.State
	sched             *scheduler.Scheduler
	k8s               *cronjob.Service
	k8sPolicy         cronjob.Policy
	addrPolicy        job.AddressPolicy
	metrics           *metrics.Metrics
	authn             *auth.Authenticator
	xxl               *xxl.Handler
	draining          atomic.Bool
	loginIPLimit      int
	loginAccountLimit int
	loginWindow       time.Duration
}

// Dependencies are the process collaborators.
type Dependencies struct {
	Config  config.Config
	Logger  *slog.Logger
	Repo    store.Repository
	State   *redisstate.State
	Sched   *scheduler.Scheduler
	K8s     *cronjob.Service
	Metrics *metrics.Metrics
	Auth    *auth.Authenticator
	XXL     *xxl.Handler
}

// New builds the HTTP server.
func New(d Dependencies) *Server {
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	dir, _ := d.Config.KubeconfigDirectory()
	addrPolicy, err := d.Config.AddressPolicy()
	if err != nil {
		addrPolicy = job.RejectAllAddresses()
	}
	return &Server{
		cfg: d.Config, log: d.Logger, repo: d.Repo, state: d.State, sched: d.Sched,
		k8s: d.K8s, metrics: d.Metrics, authn: d.Auth, xxl: d.XXL,
		k8sPolicy:    cronjob.Policy{KubeconfigDir: dir, AllowInCluster: d.Config.K8sInCluster},
		addrPolicy:   addrPolicy,
		loginIPLimit: 30, loginAccountLimit: 10, loginWindow: time.Minute,
	}
}

// Handler routes the console, the executor protocol, and probes.
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(middleware.Recoverer)
	r.Use(s.logRequests)
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Roundjob-Instance", s.cfg.InstanceID)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; font-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
			w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
			next.ServeHTTP(w, r)
		})
	})

	r.Get("/healthz", s.health)
	r.Get("/readyz", s.ready)
	r.Handle("/metrics", promhttp.HandlerFor(s.metrics.Registry, promhttp.HandlerOpts{}))
	r.Get("/openapi.yaml", s.openAPIYAML)
	r.Get("/openapi.json", s.openAPIJSON)
	r.Get("/", s.ui("index.html", "text/html; charset=utf-8"))
	r.Get("/app.js", s.ui("app.js", "text/javascript; charset=utf-8"))
	r.Get("/app.css", s.ui("app.css", "text/css; charset=utf-8"))

	r.Route(s.cfg.XXLPrefix, func(r chi.Router) {
		r.Use(s.xxl.CheckToken)
		s.xxl.Mount(r)
	})

	r.Route("/api", func(r chi.Router) {
		r.Post("/login", s.login)
		r.Group(func(r chi.Router) {
			r.Use(s.require(""))
			r.Get("/me", s.me)
			r.Post("/me/password", s.changePassword)
			r.Get("/system", s.system)
			r.Get("/stats", s.stats)
			r.Get("/cron/next", s.cronNext)

			r.With(s.require("job:read")).Get("/apps", s.listApps)
			r.With(s.require("job:read")).Get("/apps/{name}", s.getApp)
			r.With(s.require("job:read")).Get("/apps/{name}/instances", s.instances)
			r.With(s.require("job:write")).Post("/apps", s.createApp)
			r.With(s.require("job:write")).Put("/apps/{name}", s.updateApp)
			r.With(s.require("job:write")).Delete("/apps/{name}", s.deleteApp)

			r.With(s.require("job:read")).Get("/jobs", s.listJobs)
			r.With(s.require("job:read")).Get("/jobs/{id}", s.getJob)
			r.With(s.require("job:write")).Post("/jobs", s.createJob)
			r.With(s.require("job:write")).Put("/jobs/{id}", s.updateJob)
			r.With(s.require("job:write")).Delete("/jobs/{id}", s.deleteJob)
			r.With(s.require("job:write")).Post("/jobs/{id}/enable", s.enableJob(true))
			r.With(s.require("job:write")).Post("/jobs/{id}/disable", s.enableJob(false))
			r.With(s.require("job:trigger")).Post("/jobs/{id}/trigger", s.triggerJob)

			r.With(s.require("job:read")).Get("/logs", s.listLogs)
			r.With(s.require("job:read")).Get("/logs/{id}", s.getLog)
			r.With(s.require("job:read")).Get("/logs/{id}/executor-log", s.executorLog)
			r.With(s.require("job:trigger")).Post("/logs/{id}/kill", s.killLog)

			r.With(s.require("user:admin")).Get("/users", s.listUsers)
			r.With(s.require("user:admin")).Post("/users", s.createUser)
			r.With(s.require("user:admin")).Put("/users/{id}", s.updateUser)
			r.With(s.require("user:admin")).Delete("/users/{id}", s.deleteUser)
		})
	})

	r.Route("/k8s", func(r chi.Router) {
		r.Use(s.require(""))
		r.With(s.require("k8s:read")).Get("/clusters", s.listClusters)
		r.With(s.require("k8s:read")).Get("/clusters/{name}", s.getCluster)
		// Connection fields can load credentials or widen the namespace cap.
		// k8s:write stays on CronJob edits. k8s:admin is satisfied by ADMIN's "*".
		r.With(s.require("k8s:admin")).Post("/clusters", s.createCluster)
		r.With(s.require("k8s:admin")).Put("/clusters/{name}", s.updateCluster)
		r.With(s.require("k8s:admin")).Delete("/clusters/{name}", s.deleteCluster)

		r.With(s.require("k8s:read")).Get("/cron/next", s.cronJobNext)
		r.With(s.require("k8s:read")).Get("/cronjobs", s.listCronJobs)
		r.With(s.require("k8s:read")).Get("/cronjobs/{cluster}/{namespace}/{name}", s.getCronJob)
		r.With(s.require("k8s:write")).Put("/cronjobs/{cluster}/{namespace}/{name}", s.updateCronJob)
		r.With(s.require("k8s:write")).Post("/cronjobs/{cluster}/{namespace}/{name}/suspend", s.suspendCronJob(true))
		r.With(s.require("k8s:write")).Post("/cronjobs/{cluster}/{namespace}/{name}/resume", s.suspendCronJob(false))
		r.With(s.require("k8s:write")).Post("/cronjobs/{cluster}/{namespace}/{name}/trigger", s.triggerCronJob)
	})

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api") || strings.HasPrefix(r.URL.Path, "/k8s") {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		http.NotFound(w, r)
	})
	return r
}

func (s *Server) require(perm string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims, ok := userFrom(r.Context())
			if !ok {
				h := r.Header.Get("Authorization")
				if !strings.HasPrefix(strings.ToLower(h), "bearer ") {
					writeErr(w, http.StatusUnauthorized, "login required")
					return
				}
				parsed, err := s.authn.Parse(strings.TrimSpace(h[len("Bearer "):]))
				if err != nil {
					// Header may be "bearer" with a different length; slice after the space.
					token := strings.TrimSpace(h)
					if i := strings.IndexByte(token, ' '); i >= 0 {
						token = strings.TrimSpace(token[i+1:])
					}
					parsed, err = s.authn.Parse(token)
					if err != nil {
						writeErr(w, http.StatusUnauthorized, "login required")
						return
					}
				}
				claims = parsed
				r = r.WithContext(context.WithValue(r.Context(), userKey{}, claims))
			}
			if perm != "" {
				allowed, err := s.authn.Allow(r.Context(), claims.Role, perm)
				if err != nil {
					writeErr(w, http.StatusInternalServerError, "permission check failed")
					return
				}
				if !allowed {
					writeErr(w, http.StatusForbidden, "forbidden")
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

func userFrom(ctx context.Context) (auth.Claims, bool) {
	c, ok := ctx.Value(userKey{}).(auth.Claims)
	return c, ok
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": version.Version})
}

// SetDraining marks the process as leaving the Service. /readyz then returns
// 503 while in-flight work is still allowed to finish. /healthz stays 200.
func (s *Server) SetDraining() {
	s.draining.Store(true)
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	if s.draining.Load() {
		writeErr(w, http.StatusServiceUnavailable, "draining")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.repo.Ping(ctx); err != nil {
		writeErr(w, http.StatusServiceUnavailable, "postgres")
		return
	}
	if err := s.state.Ping(ctx); err != nil {
		writeErr(w, http.StatusServiceUnavailable, "redis")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (s *Server) ui(name, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, err := web.FS.ReadFile(name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write(b)
	}
}

func (s *Server) openAPIYAML(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	_, _ = w.Write(openapi.Spec)
}

func (s *Server) openAPIJSON(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(openapi.SpecJSON)
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" || r.URL.Path == "/metrics" {
			return
		}
		s.log.Info("http",
			"method", r.Method,
			"path", r.URL.Path,
			"status", ww.Status(),
			"bytes", ww.BytesWritten(),
			"ms", time.Since(start).Milliseconds(),
		)
	})
}

func (s *Server) k8sReady(w http.ResponseWriter) bool {
	if !s.cfg.K8sEnabled || s.k8s == nil {
		writeErr(w, http.StatusServiceUnavailable, "kubernetes control plane is disabled")
		return false
	}
	return true
}
