package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// ErrForbidden indicates that an executor or plugin rejected an operation due to authorization or tenancy rules.
var ErrForbidden = errors.New("forbidden")

// TargetInstance represents one routable execution target (HTTP executor or agent node).
type TargetInstance struct {
	Address    string            `json:"address"`
	TTLSeconds int64             `json:"ttlSeconds"`
	LastUnix   int64             `json:"lastUnix"`
	Static     bool              `json:"static"`
	Labels     map[string]string `json:"labels,omitempty"`
}

// AppSnapshot is a read-only copy of an App record passed to plugins.
type AppSnapshot struct {
	ID           int64  `json:"id"`
	AppName      string `json:"appName"`
	Title        string `json:"title"`
	ExecutorType string `json:"executorType"`
	AddressType  int    `json:"addressType"`
	AddressList  string `json:"addressList"`
	SortOrder    int    `json:"sortOrder"`
}

// JobSnapshot is a read-only copy of a Job record passed to plugins.
type JobSnapshot struct {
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
	PolicyJSON      json.RawMessage `json:"policyJson,omitempty"`
	Enabled         bool            `json:"enabled"`
	UpdatedAt       time.Time       `json:"updatedAt"`
}

// TargetRequest gives ExecutorProvider full context for target resolution and affinity routing.
type TargetRequest struct {
	AppName         string          `json:"appName"`
	AddressType     int             `json:"addressType"`
	ManualList      string          `json:"manualList"`
	Job             *JobSnapshot    `json:"job,omitempty"`
	EffectiveParams string          `json:"effectiveParams,omitempty"`
	PolicyJSON      json.RawMessage `json:"policyJson,omitempty"`
}

// DispatchRequest carries a single execution attempt to an ExecutorProvider.
type DispatchRequest struct {
	JobID          int64             `json:"jobId"`
	LogID          int64             `json:"logId"`
	AppName        string            `json:"appName"`
	Target         string            `json:"target"`
	Handler        string            `json:"handler"`
	Params         string            `json:"params"`
	BlockStrategy  string            `json:"blockStrategy"`
	TimeoutSeconds int               `json:"timeoutSeconds"`
	TriggerTimeMs  int64             `json:"triggerTimeMs"`
	GlueType       string            `json:"glueType"`
	GlueUpdateMs   int64             `json:"glueUpdateMs"`
	PolicyJSON     json.RawMessage   `json:"policyJson,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// DispatchResult reports the synchronous dispatch outcome (200=accepted/ok, 500=fail).
type DispatchResult struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// KillRequest identifies an execution instance to terminate.
type KillRequest struct {
	LogID   int64  `json:"logId"`
	JobID   int64  `json:"jobId"`
	AppName string `json:"appName"`
	Target  string `json:"target"`
	Reason  string `json:"reason,omitempty"`
}

// KillResult reports the termination outcome.
type KillResult struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// LogRequest specifies which execution log to fetch or stream.
type LogRequest struct {
	JobID         int64  `json:"jobId"`
	LogID         int64  `json:"logId"`
	AppName       string `json:"appName"`
	Target        string `json:"target"`
	TriggerTimeMs int64  `json:"triggerTimeMs"`
	FromLineNum   int    `json:"fromLineNum"`
	Terminal      bool   `json:"terminal,omitempty"`
	HandleCode    int    `json:"handleCode,omitempty"`
	HandleMsg     string `json:"handleMsg,omitempty"`
	TriggerCode   int    `json:"triggerCode,omitempty"`
	TriggerMsg    string `json:"triggerMsg,omitempty"`
}

// LogChunk matches the rolling executor log contract.
type LogChunk struct {
	FromLineNum int    `json:"fromLineNum"`
	ToLineNum   int    `json:"toLineNum"`
	LogContent  string `json:"logContent"`
	IsEnd       bool   `json:"isEnd"`
}

// LogEvent represents a single streaming log event for SSE delivery.
type LogEvent struct {
	Seq    int64    `json:"seq"`
	Lines  []string `json:"lines,omitempty"`
	Done   bool     `json:"done,omitempty"`
	Status string   `json:"status,omitempty"`
	Error  string   `json:"error,omitempty"`
}

// ExecutorProvider abstracts a task execution protocol (e.g. "xxl", "wsagent").
type ExecutorProvider interface {
	ExecutorType() string
	ResolveTargets(ctx context.Context, req TargetRequest) ([]TargetInstance, error)
	Beat(ctx context.Context, target string) error
	Dispatch(ctx context.Context, req DispatchRequest) (DispatchResult, error)
	Kill(ctx context.Context, req KillRequest) (KillResult, error)
	FetchLog(ctx context.Context, req LogRequest) (LogChunk, error)
}

// LogStreamProvider is an optional interface for executors that support real-time log streaming.
type LogStreamProvider interface {
	StreamLog(ctx context.Context, req LogRequest) (<-chan LogEvent, error)
}

// ExecutorInfo summarizes a registered ExecutorProvider for manifest responses.
type ExecutorInfo struct {
	Type              string `json:"type"`
	PluginID          string `json:"pluginId"`
	SupportsLogStream bool   `json:"supportsLogStream"`
}

type executorEntry struct {
	pluginID string
	provider ExecutorProvider
}

// ExecutorRegistry maps executor_type identifiers to ExecutorProvider implementations.
type ExecutorRegistry struct {
	mu      sync.RWMutex
	entries map[string]executorEntry
}

// NewExecutorRegistry constructs an empty ExecutorRegistry.
func NewExecutorRegistry() *ExecutorRegistry {
	return &ExecutorRegistry{entries: map[string]executorEntry{}}
}

// Register adds an ExecutorProvider under its ExecutorType(), failing on duplicates.
func (r *ExecutorRegistry) Register(pluginID string, ep ExecutorProvider) error {
	if ep == nil {
		return fmt.Errorf("executor provider cannot be nil")
	}
	typ := strings.TrimSpace(ep.ExecutorType())
	if typ == "" {
		return fmt.Errorf("executor type cannot be empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.entries[typ]; exists {
		return fmt.Errorf("duplicate executor type %q", typ)
	}
	r.entries[typ] = executorEntry{pluginID: pluginID, provider: ep}
	return nil
}

// Set registers or replaces an ExecutorProvider by ExecutorType().
func (r *ExecutorRegistry) Set(pluginID string, ep ExecutorProvider) error {
	if ep == nil {
		return fmt.Errorf("executor provider cannot be nil")
	}
	typ := strings.TrimSpace(ep.ExecutorType())
	if typ == "" {
		return fmt.Errorf("executor type cannot be empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries[typ] = executorEntry{pluginID: pluginID, provider: ep}
	return nil
}

// Get retrieves an ExecutorProvider by executor type.
func (r *ExecutorRegistry) Get(execType string) (ExecutorProvider, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.entries[strings.TrimSpace(execType)]
	if !ok {
		return nil, false
	}
	return e.provider, true
}

// PluginIDForType returns the owning plugin ID for execType (or execType itself as fallback).
func (r *ExecutorRegistry) PluginIDForType(execType string) string {
	t := strings.TrimSpace(execType)
	r.mu.RLock()
	defer r.mu.RUnlock()
	if e, ok := r.entries[t]; ok && e.pluginID != "" {
		return e.pluginID
	}
	return t
}

// List returns metadata for all registered ExecutorProviders sorted by type.
func (r *ExecutorRegistry) List() []ExecutorInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	types := make([]string, 0, len(r.entries))
	for k := range r.entries {
		types = append(types, k)
	}
	sort.Strings(types)
	out := make([]ExecutorInfo, 0, len(types))
	for _, typ := range types {
		e := r.entries[typ]
		_, stream := e.provider.(LogStreamProvider)
		out = append(out, ExecutorInfo{
			Type:              typ,
			PluginID:          e.pluginID,
			SupportsLogStream: stream,
		})
	}
	return out
}
