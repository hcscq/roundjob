// Package store is the authoritative persistence contract.
// PostgreSQL is the production implementation. An in-memory implementation
// exists so scheduler and API tests can run without a database.
package store

import (
	"context"
	"errors"
	"time"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
	ErrInUse    = errors.New("in use")
	// ErrInvalidReference is a child row whose parent does not exist.
	// Deleting a parent that still has children is ErrInUse, not this error.
	ErrInvalidReference = errors.New("invalid reference")
	// ErrTerminal is a job log whose handle result is already final.
	// A later callback must not overwrite it.
	ErrTerminal = errors.New("terminal state")
	// ErrLastAdmin is a delete or demotion that would leave no ADMIN.
	ErrLastAdmin = errors.New("last admin")
)

// User is an operator account. PasswordHash is never serialized to the console.
type User struct {
	ID           int64     `json:"id"`
	Username     string    `json:"username"`
	PasswordHash string    `json:"-"`
	Role         string    `json:"role"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// App is an executor group keyed by the XXL-JOB AppName.
// AddressType 0 discovers instances from the Redis registry.
// AddressType 1 uses AddressList (comma-separated), which does not expire.
type App struct {
	ID          int64  `json:"id"`
	AppName     string `json:"appName"`
	Title       string `json:"title"`
	AddressType int    `json:"addressType"`
	AddressList string `json:"addressList"`
	// TriggerPath is the executor trigger path for this app.
	// Empty inherits ROUNDJOB_EXECUTOR_TRIGGER_PATH. "/run" is xxl-job 2.x.
	// "/trigger" is xxl-job-core 3.5.0. Any other absolute path is allowed.
	TriggerPath string    `json:"triggerPath"`
	SortOrder   int       `json:"sortOrder"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Job is one scheduled task. Cron is a Quartz expression with seconds.
type Job struct {
	ID              int64     `json:"id"`
	AppName         string    `json:"appName"`
	JobDesc         string    `json:"jobDesc"`
	Cron            string    `json:"cron"`
	RouteStrategy   string    `json:"routeStrategy"`
	BlockStrategy   string    `json:"blockStrategy"`
	ExecutorHandler string    `json:"executorHandler"`
	ExecutorParam   string    `json:"executorParam"`
	ExecutorTimeout int       `json:"executorTimeout"`
	FailRetryCount  int       `json:"failRetryCount"`
	GlueType        string    `json:"glueType"`
	MisfireStrategy string    `json:"misfireStrategy"`
	Enabled         bool      `json:"enabled"`
	Author          string    `json:"author"`
	AlarmEmail      string    `json:"alarmEmail"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// JobLog is one trigger attempt. (JobID, TriggerTimeMs) is unique.
type JobLog struct {
	ID              int64      `json:"id"`
	JobID           int64      `json:"jobId"`
	AppName         string     `json:"appName"`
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

// LogFilter pages scheduling logs.
type LogFilter struct {
	JobID       int64
	AppName     string
	TriggerCode *int
	HandleCode  *int
	Page        int
	PageSize    int
}

// Cluster is a Kubernetes connection reference.
// KubeconfigPath is a filesystem path. Tokens and certificate data are not columns.
// The HTTP API does not serialize KubeconfigPath; handlers return a redacted view.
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
	Ping(ctx context.Context) error

	CountUsers(ctx context.Context) (int, error)
	CreateUser(ctx context.Context, username, passwordHash, role string) error
	GetUser(ctx context.Context, username string) (User, error)
	GetUserByID(ctx context.Context, id int64) (User, error)
	ListUsers(ctx context.Context) ([]User, error)
	// UpdateUser changes role and, when passwordHash is not empty, the password.
	// Demoting the last ADMIN returns ErrLastAdmin.
	UpdateUser(ctx context.Context, id int64, passwordHash, role string) (User, error)
	// DeleteUser removes the account. Deleting the last ADMIN returns ErrLastAdmin.
	DeleteUser(ctx context.Context, id int64) error
	HasPermission(ctx context.Context, role, permission string) (bool, error)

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
	// UpdateTriggerResult stores the trigger outcome and the attempt that produced it.
	// attempt is the 1-based try count, including failRetryCount retries.
	UpdateTriggerResult(ctx context.Context, id int64, address string, code int, msg string, attempt int) error
	UpdateHandleResult(ctx context.Context, id int64, code int, msg string, when time.Time) error
	GetLog(ctx context.Context, id int64) (JobLog, error)
	ListLogs(ctx context.Context, f LogFilter) ([]JobLog, int, error)
	// MarkTimeouts closes open rows.
	// handleTimeouts are executions past executor_timeout (handle code 502).
	// staleTriggers are rows still at trigger_code 0 and handle_code 0.
	MarkTimeouts(ctx context.Context, now, staleBefore time.Time) (handleTimeouts, staleTriggers []JobLog, err error)
	// PurgeLogs deletes logs whose trigger_time is strictly before the cutoff.
	// It removes a bounded batch so one sweep cannot hold a long lock.
	// The next sweep continues. A zero or negative cutoff is not used by the scheduler.
	PurgeLogs(ctx context.Context, before time.Time) (int, error)
	Stats(ctx context.Context, since time.Time) (Stats, error)

	CreateCluster(ctx context.Context, c Cluster) (Cluster, error)
	UpdateCluster(ctx context.Context, c Cluster) (Cluster, error)
	DeleteCluster(ctx context.Context, id int64) error
	GetCluster(ctx context.Context, id int64) (Cluster, error)
	GetClusterByName(ctx context.Context, name string) (Cluster, error)
	ListClusters(ctx context.Context) ([]Cluster, error)
	// UpsertClusterByName inserts c when name is new and leaves an existing row
	// unchanged, including a console-edited namespace allow-list. Concurrent
	// replicas must not observe ErrConflict: the loser reads the winner's row.
	UpsertClusterByName(ctx context.Context, c Cluster) (Cluster, error)
}

// NormalizePage clamps list paging so callers and stores agree.
// page below 1 becomes 1. pageSize below 1 becomes 20. pageSize above 100
// becomes 100.
func NormalizePage(page, pageSize int) (int, int) {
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
