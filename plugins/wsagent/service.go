package wsagent

import (
	"context"
	"encoding/json"
	"time"

	"github.com/roundjob/roundjob/pkg/plugin"
)

const (
	// PluginID is the registered plugin ID and executor_type for plugins/wsagent.
	PluginID = "wsagent"
	// ServiceKey is used with plugin.LookupService[wsagent.Service] for sibling plugin composition.
	ServiceKey = "roundjob.plugin.wsagent.service"
)

// NodeInfo describes an agent node registered in Redis/PostgreSQL.
type NodeInfo struct {
	NodeID       string            `json:"nodeId"`
	AppName      string            `json:"appName"`
	PodID        string            `json:"podId"`
	Hostname     string            `json:"hostname,omitempty"`
	OS           string            `json:"os,omitempty"`
	Arch         string            `json:"arch,omitempty"`
	Version      string            `json:"version,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
	Handlers     []string          `json:"handlers,omitempty"`
	Capabilities map[string]any    `json:"capabilities,omitempty"`
	ActiveLogIDs []int64           `json:"activeLogIds,omitempty"`
	Status       string            `json:"status"`
	ConnectedAt  time.Time         `json:"connectedAt"`
	LastSeenAt   time.Time         `json:"lastSeenAt"`
	TTLSeconds   int64             `json:"ttlSeconds,omitempty"`
}

// HeartbeatEvent is delivered to sibling plugin OnHeartbeat subscribers.
type HeartbeatEvent struct {
	Node         NodeInfo       `json:"node"`
	Metrics      map[string]any `json:"metrics,omitempty"`
	ActiveLogIDs []int64        `json:"activeLogIds,omitempty"`
	ReceivedAt   time.Time      `json:"receivedAt"`
}

// RunFinishedEvent is delivered to sibling plugin OnRunFinished subscribers
// both on normal completion and when an orphan execution is reaped.
type RunFinishedEvent struct {
	LogID      int64     `json:"logId"`
	JobID      int64     `json:"jobId"`
	NodeID     string    `json:"nodeId"`
	HandleCode int       `json:"handleCode"`
	HandleMsg  string    `json:"handleMsg"`
	Orphaned   bool      `json:"orphaned"`
	FinishedAt time.Time `json:"finishedAt"`
}

// Service is the public Go service interface exposed by plugins/wsagent via Runtime.ProvideService
// so downstream sibling plugins can reuse outbound WS connections and multi-replica Redis routing.
type Service interface {
	SendRPC(ctx context.Context, nodeID, method string, payload json.RawMessage) (json.RawMessage, error)
	DispatchToNode(ctx context.Context, nodeID string, req plugin.DispatchRequest) (plugin.DispatchResult, error)
	KillOnNode(ctx context.Context, nodeID string, req plugin.KillRequest) (plugin.KillResult, error)
	BeatNode(ctx context.Context, nodeID string) error
	ListNodes(ctx context.Context, appName string) ([]NodeInfo, error)
	GetNode(ctx context.Context, nodeID string) (NodeInfo, bool, error)
	OnHeartbeat(fn func(HeartbeatEvent)) (unsubscribe func())
	OnRunFinished(fn func(RunFinishedEvent)) (unsubscribe func())
}
