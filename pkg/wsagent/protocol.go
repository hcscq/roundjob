// Package wsagent provides the wire protocol and reconnect-capable WebSocket client SDK
// for outbound agent nodes connecting to RoundJob control planes across NAT/firewalls.
package wsagent

import (
	"encoding/json"
	"fmt"
	"time"
)

// FrameType identifies the kind of control, execution, or log message on a WebSocket connection.
type FrameType string

const (
	FrameRegister     FrameType = "register"
	FrameRegisterAck  FrameType = "register_ack"
	FrameHeartbeat    FrameType = "heartbeat"
	FrameHeartbeatAck FrameType = "heartbeat_ack"
	FrameDispatch     FrameType = "dispatch"
	FrameDispatchAck  FrameType = "dispatch_ack"
	FrameKill         FrameType = "kill"
	FrameKillAck      FrameType = "kill_ack"
	FrameBeat         FrameType = "beat"
	FrameBeatAck      FrameType = "beat_ack"
	FrameRPCRequest   FrameType = "rpc_req"
	FrameRPCResponse  FrameType = "rpc_resp"
	FrameLogBatch     FrameType = "log_batch"
	FrameRunResult    FrameType = "run_result"
)

// Envelope is the top-level JSON WebSocket frame.
type Envelope struct {
	Type    FrameType       `json:"type"`
	ReqID   string          `json:"reqId,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// EncodeEnvelope serializes a typed frame envelope into JSON bytes.
func EncodeEnvelope(frameType FrameType, reqID string, payload any) ([]byte, error) {
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("marshal %s payload: %w", frameType, err)
		}
		raw = b
	}
	return json.Marshal(Envelope{
		Type:    frameType,
		ReqID:   reqID,
		Payload: raw,
	})
}

// DecodePayload unmarshals a frame payload into T.
func DecodePayload[T any](raw json.RawMessage) (T, error) {
	var zero T
	if len(raw) == 0 {
		return zero, nil
	}
	if err := json.Unmarshal(raw, &zero); err != nil {
		return zero, err
	}
	return zero, nil
}

// RegisterPayload is sent by an agent immediately after connecting to identify its capabilities.
type RegisterPayload struct {
	NodeID       string            `json:"nodeId"`
	AppName      string            `json:"appName"`
	Hostname     string            `json:"hostname,omitempty"`
	OS           string            `json:"os,omitempty"`
	Arch         string            `json:"arch,omitempty"`
	Version      string            `json:"version,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
	Handlers     []string          `json:"handlers,omitempty"`
	Capabilities map[string]any    `json:"capabilities,omitempty"`
}

// RegisterAckPayload acknowledges agent registration and provides server timing hints.
type RegisterAckPayload struct {
	Accepted            bool   `json:"accepted"`
	HeartbeatIntervalMs int64  `json:"heartbeatIntervalMs,omitempty"`
	Message             string `json:"message,omitempty"`
}

// HeartbeatPayload refreshes node liveness and reports active execution log IDs.
type HeartbeatPayload struct {
	NodeID       string         `json:"nodeId"`
	Metrics      map[string]any `json:"metrics,omitempty"`
	ActiveLogIDs []int64        `json:"activeLogIds,omitempty"`
}

// HeartbeatAckPayload acknowledges a heartbeat frame with UTC server time.
type HeartbeatAckPayload struct {
	ServerTime time.Time `json:"serverTime"`
}

// DispatchPayload instructs an agent to execute a specific job handler instance.
type DispatchPayload struct {
	JobID          int64             `json:"jobId"`
	LogID          int64             `json:"logId"`
	AppName        string            `json:"appName"`
	Handler        string            `json:"handler"`
	Params         string            `json:"params"`
	TimeoutSeconds int               `json:"timeoutSeconds,omitempty"`
	TriggerTimeMs  int64             `json:"triggerTimeMs,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// DispatchAckPayload acknowledges whether the agent accepted the task for execution.
type DispatchAckPayload struct {
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
}

// KillPayload requests termination of a specific running execution identified by LogID.
type KillPayload struct {
	LogID  int64  `json:"logId"`
	JobID  int64  `json:"jobId"`
	Reason string `json:"reason,omitempty"`
}

// KillAckPayload reports whether the targeted execution was signalled for cancellation.
type KillAckPayload struct {
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
}

// BeatPayload checks point-to-point agent responsiveness for FAILOVER routing.
type BeatPayload struct {
	SentAt time.Time `json:"sentAt,omitempty"`
}

// BeatAckPayload responds to a server Beat probe.
type BeatAckPayload struct {
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}

// RPCRequestPayload invokes a custom control-plane RPC method registered on an agent node.
type RPCRequestPayload struct {
	Method  string          `json:"method"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// RPCResponsePayload returns the JSON result or error from a custom agent RPC invocation.
type RPCResponsePayload struct {
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   string          `json:"error,omitempty"`
}

// LogBatchPayload delivers buffered stdout/task log lines with a monotonic per-run sequence number.
type LogBatchPayload struct {
	LogID int64    `json:"logId"`
	Seq   int64    `json:"seq"`
	Lines []string `json:"lines"`
}

// RunResultPayload reports the terminal execution result after all log batches have flushed.
type RunResultPayload struct {
	LogID      int64     `json:"logId"`
	JobID      int64     `json:"jobId"`
	HandleCode int       `json:"handleCode"`
	HandleMsg  string    `json:"handleMsg,omitempty"`
	FinishedAt time.Time `json:"finishedAt"`
}
