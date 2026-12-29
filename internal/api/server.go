// Package api is the console HTTP API, the XXL-JOB admin protocol mount,
// metrics, and the embedded web console.
package api

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"
	"sigs.k8s.io/yaml"

	"github.com/roundjob/roundjob/internal/auth"
	"github.com/roundjob/roundjob/internal/config"
	"github.com/roundjob/roundjob/internal/k8s/cronjob"
	"github.com/roundjob/roundjob/internal/metrics"
	"github.com/roundjob/roundjob/internal/protocol/xxl"
	"github.com/roundjob/roundjob/internal/redisstate"
	"github.com/roundjob/roundjob/internal/scheduler"
	"github.com/roundjob/roundjob/internal/store"
	"github.com/roundjob/roundjob/internal/version"
	openapi "github.com/roundjob/roundjob/openapi"
	pkgauth "github.com/roundjob/roundjob/pkg/auth"
	"github.com/roundjob/roundjob/pkg/plugin"
	"github.com/roundjob/roundjob/web"
)

type userKey struct{}
type userActiveKey struct{}

// Server is one stateless replica.
type Server struct {
	cfg          config.Config
	log          *slog.Logger
	repo         store.Repository
	state        *redisstate.State
	redis        *redis.Client
	sched        *scheduler.Scheduler
	k8s          *cronjob.Service
	metrics      *metrics.Metrics
	authn        *auth.Authenticator
	authProvider pkgauth.Provider
	sessions     *pkgauth.SessionManager
	authorizer   *pkgauth.Authorizer
	plugins      *plugin.Registry
	executors    *plugin.ExecutorRegistry
	webFS        fs.FS
	xxl          *xxl.Handler
}

// Dependencies are the process collaborators.
type Dependencies struct {
	Config       config.Config
	Logger       *slog.Logger
	Repo         store.Repository
	State        *redisstate.State
	Redis        *redis.Client
	Sched        *scheduler.Scheduler
	K8s          *cronjob.Service
	Metrics      *metrics.Metrics
	Auth         *auth.Authenticator
	AuthProvider pkgauth.Provider
	Sessions     *pkgauth.SessionManager
	Plugins      *plugin.Registry
	Executors    *plugin.ExecutorRegistry
	WebFS        fs.FS
	XXL          *xxl.Handler
}

// New builds the HTTP server.
func New(d Dependencies) *Server {
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	wfs := d.WebFS
	if wfs == nil {
		wfs = web.FS
	}
	executors := d.Executors
	if executors == nil && d.Sched != nil {
		executors = d.Sched.Executors()
	}
	sessions := d.Sessions
	if sessions == nil {
		secret, _ := d.Config.EffectiveSessionSecret()
		sessions = pkgauth.NewSessionManager(secret, d.Config.SessionTTL, d.Config.PublicBaseURL)
	}
	return &Server{
		cfg: d.Config, log: d.Logger, repo: d.Repo, state: d.State, redis: d.Redis,
		sched: d.Sched, k8s: d.K8s, metrics: d.Metrics, authn: d.Auth,
		authProvider: d.AuthProvider, sessions: sessions, authorizer: pkgauth.NewAuthorizer(),
		plugins: d.Plugins, executors: executors, webFS: wfs, xxl: d.XXL,
	}
}

type customRootSpec struct {
	pluginID string
	prefix   string
	opts     plugin.RootMountOptions
	fn       func(r chi.Router)
}

// Handler routes the console, the executor protocol, plugin mounts, and probes.
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(middleware.Recoverer)
	r.Use(s.logRequests)
	r.Use(pkgauth.CORSMiddleware(pkgauth.CORSConfig{
		AllowedOrigins:   s.cfg.AllowedOrigins,
		AllowCredentials: true,
	}))
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Roundjob-Instance", s.cfg.InstanceID)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			next.ServeHTTP(w, r)
		})
	})

	r.Get("/healthz", s.health)
	r.Get("/readyz", s.ready)
	r.Handle("/metrics", promhttp.HandlerFor(s.metrics.Registry, promhttp.HandlerOpts{}))
	r.Get("/openapi.yaml", s.openAPIYAML)
	r.Get("/openapi.json", s.openAPIJSON)

	if s.plugins == nil && s.xxl != nil {
		r.Route(s.cfg.XXLPrefix, func(r chi.Router) {
			r.Use(s.xxl.CheckToken)
			s.xxl.Mount(r)
		})
	}

	csrfMW := pkgauth.CSRFMiddleware(pkgauth.CSRFConfig{
		Enabled:        s.cfg.CSRFEnabled,
		PublicBaseURL:  s.cfg.PublicBaseURL,
		AllowedOrigins: s.cfg.AllowedOrigins,
		Sessions:       s.sessions,
	})

	var customRoots []customRootSpec

	r.Route("/api", func(apiRouter chi.Router) {
		apiRouter.Get("/auth/providers", s.authProviders)
		apiRouter.Post("/login", s.login)
		apiRouter.With(s.logoutAuthContext, csrfMW).Post("/logout", s.logout)
		if s.authProvider != nil {
			apiRouter.Route("/auth/"+s.authProvider.ID(), func(ar chi.Router) {
				s.authProvider.RegisterRoutes(ar)
			})
		}

		apiRouter.Group(func(pr chi.Router) {
			pr.Use(s.require(""))
			pr.Use(csrfMW)

			pr.Get("/me", s.me)
			pr.Get("/plugins/manifest", s.pluginsManifest)

			pr.With(s.requireActive()).Get("/system", s.system)
			pr.With(s.requireActive()).Get("/stats", s.stats)
			pr.With(s.requireActive()).Get("/cron/next", s.cronNext)

			pr.With(s.requireActive()).Get("/apps", s.listApps)
			pr.With(s.requireActive()).Get("/apps/{name}", s.getApp)
			pr.With(s.requireActive()).Get("/apps/{name}/instances", s.instances)
			pr.With(s.requireActive()).Post("/apps", s.createApp)
			pr.With(s.requireActive()).Put("/apps/{name}", s.updateApp)
			pr.With(s.requireActive()).Delete("/apps/{name}", s.deleteApp)

			pr.With(s.requireActive()).Get("/jobs", s.listJobs)
			pr.With(s.requireActive()).Get("/jobs/{id}", s.getJob)
			pr.With(s.requireActive()).Get("/jobs/{id}/trigger-spec", s.triggerSpec)
			pr.With(s.requireActive()).Get("/jobs/{id}/trends", s.jobTrends)
			pr.With(s.requireActive()).Post("/jobs", s.createJob)
			pr.With(s.requireActive()).Put("/jobs/{id}", s.updateJob)
			pr.With(s.requireActive()).Delete("/jobs/{id}", s.deleteJob)
			pr.With(s.requireActive()).Post("/jobs/{id}/enable", s.enableJob(true))
			pr.With(s.requireActive()).Post("/jobs/{id}/disable", s.enableJob(false))
			pr.With(s.requireActive()).Post("/jobs/{id}/trigger", s.triggerJob)

			pr.With(s.requireActive()).Get("/logs", s.listLogs)
			pr.With(s.requireActive()).Get("/logs/{id}", s.getLog)
			pr.With(s.requireActive()).Get("/logs/{id}/executor-log", s.executorLog)
			pr.With(s.requireActive()).Get("/logs/{id}/stream", s.streamLog)
			pr.With(s.requireActive()).Post("/logs/{id}/kill", s.killLog)
			pr.With(s.requireActive()).Post("/logs/{id}/retry", s.retryLog)

			pr.With(s.require("grant:read")).Get("/grants", s.listGrants)
			pr.With(s.require("grant:write")).Post("/grants", s.createGrant)
			pr.With(s.require("grant:write")).Put("/grants/{id}", s.updateGrant)
			pr.With(s.require("grant:write")).Delete("/grants/{id}", s.deleteGrant)

			pr.With(s.require("audit:read")).Get("/audit-logs", s.listAuditLogs)

			pr.With(s.require("user:read")).Get("/users", s.listUsers)
			pr.With(s.require("user:write")).Put("/users/{id}", s.updateUser)

			if s.plugins != nil {
				for _, p := range s.plugins.All() {
					rp, ok := p.(plugin.RouteProvider)
					if !ok {
						continue
					}
					pid := p.ID()
					rp.RegisterRoutes(&serverRouteRegistrar{
						srv:          s,
						pluginID:     pid,
						publicAPI:    apiRouter,
						protectedAPI: pr,
						onCustomRoot: func(spec customRootSpec) {
							customRoots = append(customRoots, spec)
						},
					})
				}
			}
		})
	})

	if s.plugins != nil {
		for _, spec := range customRoots {
			r.Route(spec.prefix, func(cr chi.Router) {
				if spec.opts.RequireAuth {
					cr.Use(s.require(""))
					cr.Use(csrfMW)
				}
				spec.fn(cr)
			})
		}
	} else {
		r.Route("/k8s", func(r chi.Router) {
			r.Use(s.require(""))
			r.Use(csrfMW)
			r.With(s.require("k8s:read")).Get("/clusters", s.listClusters)
			r.With(s.require("k8s:read")).Get("/clusters/{name}", s.getCluster)
			r.With(s.require("k8s:write")).Post("/clusters", s.createCluster)
			r.With(s.require("k8s:write")).Put("/clusters/{name}", s.updateCluster)
			r.With(s.require("k8s:write")).Delete("/clusters/{name}", s.deleteCluster)

			r.With(s.require("k8s:read")).Get("/cronjobs", s.listCronJobs)
			r.With(s.require("k8s:read")).Get("/cronjobs/{cluster}/{namespace}/{name}", s.getCronJob)
			r.With(s.require("k8s:write")).Put("/cronjobs/{cluster}/{namespace}/{name}", s.updateCronJob)
			r.With(s.require("k8s:write")).Post("/cronjobs/{cluster}/{namespace}/{name}/suspend", s.suspendCronJob(true))
			r.With(s.require("k8s:write")).Post("/cronjobs/{cluster}/{namespace}/{name}/resume", s.suspendCronJob(false))
			r.With(s.require("k8s:write")).Post("/cronjobs/{cluster}/{namespace}/{name}/trigger", s.triggerCronJob)
		})
	}

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api") || strings.HasPrefix(r.URL.Path, "/k8s") {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if s.cfg.XXLPrefix != "" && (r.URL.Path == s.cfg.XXLPrefix || strings.HasPrefix(r.URL.Path, s.cfg.XXLPrefix+"/")) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			s.serveStaticOrSPA(w, r)
			return
		}
		http.NotFound(w, r)
	})
	return r
}

type serverRouteRegistrar struct {
	srv          *Server
	pluginID     string
	publicAPI    chi.Router
	protectedAPI chi.Router
	onCustomRoot func(customRootSpec)
}

func (g *serverRouteRegistrar) Authenticated(fn func(r chi.Router)) {
	if fn == nil || g.protectedAPI == nil {
		return
	}
	g.protectedAPI.Route("/plugins/"+g.pluginID, fn)
}

func (g *serverRouteRegistrar) Public(fn func(r chi.Router)) {
	if fn == nil || g.publicAPI == nil {
		return
	}
	g.publicAPI.Route("/plugins/"+g.pluginID+"/public", fn)
}

func (g *serverRouteRegistrar) CustomRoot(prefix string, opts plugin.RootMountOptions, fn func(r chi.Router)) {
	if fn == nil || g.onCustomRoot == nil {
		return
	}
	p := strings.TrimSpace(prefix)
	if p == "" {
		panic("plugin custom root prefix cannot be empty")
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = strings.TrimRight(p, "/")
	for _, reserved := range []string{"/api", "/healthz", "/readyz", "/metrics", "/openapi.yaml", "/openapi.json"} {
		if p == reserved || strings.HasPrefix(p, reserved+"/") {
			panic(fmt.Sprintf("plugin %q custom root prefix %q collides with core route %q", g.pluginID, p, reserved))
		}
	}
	g.onCustomRoot(customRootSpec{pluginID: g.pluginID, prefix: p, opts: opts, fn: fn})
}

func (g *serverRouteRegistrar) RequirePerm(perm string) func(http.Handler) http.Handler {
	return g.srv.require(perm)
}

func (g *serverRouteRegistrar) RequireAction(action string, scopeFn func(r *http.Request) pkgauth.ResourceScope) func(http.Handler) http.Handler {
	return g.srv.requireAction(action, scopeFn)
}

func (s *Server) require(perm string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			principal, ok := pkgauth.PrincipalFromContext(r.Context())
			isActive := true
			if v, okActive := r.Context().Value(userActiveKey{}).(bool); okActive {
				isActive = v
			}
			if !ok {
				var err error
				principal, err = s.authenticateRequest(r)
				if err != nil || principal == nil {
					writeErr(w, http.StatusUnauthorized, "login required")
					return
				}
				u, uErr := s.repo.GetUserByIdentity(r.Context(), principal.Provider, principal.Subject)
				if uErr == nil {
					isActive = u.IsActive
					principal.Role = u.Role
					if u.Username != "" {
						principal.Username = u.Username
					}
					if u.DisplayName != "" {
						principal.DisplayName = u.DisplayName
					}
				} else if errors.Is(uErr, store.ErrNotFound) {
					if !s.allowsStatelessPrincipals() {
						writeErr(w, http.StatusUnauthorized, "login required")
						return
					}
				} else {
					writeErr(w, http.StatusInternalServerError, "user lookup failed")
					return
				}
				if !isActive {
					writeErr(w, http.StatusForbidden, "account disabled")
					return
				}
				ctx := pkgauth.WithPrincipal(r.Context(), principal)
				ctx = context.WithValue(ctx, userActiveKey{}, isActive)
				ctx = context.WithValue(ctx, userKey{}, auth.Claims{
					Sub:  principal.Subject,
					Role: principal.Role,
					Exp:  principal.ExpiresAt.Unix(),
				})
				r = r.WithContext(ctx)
			}
			if perm != "" {
				allowed, _, err := s.authorizeScope(r.Context(), principal, isActive, pkgauth.ResourceScope{
					PluginID: "*", AppName: "*", Handler: "*",
				}, perm)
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

// requireActive blocks PENDING or inactive users from accessing operational endpoints,
// while allowing /api/me and /api/plugins/manifest to inform the UI of PENDING status.
func (s *Server) requireActive() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := pkgauth.PrincipalFromContext(r.Context())
			if !ok {
				writeErr(w, http.StatusUnauthorized, "login required")
				return
			}
			role := strings.ToUpper(strings.TrimSpace(p.Role))
			if role == "" || role == "PENDING" {
				writeErr(w, http.StatusForbidden, "account pending approval")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func (s *Server) requireAction(action string, scopeFn func(r *http.Request) pkgauth.ResourceScope) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.require("")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				p, _ := pkgauth.PrincipalFromContext(r.Context())
				isActive := true
				if v, ok := r.Context().Value(userActiveKey{}).(bool); ok {
					isActive = v
				}
				scope := pkgauth.ResourceScope{PluginID: "*", AppName: "*", Handler: "*"}
				if scopeFn != nil {
					scope = scopeFn(r)
				}
				allowed, _, err := s.authorizeScope(r.Context(), p, isActive, scope, action)
				if err != nil {
					writeErr(w, http.StatusInternalServerError, "permission check failed")
					return
				}
				if !allowed {
					writeErr(w, http.StatusForbidden, "forbidden")
					return
				}
				next.ServeHTTP(w, r)
			})).ServeHTTP(w, r)
		})
	}
}

func (s *Server) allowsStatelessPrincipals() bool {
	if sp, ok := s.authProvider.(pkgauth.StatelessPrincipalProvider); ok {
		return sp.AllowStatelessPrincipals()
	}
	return false
}

func (s *Server) logoutAuthContext(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p, err := s.authenticateRequest(r); err == nil && p != nil {
			r = r.WithContext(pkgauth.WithPrincipal(r.Context(), p))
		} else if !hasBearerAuthHeader(r) && s.sessions != nil {
			if _, ok := s.sessions.ReadSessionCookie(r); ok {
				r = r.WithContext(pkgauth.WithPrincipal(r.Context(), &pkgauth.Principal{AuthMode: pkgauth.AuthModeCookie}))
			}
		}
		next.ServeHTTP(w, r)
	})
}

func hasBearerAuthHeader(r *http.Request) bool {
	if r == nil {
		return false
	}
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	return len(h) >= 7 && strings.EqualFold(h[:6], "bearer") && (h[6] == ' ' || h[6] == '\t')
}

func (s *Server) authenticateRequest(r *http.Request) (*pkgauth.Principal, error) {
	if s.authProvider != nil {
		return s.authProvider.Authenticate(r.Context(), r)
	}
	if s.authn == nil {
		return nil, fmt.Errorf("authenticator not configured")
	}
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(strings.ToLower(h), "bearer ") {
		return nil, fmt.Errorf("login required")
	}
	token := strings.TrimSpace(h)
	if i := strings.IndexByte(token, ' '); i >= 0 {
		token = strings.TrimSpace(token[i+1:])
	}
	parsed, err := s.authn.Parse(token)
	if err != nil {
		return nil, err
	}
	return &pkgauth.Principal{
		Subject:   parsed.Sub,
		Username:  parsed.Sub,
		Role:      parsed.Role,
		Provider:  "local",
		AuthMode:  pkgauth.AuthModeBearer,
		ExpiresAt: time.Unix(parsed.Exp, 0).UTC(),
	}, nil
}

func userFrom(ctx context.Context) (auth.Claims, bool) {
	if p, ok := pkgauth.PrincipalFromContext(ctx); ok {
		return auth.Claims{
			Sub:  p.Subject,
			Role: p.Role,
			Exp:  p.ExpiresAt.Unix(),
		}, true
	}
	c, ok := ctx.Value(userKey{}).(auth.Claims)
	return c, ok
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": version.Version})
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.repo.Ping(ctx); err != nil {
		writeErr(w, http.StatusServiceUnavailable, "postgres")
		return
	}
	switch {
	case s.state != nil:
		if err := s.state.Ping(ctx); err != nil {
			writeErr(w, http.StatusServiceUnavailable, "redis")
			return
		}
	case s.redis != nil:
		if err := s.redis.Ping(ctx).Err(); err != nil {
			writeErr(w, http.StatusServiceUnavailable, "redis")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (s *Server) serveStaticOrSPA(w http.ResponseWriter, r *http.Request) {
	if s.webFS == nil {
		http.NotFound(w, r)
		return
	}
	clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if clean == "" || clean == "." || clean == "index.html" {
		s.serveIndexHTML(w, r)
		return
	}
	f, err := s.webFS.Open(clean)
	if err == nil {
		st, statErr := f.Stat()
		_ = f.Close()
		if statErr == nil && !st.IsDir() {
			http.FileServer(http.FS(s.webFS)).ServeHTTP(w, r)
			return
		}
	}
	s.serveIndexHTML(w, r)
}

func (s *Server) serveIndexHTML(w http.ResponseWriter, r *http.Request) {
	b, err := fs.ReadFile(s.webFS, "index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(b)
}

func (s *Server) openAPIYAML(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	_, _ = w.Write(openapi.Spec)
}

func (s *Server) openAPIJSON(w http.ResponseWriter, r *http.Request) {
	b, err := yaml.YAMLToJSON(openapi.Spec)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "openapi")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(b)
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
			"instance", s.cfg.InstanceID,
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
