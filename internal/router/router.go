// Package router selects an executor address.
//
// APP_ROUND increments the shared Redis key route:app:{appName}:rr, so every
// job in the app consumes the same cursor. JOB_ROUND uses route:job:{jobId}:rr,
// which means the first fire of every job starts at the same index.
// Addresses are sorted before the modulo so every replica agrees.
//
// FAILOVER and BUSYOVER are not single-address picks. The scheduler probes
// the sorted list. Busyover is the BUSYOVER walk: first idle address wins.
package router

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/roundjob/roundjob/internal/job"
	"github.com/roundjob/roundjob/internal/redisstate"
)

// ErrNoExecutor means the app has no live address.
var ErrNoExecutor = errors.New("no live executor")

// ErrNoIdle means at least one executor answered idleBeat and none reported this job idle.
var ErrNoIdle = errors.New("no idle executor (busyover)")

// ErrNoLive means every idleBeat failed before an executor returned a business code.
var ErrNoLive = errors.New("no live executor (busyover)")

// Counter is the Redis INCR used by round-robin strategies.
type Counter interface {
	Incr(ctx context.Context, key string) (int64, error)
}

// SortAddresses returns a copy ordered lexicographically.
func SortAddresses(addrs []string) []string {
	out := append([]string(nil), addrs...)
	sort.Strings(out)
	return out
}

// Pick chooses one address for APP_ROUND, JOB_ROUND, and RANDOM.
// FAILOVER heartbeats in the scheduler. BUSYOVER uses Busyover.
func Pick(ctx context.Context, c Counter, strategy, appName string, jobID int64, addrs []string) (addr string, cursor int64, err error) {
	sorted := SortAddresses(addrs)
	if len(sorted) == 0 {
		return "", 0, ErrNoExecutor
	}
	switch strategy {
	case job.RouteAppRound:
		cursor, err = c.Incr(ctx, redisstate.AppRouteKey(appName))
		if err != nil {
			return "", 0, err
		}
		return sorted[index(cursor, len(sorted))], cursor, nil
	case job.RouteJobRound:
		cursor, err = c.Incr(ctx, redisstate.JobRouteKey(jobID))
		if err != nil {
			return "", 0, err
		}
		return sorted[index(cursor, len(sorted))], cursor, nil
	case job.RouteRandom:
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(sorted))))
		if err != nil {
			return "", 0, err
		}
		return sorted[n.Int64()], 0, nil
	default:
		return "", 0, fmt.Errorf("strategy %q is not a single-address pick", strategy)
	}
}

// IdleProbe is one address's answer to "is this job idle?".
type IdleProbe struct {
	// Idle is true only when the executor accepted the idle check.
	Idle bool
	// Answered is true when the executor returned a business code.
	// Transport failures leave it false.
	Answered bool
	Note     string
	Err      error
}

// IdleCheck probes one address. BUSYOVER calls it in lexicographic order.
type IdleCheck func(addr string) IdleProbe

// Busyover returns the first sorted address whose check reports this job idle.
// A busy answer or a transport error skips that address. The walk stops when
// ctx is cancelled; an executor HTTP timeout is a skip, not a stop, as long as
// ctx itself is still active. If none are idle, the error is ErrNoIdle when any
// executor answered and ErrNoLive when every probe failed in transit.
func Busyover(ctx context.Context, addrs []string, check IdleCheck) (addr, trace string, err error) {
	sorted := SortAddresses(addrs)
	if len(sorted) == 0 {
		return "", "", ErrNoExecutor
	}
	if check == nil {
		return "", "", fmt.Errorf("idle check is nil")
	}
	var b strings.Builder
	answeredAny := false
	for _, addr := range sorted {
		if err := ctx.Err(); err != nil {
			return "", b.String(), err
		}
		p := check(addr)
		if p.Err != nil {
			fmt.Fprintf(&b, "%s idleBeat failed: %s\n", addr, oneLine(p.Err.Error()))
			if err := ctx.Err(); err != nil {
				return "", b.String(), err
			}
			continue
		}
		note := oneLine(p.Note)
		if p.Idle {
			if note == "" {
				note = "ok"
			}
			fmt.Fprintf(&b, "%s idleBeat %s\n", addr, note)
			return addr, b.String(), nil
		}
		if p.Answered {
			answeredAny = true
		}
		if note == "" {
			if p.Answered {
				note = "busy"
			} else {
				note = "not idle"
			}
		}
		fmt.Fprintf(&b, "%s idleBeat %s\n", addr, note)
	}
	if answeredAny {
		return "", b.String(), ErrNoIdle
	}
	return "", b.String(), ErrNoLive
}

// oneLine collapses breaks and keeps a valid UTF-8 prefix. A mid-rune cut, or
// a non-UTF-8 executor note, would otherwise fail the PostgreSQL log write.
func oneLine(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.TrimSpace(s)
	return clipUTF8(s, 200)
}

func clipUTF8(s string, n int) string {
	if n <= 0 || s == "" {
		return ""
	}
	s = strings.ToValidUTF8(s, "\uFFFD")
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// Index maps a 1-based INCR value onto a sorted address list.
func index(cursor int64, n int) int {
	if n <= 0 {
		return 0
	}
	if cursor <= 0 {
		cursor = 1
	}
	return int((cursor - 1) % int64(n))
}
