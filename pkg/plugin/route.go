package plugin

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/roundjob/roundjob/pkg/auth"
)

// RootMountOptions configures a plugin-owned top-level protocol prefix.
type RootMountOptions struct {
	RequireAuth bool
}

// RouteRegistrar provides controlled mounting points onto the core chi.Router.
type RouteRegistrar interface {
	// Authenticated mounts routes under /api/plugins/{id}/* behind core auth & CSRF.
	Authenticated(fn func(r chi.Router))
	// Public mounts routes under /api/plugins/{id}/public/* without console authentication.
	Public(fn func(r chi.Router))
	// CustomRoot mounts routes under a top-level prefix (e.g. /xxl-job-admin or /k8s),
	// rejecting prefixes that collide with core endpoints (/api, /healthz, /readyz, /metrics, /openapi.*).
	CustomRoot(prefix string, opts RootMountOptions, fn func(r chi.Router))
	// RequirePerm enforces a static permission string (e.g. "k8s:read").
	RequirePerm(perm string) func(http.Handler) http.Handler
	// RequireAction enforces dynamic resource-level authorization on a derived ResourceScope.
	RequireAction(action string, scopeFn func(r *http.Request) auth.ResourceScope) func(http.Handler) http.Handler
}

// RouteProvider is implemented by plugins that expose HTTP or WebSocket endpoints.
type RouteProvider interface {
	RegisterRoutes(reg RouteRegistrar)
}
