package app

import (
	"io/fs"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"

	"github.com/roundjob/roundjob/pkg/auth"
	"github.com/roundjob/roundjob/pkg/plugin"
)

type options struct {
	cfg                      *Config
	plugins                  []plugin.Plugin
	disableRegisteredPlugins bool
	authProvider             auth.Provider
	webFS                    fs.FS
	logger                   *slog.Logger
	metricsReg               *prometheus.Registry
	pgPool                   *pgxpool.Pool
	redisClient              *redis.Client
	inMemoryStore            bool
}

// Option customizes an embedded RoundJob App.
type Option func(*options)

// WithConfig supplies explicit process configuration instead of LoadConfig().
func WithConfig(cfg Config) Option {
	return func(o *options) {
		c := cfg
		o.cfg = &c
	}
}

// WithPlugin registers or overrides a plugin by ID on this App instance.
func WithPlugin(p plugin.Plugin) Option {
	return func(o *options) {
		if p != nil {
			o.plugins = append(o.plugins, p)
		}
	}
}

// WithoutRegisteredPlugins prevents auto-loading plugins registered via init().
func WithoutRegisteredPlugins() Option {
	return func(o *options) {
		o.disableRegisteredPlugins = true
	}
}

// WithAuthProvider injects a custom AuthProvider instance.
func WithAuthProvider(p auth.Provider) Option {
	return func(o *options) {
		o.authProvider = p
	}
}

// WithWebFS replaces the embedded web console static filesystem.
func WithWebFS(fsys fs.FS) Option {
	return func(o *options) {
		o.webFS = fsys
	}
}

// WithLogger overrides the structured logger.
func WithLogger(logger *slog.Logger) Option {
	return func(o *options) {
		o.logger = logger
	}
}

// WithMetricsRegistry attaches RoundJob metrics to an existing Prometheus registry.
func WithMetricsRegistry(reg *prometheus.Registry) Option {
	return func(o *options) {
		o.metricsReg = reg
	}
}

// WithPGPool uses a caller-managed PostgreSQL connection pool.
func WithPGPool(pool *pgxpool.Pool) Option {
	return func(o *options) {
		o.pgPool = pool
	}
}

// WithRedisClient uses a caller-managed Redis client.
func WithRedisClient(rdb *redis.Client) Option {
	return func(o *options) {
		o.redisClient = rdb
	}
}

// WithInMemoryStore uses the in-memory repository instead of PostgreSQL (primarily for tests).
func WithInMemoryStore() Option {
	return func(o *options) {
		o.inMemoryStore = true
	}
}
