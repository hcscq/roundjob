package plugin

// Migration defines a single idempotent PostgreSQL DDL script owned by a plugin.
// Core records applied versions as "plugin:{pluginId}:{version}" in schema_migrations.
type Migration struct {
	Version string
	SQL     string
}

// MigrationProvider is implemented by plugins that own dedicated tables (prefer p_{id}_* prefixes).
type MigrationProvider interface {
	Migrations() []Migration
}
