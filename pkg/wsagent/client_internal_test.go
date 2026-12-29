package wsagent

import (
	"errors"
	"sync/atomic"
	"testing"
)

func TestSetSessionSenderFailureCancelsSessionAndPreservesPending(t *testing.T) {
	c := NewClient(Config{NodeID: "internal-node"})
	_ = c.sendRunFrame(FrameLogBatch, "", LogBatchPayload{LogID: 101, Lines: []string{"l1"}})
	_ = c.sendRunFrame(FrameRunResult, "", RunResultPayload{LogID: 102, HandleCode: 200})

	var cancelled atomic.Bool
	ss := &sessionSender{
		send: func(ft FrameType, _ string, _ any) error {
			if ft == FrameRunResult {
				return errors.New("broken pipe")
			}
			return nil
		},
		cancel: func() { cancelled.Store(true) },
	}

	if err := c.setSessionSender(ss); err == nil {
		t.Fatal("expected setSessionSender to return error when pending FrameRunResult flush fails")
	}
	if !cancelled.Load() {
		t.Fatal("expected setSessionSender flush failure to invoke session cancel immediately")
	}
	c.sendMu.Lock()
	active := c.activeSender
	remLogs := len(c.pendingLogs)
	remResults := len(c.pendingResults)
	c.sendMu.Unlock()
	if active != nil {
		t.Fatal("expected activeSender cleared on flush failure")
	}
	if remLogs != 0 || remResults != 1 {
		t.Fatalf("expected pendingLogs=0 and pendingResults=1 preserved, got logs=%d results=%d", remLogs, remResults)
	}
}
