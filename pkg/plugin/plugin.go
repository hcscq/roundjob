// Package plugin defines RoundJob's composable compile-time plugin SDK.
// Plugins implement the minimal Plugin interface and opt into capabilities
// via orthogonal interfaces (Lifecycle, MigrationProvider, RouteProvider,
// ExecutorProvider, TaskCatalogProvider, UIProvider).
package plugin

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
)

var pluginIDRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// ValidateID checks whether id conforms to RoundJob's plugin identifier rules.
func ValidateID(id string) error {
	if !pluginIDRe.MatchString(id) {
		return fmt.Errorf("plugin id %q must match %s", id, pluginIDRe.String())
	}
	return nil
}

// Plugin is the minimal identity contract every RoundJob plugin implements.
type Plugin interface {
	ID() string
	Name() string
	Version() string
	Description() string
}

// Lifecycle is implemented by plugins that manage background loops, clients,
// or shared typed services across the application lifetime.
type Lifecycle interface {
	Start(ctx context.Context, rt Runtime) error
	Stop(ctx context.Context) error
}

// DependencyProvider allows a plugin to declare plugin IDs that must start before it.
type DependencyProvider interface {
	DependsOn() []string
}

// ConfigView exposes a read-only snapshot of core and per-plugin configuration.
type ConfigView struct {
	Env                   string
	InstanceID            string
	PublicBaseURL         string
	AuthProvider          string
	AccessToken           string
	AllowEmptyAccessToken bool
	XXLPrefix             string
	TriggerPath           string
	RegistryTTL           time.Duration
	TriggerLockTTL        time.Duration
	ExecutorHTTPTimeout   time.Duration
	K8sEnabled            bool
	K8sKubeconfig         string
	K8sInCluster          bool
	K8sDefaultCluster     string
	K8sNamespaceAllowlist string
	WSAgentEnabled          bool
	WSAgentHeartbeatTTL     time.Duration
	WSAgentOrphanGrace      time.Duration
	WSAgentMaxLogBytes      int64
	WSAgentLogRetentionDays int
	PluginConfigs           map[string]any
}

// PluginConfig returns custom configuration supplied for pluginID via app.Config.
func (c ConfigView) PluginConfig(pluginID string) (any, bool) {
	if c.PluginConfigs == nil {
		return nil, false
	}
	v, ok := c.PluginConfigs[pluginID]
	return v, ok
}

// Runtime provides controlled access to shared infrastructure, sibling plugins,
// and core services during plugin startup.
type Runtime struct {
	InstanceID string
	Env        string
	Location   *time.Location
	Logger     *slog.Logger
	DB         *pgxpool.Pool
	Redis      *redis.Client
	Metrics    *prometheus.Registry
	Config     ConfigView
	Services   CoreServices

	registry *Registry
}

// AttachRegistry binds a Registry to Runtime (used by pkg/app and tests).
func (rt Runtime) AttachRegistry(reg *Registry) Runtime {
	rt.registry = reg
	return rt
}

// Plugin looks up a registered sibling plugin by ID.
func (rt Runtime) Plugin(id string) (Plugin, bool) {
	if rt.registry == nil {
		return nil, false
	}
	return rt.registry.Get(id)
}

// Plugins returns all registered plugins in deterministic ID order.
func (rt Runtime) Plugins() []Plugin {
	if rt.registry == nil {
		return nil
	}
	return rt.registry.All()
}

// ProvideService publishes a named service instance so sibling plugins or
// downstream custom distros can retrieve it without global singletons.
func (rt Runtime) ProvideService(key string, svc any) {
	if rt.registry != nil {
		rt.registry.ProvideService(key, svc)
	}
}

// Service retrieves a named service published via ProvideService.
func (rt Runtime) Service(key string) (any, bool) {
	if rt.registry == nil {
		return nil, false
	}
	return rt.registry.Service(key)
}

// LookupPlugin retrieves a sibling plugin by ID and asserts it to T.
func LookupPlugin[T any](rt Runtime, id string) (T, bool) {
	var zero T
	p, ok := rt.Plugin(id)
	if !ok {
		return zero, false
	}
	typed, ok := p.(T)
	return typed, ok
}

// LookupService retrieves a published typed service by key.
func LookupService[T any](rt Runtime, key string) (T, bool) {
	var zero T
	v, ok := rt.Service(key)
	if !ok {
		return zero, false
	}
	typed, ok := v.(T)
	return typed, ok
}
