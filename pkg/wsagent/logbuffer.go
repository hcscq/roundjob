package wsagent

import (
	"strings"
	"sync"
	"time"
)

type logBatcher struct {
	logID    int64
	maxLines int
	maxBytes int
	emit     func(LogBatchPayload) error

	sendMu  sync.Mutex
	nextSeq int64

	bufMu    sync.Mutex
	lines    []string
	bufBytes int
	closed   bool

	stopCh chan struct{}
	doneCh chan struct{}
}

func newLogBatcher(logID int64, flushInterval time.Duration, maxLines, maxBytes int, emit func(LogBatchPayload) error) *logBatcher {
	if flushInterval <= 0 {
		flushInterval = 200 * time.Millisecond
	}
	if maxLines <= 0 {
		maxLines = 50
	}
	if maxBytes <= 0 {
		maxBytes = 32 * 1024
	}
	b := &logBatcher{
		logID:    logID,
		maxLines: maxLines,
		maxBytes: maxBytes,
		emit:     emit,
		nextSeq:  1,
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	go b.loop(flushInterval)
	return b
}

func (b *logBatcher) loop(interval time.Duration) {
	defer close(b.doneCh)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-b.stopCh:
			return
		case <-t.C:
			b.flush()
		}
	}
}

// Append buffers a log line and triggers an immediate flush when batch limits are reached.
func (b *logBatcher) Append(line string) {
	clean := strings.TrimRight(line, "\r\n")
	b.bufMu.Lock()
	if b.closed {
		b.bufMu.Unlock()
		return
	}
	b.lines = append(b.lines, clean)
	b.bufBytes += len(clean) + 1
	shouldFlush := len(b.lines) >= b.maxLines || b.bufBytes >= b.maxBytes
	b.bufMu.Unlock()

	if shouldFlush {
		b.flush()
	}
}

func (b *logBatcher) flush() {
	b.sendMu.Lock()
	defer b.sendMu.Unlock()

	b.bufMu.Lock()
	if len(b.lines) == 0 {
		b.bufMu.Unlock()
		return
	}
	batch := b.lines
	b.lines = nil
	b.bufBytes = 0
	seq := b.nextSeq
	b.nextSeq++
	b.bufMu.Unlock()

	if b.emit != nil {
		_ = b.emit(LogBatchPayload{
			LogID: b.logID,
			Seq:   seq,
			Lines: batch,
		})
	}
}

// FlushAndClose stops the background ticker, waits for it to exit, and synchronously
// flushes any remaining buffered lines before RunResult is sent.
func (b *logBatcher) FlushAndClose() {
	b.bufMu.Lock()
	if b.closed {
		b.bufMu.Unlock()
		<-b.doneCh
		return
	}
	b.closed = true
	b.bufMu.Unlock()

	close(b.stopCh)
	<-b.doneCh
	b.flush()
}
