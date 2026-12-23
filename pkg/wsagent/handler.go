package wsagent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// TaskContext provides execution parameters and structured real-time logging
// to an agent task handler.
type TaskContext struct {
	JobID   int64
	LogID   int64
	AppName string
	Handler string
	Params  string
	Timeout time.Duration

	logFn func(string)
}

// Log appends a log line to the execution's real-time stream.
func (tc *TaskContext) Log(line string) {
	if tc == nil || tc.logFn == nil {
		return
	}
	tc.logFn(strings.TrimRight(line, "\r\n"))
}

// Logf formats and appends a log line to the execution's real-time stream.
func (tc *TaskContext) Logf(format string, args ...any) {
	if tc == nil || tc.logFn == nil {
		return
	}
	tc.Log(fmt.Sprintf(format, args...))
}

// HandlerFunc executes a dispatched RoundJob task until completion or context cancellation.
type HandlerFunc func(ctx context.Context, tc *TaskContext) error

// RPCHandlerFunc handles a synchronous control-plane RPC request targeting this agent node.
type RPCHandlerFunc func(ctx context.Context, payload json.RawMessage) (json.RawMessage, error)
