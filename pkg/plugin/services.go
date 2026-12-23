package plugin

import (
	"context"
	"encoding/json"
	"time"

	"github.com/roundjob/roundjob/pkg/auth"
)

// ExecutionResult reports an asynchronous execution completion back to core.
type ExecutionResult struct {
	LogID      int64     `json:"logId"`
	HandleCode int       `json:"handleCode"`
	HandleMsg  string    `json:"handleMsg"`
	FinishedAt time.Time `json:"finishedAt"`
}

// ActiveLogSnapshot summarizes an active dispatched execution for orphan detection.
type ActiveLogSnapshot struct {
	LogID           int64     `json:"logId"`
	JobID           int64     `json:"jobId"`
	AppName         string    `json:"appName"`
	ExecutorType    string    `json:"executorType"`
	ExecutorAddress string    `json:"executorAddress"`
	TriggerTime     time.Time `json:"triggerTime"`
}

// TriggerResult summarizes an invocation of CoreServices.TriggerJob.
type TriggerResult struct {
	Skipped     bool   `json:"skipped"`
	Reason      string `json:"reason,omitempty"`
	LogID       int64  `json:"logId"`
	TriggerCode int    `json:"triggerCode"`
	TriggerMsg  string `json:"triggerMsg"`
	Target      string `json:"target"`
}

// AuditEntry describes an auditable event emitted by core or plugins.
type AuditEntry struct {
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
}

// CoreServices exposes controlled core capabilities to plugins without leaking internal packages.
type CoreServices interface {
	ReportExecutionResult(ctx context.Context, res ExecutionResult) error
	SetRegistryInstanceCount(count int)
	GetApp(ctx context.Context, appName string) (AppSnapshot, error)
	GetJob(ctx context.Context, id int64) (JobSnapshot, error)
	ListActiveLogs(ctx context.Context, executorType string) ([]ActiveLogSnapshot, error)
	TriggerJob(ctx context.Context, principal *auth.Principal, jobID int64, paramOverride *string) (TriggerResult, error)
	Authorize(ctx context.Context, principal *auth.Principal, scope auth.ResourceScope, action string) (bool, *auth.ParamBounds, error)
	AppendAudit(ctx context.Context, entry AuditEntry) error
}
