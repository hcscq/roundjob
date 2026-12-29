// Package store is the authoritative persistence contract.
// PostgreSQL is the production implementation. An in-memory implementation
// exists so scheduler and API tests can run without a database.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const ServiceKeyRepo = "roundjob.internal.store.repository"

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
	ErrInUse    = errors.New("in use")
)

// EffectiveExecutorType returns the normalized executor type, defaulting to "xxl".
func EffectiveExecutorType(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "xxl"
	}
	return s
}

// PluginMigration represents a single plugin-owned schema migration.
type PluginMigration struct {
	PluginID string
	Version  string
	SQL      string
}

// User is an operator account. PasswordHash is never serialized to the console.
type User struct {
	ID              int64     `json:"id"`
	Username        string    `json:"username"`
	PasswordHash    string    `json:"-"`
	Role            string    `json:"role"`
	Provider        string    `json:"provider"`
	ExternalSubject string    `json:"externalSubject,omitempty"`
	DisplayName     string    `json:"displayName,omitempty"`
	IsActive        bool      `json:"isActive"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// App is an executor group keyed by AppName.
// AddressType 0 discovers instances dynamically.
// AddressType 1 uses AddressList (comma-separated), which does not expire.
type App struct {
	ID           int64     `json:"id"`
	AppName      string    `json:"appName"`
	Title        string    `json:"title"`
	ExecutorType string    `json:"executorType"`
	AddressType  int       `json:"addressType"`
	AddressList  string    `json:"addressList"`
	SortOrder    int       `json:"sortOrder"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// Job is one scheduled task. Cron is a Quartz expression with seconds.
type Job struct {
	ID              int64           `json:"id"`
	AppName         string          `json:"appName"`
	ExecutorType    string          `json:"executorType"`
	JobDesc         string          `json:"jobDesc"`
	Cron            string          `json:"cron"`
	RouteStrategy   string          `json:"routeStrategy"`
	BlockStrategy   string          `json:"blockStrategy"`
	ExecutorHandler string          `json:"executorHandler"`
	ExecutorParam   string          `json:"executorParam"`
	ExecutorTimeout int             `json:"executorTimeout"`
	FailRetryCount  int             `json:"failRetryCount"`
	GlueType        string          `json:"glueType"`
	MisfireStrategy string          `json:"misfireStrategy"`
	ParamsSchema    json.RawMessage `json:"paramsSchema,omitempty"`
	PolicyJSON      json.RawMessage `json:"policyJson,omitempty"`
	Enabled         bool            `json:"enabled"`
	Author          string          `json:"author"`
	AlarmEmail      string          `json:"alarmEmail"`
	CreatedAt       time.Time       `json:"createdAt"`
	UpdatedAt       time.Time       `json:"updatedAt"`
}

// JobLog is one trigger attempt. (JobID, TriggerTimeMs) is unique.
type JobLog struct {
	ID              int64      `json:"id"`
	JobID           int64      `json:"jobId"`
	AppName         string     `json:"appName"`
	ExecutorType    string     `json:"executorType"`
	TriggeredBy     string     `json:"triggeredBy,omitempty"`
	ExecutorAddress string     `json:"executorAddress"`
	ExecutorHandler string     `json:"executorHandler"`
	ExecutorParam   string     `json:"executorParam"`
	ExecutorTimeout int        `json:"executorTimeout"`
	TriggerTime     time.Time  `json:"triggerTime"`
	TriggerTimeMs   int64      `json:"triggerTimeMs"`
	TriggerCode     int        `json:"triggerCode"`
	TriggerMsg      string     `json:"triggerMsg"`
	HandleTime      *time.Time `json:"handleTime,omitempty"`
	HandleCode      int        `json:"handleCode"`
	HandleMsg       string     `json:"handleMsg"`
	RouteStrategy   string     `json:"routeStrategy"`
	Attempt         int        `json:"attempt"`
	CreatedAt       time.Time  `json:"createdAt"`
}

// UserGrant binds dynamic resource-level permissions and parameter guardrails
// to a specific authentication provider and subject.
type UserGrant struct {
	ID              int64           `json:"id"`
	Provider        string          `json:"provider"`
	Subject         string          `json:"subject"`
	PluginID        string          `json:"pluginId"`
	AppPattern      string          `json:"appPattern"`
	JobPattern      string          `json:"jobPattern"`
	Actions         json.RawMessage `json:"actions"`
	ParamBoundsJSON json.RawMessage `json:"paramBoundsJson"`
	Enabled         bool            `json:"enabled"`
	ExpiresAt       *time.Time      `json:"expiresAt,omitempty"`
	Note            string          `json:"note,omitempty"`
	CreatedBy       string          `json:"createdBy,omitempty"`
	CreatedAt       time.Time       `json:"createdAt"`
	UpdatedAt       time.Time       `json:"updatedAt"`
}

// AuditLog records privileged mutations, triggers, retries, kills, and permission changes.
type AuditLog struct {
	ID           int64           `json:"id"`
	OccurredAt   time.Time       `json:"occurredAt"`
	ActorSubject string          `json:"actorSubject"`
	ActorRole    string          `json:"actorRole"`
	Action       string          `json:"action"`
	ResourceType string          `json:"resourceType"`
	ResourceID   string          `json:"resourceId"`
	PluginID     string          `json:"pluginId,omitempty"`
	AppName      string          `json:"appName,omitempty"`
	Outcome      string          `json:"outcome"`
	BeforeJSON   json.RawMessage `json:"beforeJson,omitempty"`
	AfterJSON    json.RawMessage `json:"afterJson,omitempty"`
	Detail       string          `json:"detail,omitempty"`
	ClientIP     string          `json:"clientIp,omitempty"`
	RequestID    string          `json:"requestId,omitempty"`
	InstanceID   string          `json:"instanceId,omitempty"`
}

// AuditFilter pages audit log queries.
type AuditFilter struct {
	ActorSubject string
	Action       string
	ResourceType string
	AppName      string
	Outcome      string
	StartTime    *time.Time
	EndTime      *time.Time
	Page         int
	PageSize     int
}

// LogFilter pages scheduling logs.
type LogFilter struct {
	JobID       int64
	AppName     string
	Status      string // "", "running", "success", "failed"
	TriggerCode *int
	HandleCode  *int
	StartTime   *time.Time
	EndTime     *time.Time
	Page        int
	PageSize    int
}

// JobTrendQuery specifies the window and bucket granularity for per-job execution trend metrics.
type JobTrendQuery struct {
	JobID       int64
	From        time.Time      // inclusive (UTC)
	To          time.Time      // exclusive (UTC)
	Granularity string         // "hour" | "day"
	Timezone    string         // valid IANA timezone name, e.g. "Asia/Shanghai" or "UTC"
	Location    *time.Location // matching Timezone
}

// JobTrendSummary holds overall counts and latency metrics across the queried range.
type JobTrendSummary struct {
	TotalCount         int      `json:"totalCount"`
	SuccessCount       int      `json:"successCount"`
	FailedCount        int      `json:"failedCount"`
	RunningCount       int      `json:"runningCount"`
	TimeoutCount       int      `json:"timeoutCount"`
	TriggerFailedCount int      `json:"triggerFailedCount"`
	HandleFailedCount  int      `json:"handleFailedCount"`
	SuccessRate        *float64 `json:"successRate"`
	CompletedCount     int      `json:"completedCount"`
	AvgDurationMs      *float64 `json:"avgDurationMs"`
	P50DurationMs      *float64 `json:"p50DurationMs"`
	P95DurationMs      *float64 `json:"p95DurationMs"`
	MaxDurationMs      *float64 `json:"maxDurationMs"`
	MinDurationMs      *float64 `json:"minDurationMs"`
}

// JobTrendBucket holds execution counts and latency percentiles for one time bucket.
type JobTrendBucket struct {
	BucketStart        time.Time `json:"bucketStart"`
	BucketEnd          time.Time `json:"bucketEnd"`
	Label              string    `json:"label"`
	TotalCount         int       `json:"totalCount"`
	SuccessCount       int       `json:"successCount"`
	FailedCount        int       `json:"failedCount"`
	RunningCount       int       `json:"runningCount"`
	TimeoutCount       int       `json:"timeoutCount"`
	TriggerFailedCount int       `json:"triggerFailedCount"`
	HandleFailedCount  int       `json:"handleFailedCount"`
	CompletedCount     int       `json:"completedCount"`
	AvgDurationMs      *float64  `json:"avgDurationMs"`
	P50DurationMs      *float64  `json:"p50DurationMs"`
	P95DurationMs      *float64  `json:"p95DurationMs"`
	MaxDurationMs      *float64  `json:"maxDurationMs"`
	MinDurationMs      *float64  `json:"minDurationMs"`
}

// JobTrendResult is the store output of JobTrend.
type JobTrendResult struct {
	Summary JobTrendSummary  `json:"summary"`
	Buckets []JobTrendBucket `json:"buckets"`
}

// Cluster is a Kubernetes connection reference.
// KubeconfigPath is a filesystem path. Tokens and certificate data are not columns.
type Cluster struct {
	ID                 int64     `json:"id"`
	Name               string    `json:"name"`
	APIServer          string    `json:"apiServer"`
	KubeconfigPath     string    `json:"kubeconfigPath"`
	InCluster          bool      `json:"inCluster"`
	NamespaceAllowlist string    `json:"namespaceAllowlist"`
	CreatedAt          time.Time `json:"createdAt"`
	UpdatedAt          time.Time `json:"updatedAt"`
}

// Stats is the console summary for one scheduler process plus shared rows.
type Stats struct {
	Apps        int `json:"apps"`
	Jobs        int `json:"jobs"`
	EnabledJobs int `json:"enabledJobs"`
	Triggers24h int `json:"triggers24h"`
	Failures24h int `json:"failures24h"`
}

// Repository is implemented by PostgreSQL and the in-memory test store.
type Repository interface {
	Migrate(ctx context.Context) error
	MigratePlugins(ctx context.Context, migrations []PluginMigration) error
	Ping(ctx context.Context) error

	CountUsers(ctx context.Context) (int, error)
	CreateUser(ctx context.Context, username, passwordHash, role string) error
	GetUser(ctx context.Context, username string) (User, error)
	GetUserByID(ctx context.Context, id int64) (User, error)
	GetUserByIdentity(ctx context.Context, provider, subject string) (User, error)
	ListUsers(ctx context.Context) ([]User, error)
	UpdateUserRoleAndStatus(ctx context.Context, id int64, role string, isActive bool) (User, error)
	UpsertExternalUser(ctx context.Context, provider, externalSub, username, displayName, defaultRole string) (User, error)
	HasPermission(ctx context.Context, role, permission string) (bool, error)

	CreateGrant(ctx context.Context, g UserGrant) (UserGrant, error)
	UpdateGrant(ctx context.Context, g UserGrant) (UserGrant, error)
	DeleteGrant(ctx context.Context, id int64) error
	GetGrant(ctx context.Context, id int64) (UserGrant, error)
	ListGrants(ctx context.Context, provider, subject string) ([]UserGrant, error)
	ListActiveGrantsForPrincipal(ctx context.Context, provider, subject string, nowUTC time.Time) ([]UserGrant, error)

	InsertAuditLog(ctx context.Context, a AuditLog) (AuditLog, error)
	ListAuditLogs(ctx context.Context, f AuditFilter) ([]AuditLog, int, error)

	CreateApp(ctx context.Context, a App) (App, error)
	UpdateApp(ctx context.Context, a App) (App, error)
	DeleteApp(ctx context.Context, name string) error
	GetApp(ctx context.Context, name string) (App, error)
	ListApps(ctx context.Context) ([]App, error)

	CreateJob(ctx context.Context, j Job) (Job, error)
	UpdateJob(ctx context.Context, j Job) (Job, error)
	DeleteJob(ctx context.Context, id int64) error
	GetJob(ctx context.Context, id int64) (Job, error)
	ListJobs(ctx context.Context, appName string, page, pageSize int) ([]Job, int, error)
	ListEnabledJobs(ctx context.Context) ([]Job, error)
	SetJobEnabled(ctx context.Context, id int64, enabled bool) error

	InsertLog(ctx context.Context, l JobLog) (JobLog, error)
	UpdateTriggerResult(ctx context.Context, id int64, address string, code int, msg string) error
	UpdateHandleResult(ctx context.Context, id int64, code int, msg string, when time.Time) error
	GetLog(ctx context.Context, id int64) (JobLog, error)
	ListLogs(ctx context.Context, f LogFilter) ([]JobLog, int, error)
	MarkTimeouts(ctx context.Context, now, staleBefore time.Time) (handleTimeouts, staleTriggers int, err error)
	CountActiveJobLogs(ctx context.Context, jobID int64) (int, error)
	ListActiveLogsByExecutorType(ctx context.Context, executorType string) ([]JobLog, error)
	JobTrend(ctx context.Context, q JobTrendQuery) (JobTrendResult, error)
	Stats(ctx context.Context, since time.Time) (Stats, error)

	CreateCluster(ctx context.Context, c Cluster) (Cluster, error)
	UpdateCluster(ctx context.Context, c Cluster) (Cluster, error)
	DeleteCluster(ctx context.Context, id int64) error
	GetCluster(ctx context.Context, id int64) (Cluster, error)
	GetClusterByName(ctx context.Context, name string) (Cluster, error)
	ListClusters(ctx context.Context) ([]Cluster, error)
	UpsertClusterByName(ctx context.Context, c Cluster) (Cluster, error)
}
