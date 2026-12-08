// Package redisstate keeps the ephemeral cluster state that must not live in
// the scheduler process: executor registry, trigger locks, and route cursors.
package redisstate

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/roundjob/roundjob/internal/job"
)

// Keys follow the RoundJob contract. Do not rename them without a migration note.
func InstKey(app, addr string) string { return "registry:inst:" + app + ":" + addr }
func AppKey(app string) string        { return "registry:" + app }
func LockKey(jobID, fireMs int64) string {
	return fmt.Sprintf("lock:trigger:%d:%d", jobID, fireMs)
}
func AppRouteKey(app string) string { return "route:app:" + app + ":rr" }
func JobRouteKey(jobID int64) string {
	return fmt.Sprintf("route:job:%d:rr", jobID)
}

// ExpiryKey is a sorted set of live registry members scored by unix expiry.
// CountInstances prunes and counts this set instead of scanning the keyspace.
// A process that has not yet heartbeated after an upgrade is absent until its
// next register. The set is rebuilt from heartbeats; it is not a second source of truth
// for routing. Routing still reads registry:inst:* and registry:{app}.
func ExpiryKey() string { return "registry:expiry" }

func expiryMember(app, addr string) string { return app + "\x1f" + addr }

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
	canon, alias := canonicalAddress(addr)
	if canon == "" {
		return fmt.Errorf("empty address")
	}
	now := time.Now()
	_, err := s.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Set(ctx, InstKey(app, canon), strconv.FormatInt(now.Unix(), 10), ttl)
		p.SAdd(ctx, AppKey(app), canon)
		p.ZAdd(ctx, ExpiryKey(), redis.Z{Score: float64(now.Add(ttl).Unix()), Member: expiryMember(app, canon)})
		if alias != canon {
			p.Del(ctx, InstKey(app, alias))
			p.SRem(ctx, AppKey(app), alias)
			p.ZRem(ctx, ExpiryKey(), expiryMember(app, alias))
		}
		return nil
	})
	return err
}

// Deregister drops an instance immediately. The slashed and unslashed forms
// are the same executor, so both keys are removed.
func (s *State) Deregister(ctx context.Context, app, addr string) error {
	canon, alias := canonicalAddress(addr)
	_, err := s.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		for _, key := range []string{canon, alias} {
			if key == "" {
				continue
			}
			p.Del(ctx, InstKey(app, key))
			p.SRem(ctx, AppKey(app), key)
			p.ZRem(ctx, ExpiryKey(), expiryMember(app, key))
		}
		return nil
	})
	return err
}

// canonicalAddress strips a trailing slash. alias is the other spelling so a
// heartbeat can collapse a key that was stored before normalization.
func canonicalAddress(addr string) (canon, alias string) {
	canon = job.NormalizeAddress(addr)
	if canon == "" {
		return "", ""
	}
	return canon, canon + "/"
}

// List returns live instances sorted by address.
// One pipeline reads every member. A missing inst key is removed only if it is
// still missing when the cleanup transaction runs, so a register that lands in
// between cannot be dropped by SREM.
func (s *State) List(ctx context.Context, app string) ([]Instance, error) {
	members, err := s.rdb.SMembers(ctx, AppKey(app)).Result()
	if err != nil {
		return nil, err
	}
	if len(members) == 0 {
		return []Instance{}, nil
	}
	pipe := s.rdb.Pipeline()
	type probed struct {
		addr string
		ttl  *redis.DurationCmd
		raw  *redis.StringCmd
	}
	cmds := make([]probed, len(members))
	for i, addr := range members {
		cmds[i] = probed{
			addr: addr,
			ttl:  pipe.TTL(ctx, InstKey(app, addr)),
			raw:  pipe.Get(ctx, InstKey(app, addr)),
		}
	}
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	out := make([]Instance, 0, len(members))
	seen := map[string]int{}
	var stale []string
	for _, c := range cmds {
		ttl, err := c.ttl.Result()
		if err != nil {
			return nil, err
		}
		// go-redis reports a missing key as -2ns and a persistent key as -1ns.
		// Older replies used -2s. Only a missing key is safe to drop.
		if ttl == -2 || ttl == -2*time.Second {
			stale = append(stale, c.addr)
			continue
		}
		if ttl < 0 {
			continue
		}
		raw, err := c.raw.Result()
		if err != nil && !errors.Is(err, redis.Nil) {
			return nil, err
		}
		unix, _ := strconv.ParseInt(raw, 10, 64)
		canon, _ := canonicalAddress(c.addr)
		if canon == "" {
			canon = c.addr
		}
		ttlSeconds := int64(ttl.Round(time.Second) / time.Second)
		if i, ok := seen[canon]; ok {
			if ttlSeconds > out[i].TTLSeconds {
				out[i].TTLSeconds = ttlSeconds
				out[i].LastUnix = unix
			}
			continue
		}
		seen[canon] = len(out)
		out = append(out, Instance{
			Address:    canon,
			TTLSeconds: ttlSeconds,
			LastUnix:   unix,
		})
	}
	for _, addr := range stale {
		if err := s.dropIfAbsent(ctx, app, addr); err != nil {
			return nil, err
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out, nil
}

// dropIfAbsent removes addr from the app set and the expiry index only when
// registry:inst:{app}:{addr} is still absent. WATCH makes a concurrent Register
// abort the delete instead of losing the new member.
func (s *State) dropIfAbsent(ctx context.Context, app, addr string) error {
	inst := InstKey(app, addr)
	err := s.rdb.Watch(ctx, func(tx *redis.Tx) error {
		n, err := tx.Exists(ctx, inst).Result()
		if err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		_, err = tx.TxPipelined(ctx, func(p redis.Pipeliner) error {
			p.SRem(ctx, AppKey(app), addr)
			p.ZRem(ctx, ExpiryKey(), expiryMember(app, addr))
			return nil
		})
		return err
	}, inst)
	if errors.Is(err, redis.TxFailedErr) {
		return nil
	}
	return err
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

// CountInstances returns live executors from registry:expiry.
// Entries whose score is at or before now are removed first, so the count does
// not walk the Redis keyspace. Routing does not use this number.
func (s *State) CountInstances(ctx context.Context) (int, error) {
	now := strconv.FormatInt(time.Now().Unix(), 10)
	pipe := s.rdb.TxPipeline()
	pipe.ZRemRangeByScore(ctx, ExpiryKey(), "-inf", now)
	card := pipe.ZCard(ctx, ExpiryKey())
	if _, err := pipe.Exec(ctx); err != nil {
		return 0, err
	}
	n, err := card.Result()
	return int(n), err
}

// TryLock sets lock:trigger:{jobId}:{fireTimeMs} with NX and a TTL.
// The loser of this slot must skip the fire.
func (s *State) TryLock(ctx context.Context, jobID, fireTimeMs int64, ttl time.Duration) (bool, error) {
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	return s.rdb.SetNX(ctx, LockKey(jobID, fireTimeMs), "1", ttl).Result()
}

// Incr atomically increments a route cursor. The first call returns 1.
func (s *State) Incr(ctx context.Context, key string) (int64, error) {
	return s.rdb.Incr(ctx, key).Result()
}

// Allow is a fixed window counter shared by every replica.
// The first hit in the window sets the expiry. A later hit refreshes it when
// the key has no TTL, so a crash between INCR and EXPIRE cannot lock the key forever.
func (s *State) Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, error) {
	if limit <= 0 || window <= 0 {
		return true, nil
	}
	n, err := s.rdb.Incr(ctx, key).Result()
	if err != nil {
		return false, err
	}
	ttl, err := s.rdb.PTTL(ctx, key).Result()
	if err != nil {
		return false, err
	}
	if n == 1 || ttl < 0 {
		if err := s.rdb.PExpire(ctx, key, window).Err(); err != nil {
			return false, err
		}
	}
	return n <= int64(limit), nil
}

// Client exposes the underlying client for tests that need FastForward via miniredis.
func (s *State) Client() *redis.Client { return s.rdb }
