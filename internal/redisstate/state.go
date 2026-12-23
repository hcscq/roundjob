// Package redisstate keeps the ephemeral cluster state that must not live in
// the scheduler process: executor registry, trigger locks, and route cursors.
package redisstate

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Keys follow the RoundJob contract. Do not rename them without a migration note.
func InstKey(app, addr string) string { return "registry:inst:" + app + ":" + addr }
func AppKey(app string) string        { return "registry:" + app }
func LockKey(jobID, fireMs int64) string {
	return fmt.Sprintf("lock:trigger:%d:%d", jobID, fireMs)
}
func ConcurrencyLockKey(jobID int64) string {
	return fmt.Sprintf("lock:concurrency:%d", jobID)
}
func AppRouteKey(app string) string { return "route:app:" + app + ":rr" }
func JobRouteKey(jobID int64) string {
	return fmt.Sprintf("route:job:%d:rr", jobID)
}

// Instance is one live executor address.
type Instance struct {
	Address    string `json:"address"`
	TTLSeconds int64  `json:"ttlSeconds"`
	LastUnix   int64  `json:"lastUnix"`
	Static     bool   `json:"static"`
}

// State talks to one Redis database shared by every replica.
type State struct {
	rdb *redis.Client
	ttl time.Duration
}

// New wraps a go-redis client. ttl is the default registry heartbeat lifetime.
func New(rdb *redis.Client, registryTTL time.Duration) *State {
	if registryTTL <= 0 {
		registryTTL = 90 * time.Second
	}
	return &State{rdb: rdb, ttl: registryTTL}
}

// Ping checks Redis.
func (s *State) Ping(ctx context.Context) error {
	return s.rdb.Ping(ctx).Err()
}

// Register refreshes the instance TTL and adds the address to the app set.
// An expired inst key is not routable even if the set still mentions it.
func (s *State) Register(ctx context.Context, app, addr string, ttl time.Duration) error {
	if ttl <= 0 {
		ttl = s.ttl
	}
	now := strconv.FormatInt(time.Now().Unix(), 10)
	_, err := s.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Set(ctx, InstKey(app, addr), now, ttl)
		p.SAdd(ctx, AppKey(app), addr)
		return nil
	})
	return err
}

// Deregister drops an instance immediately.
func (s *State) Deregister(ctx context.Context, app, addr string) error {
	_, err := s.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Del(ctx, InstKey(app, addr))
		p.SRem(ctx, AppKey(app), addr)
		return nil
	})
	return err
}

// List returns live instances sorted by address. Expired set members are removed.
func (s *State) List(ctx context.Context, app string) ([]Instance, error) {
	members, err := s.rdb.SMembers(ctx, AppKey(app)).Result()
	if err != nil {
		return nil, err
	}
	out := make([]Instance, 0, len(members))
	for _, addr := range members {
		ttl, err := s.rdb.TTL(ctx, InstKey(app, addr)).Result()
		if err != nil {
			return nil, err
		}
		if ttl < 0 {
			_ = s.rdb.SRem(ctx, AppKey(app), addr).Err()
			continue
		}
		raw, _ := s.rdb.Get(ctx, InstKey(app, addr)).Result()
		unix, _ := strconv.ParseInt(raw, 10, 64)
		out = append(out, Instance{
			Address:    addr,
			TTLSeconds: int64(ttl.Round(time.Second) / time.Second),
			LastUnix:   unix,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out, nil
}

// Addresses returns live addresses sorted by address.
func (s *State) Addresses(ctx context.Context, app string) ([]string, error) {
	inst, err := s.List(ctx, app)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(inst))
	for i := range inst {
		out[i] = inst[i].Address
	}
	return out, nil
}

// CountInstances counts registry:inst:* keys.
func (s *State) CountInstances(ctx context.Context) (int, error) {
	seen := map[string]struct{}{}
	var cursor uint64
	for {
		keys, next, err := s.rdb.Scan(ctx, cursor, "registry:inst:*", 200).Result()
		if err != nil {
			return 0, err
		}
		for _, k := range keys {
			seen[k] = struct{}{}
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	return len(seen), nil
}

// TryLock sets lock:trigger:{jobId}:{fireTimeMs} with NX and a TTL.
// The loser of this slot must skip the fire.
func (s *State) TryLock(ctx context.Context, jobID, fireTimeMs int64, ttl time.Duration) (bool, error) {
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	return s.rdb.SetNX(ctx, LockKey(jobID, fireTimeMs), "1", ttl).Result()
}

var concurrencyUnlockScript = redis.NewScript(`
if redis.call("get", KEYS[1]) == ARGV[1] then
	return redis.call("del", KEYS[1])
end
return 0
`)

// AcquireJobConcurrencyLock acquires a short-TTL mutex around CountActiveJobLogs + InsertLog.
func (s *State) AcquireJobConcurrencyLock(ctx context.Context, jobID int64, ttl time.Duration) (string, bool, error) {
	if ttl <= 0 {
		ttl = 5 * time.Second
	}
	var b [16]byte
	_, _ = rand.Read(b[:])
	token := hex.EncodeToString(b[:])
	ok, err := s.rdb.SetNX(ctx, ConcurrencyLockKey(jobID), token, ttl).Result()
	return token, ok, err
}

// ReleaseJobConcurrencyLock releases the mutex only if still owned by token.
func (s *State) ReleaseJobConcurrencyLock(ctx context.Context, jobID int64, token string) error {
	if token == "" {
		return nil
	}
	err := concurrencyUnlockScript.Run(ctx, s.rdb, []string{ConcurrencyLockKey(jobID)}, token).Err()
	if err == redis.Nil {
		return nil
	}
	return err
}

// Incr atomically increments a route cursor. The first call returns 1.
func (s *State) Incr(ctx context.Context, key string) (int64, error) {
	return s.rdb.Incr(ctx, key).Result()
}

// Client exposes the underlying client for tests that need FastForward via miniredis.
func (s *State) Client() *redis.Client { return s.rdb }
