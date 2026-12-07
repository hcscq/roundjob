// Package router selects an executor address.
//
// APP_ROUND increments the shared Redis key route:app:{appName}:rr, so every
// job in the app consumes the same cursor. JOB_ROUND uses route:job:{jobId}:rr,
// which means the first fire of every job starts at the same index.
// Addresses are sorted before the modulo so every replica agrees.
package router

import (
	"context"
	"crypto/rand"
	"fmt"
	"math/big"
	"sort"

	"github.com/roundjob/roundjob/internal/job"
	"github.com/roundjob/roundjob/internal/redisstate"
)

// ErrNoExecutor means the app has no live address.
var ErrNoExecutor = fmt.Errorf("no live executor")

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

// Pick chooses one address. FAILOVER is not handled here: the scheduler
// heartbeats addresses in sorted order and then calls /run.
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
