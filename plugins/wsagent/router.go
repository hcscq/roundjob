package wsagent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/roundjob/roundjob/pkg/plugin"
)

func nodeInfoKey(nodeID string) string         { return "wsagent:node:" + nodeID }
func nodeOwnerKey(nodeID string) string        { return "wsagent:node:" + nodeID + ":owner" }
func nodeDisconnectedKey(nodeID string) string { return "wsagent:node:" + nodeID + ":disconnected" }
func appNodesKey(appName string) string        { return "wsagent:app:" + appName + ":nodes" }
func allNodesKey() string                      { return "wsagent:nodes:all" }
func podCmdChannel(podID string) string        { return "wsagent:pod:" + podID + ":cmd" }
func replyChannel(reqID string) string         { return "wsagent:reply:" + reqID }
func logStreamChannel(logID int64) string      { return fmt.Sprintf("wsagent:logstream:%d", logID) }
func reaperLockKey() string                    { return "wsagent:lock:reaper" }
func logMissingSinceKey(logID int64) string    { return fmt.Sprintf("wsagent:log:%d:missing_since", logID) }

type podCommand struct {
	Type         string          `json:"type"` // "dispatch" | "kill" | "beat" | "rpc"
	ReqID        string          `json:"reqId"`
	ReplyChannel string          `json:"replyChannel"`
	NodeID       string          `json:"nodeId"`
	Payload      json.RawMessage `json:"payload,omitempty"`
}

type podReply struct {
	ReqID string          `json:"reqId"`
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

type rpcPayloadWire struct {
	Method  string          `json:"method"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

var upsertNodeOwnerScript = redis.NewScript(`
local prev = redis.call("get", KEYS[1])
redis.call("set", KEYS[1], ARGV[1], "PX", tonumber(ARGV[2]))
redis.call("set", KEYS[2], ARGV[3], "PX", tonumber(ARGV[2]))
redis.call("sadd", KEYS[3], ARGV[4])
if ARGV[5] ~= "" then
	redis.call("sadd", KEYS[4], ARGV[4])
end
redis.call("del", KEYS[5])
if prev then
	return prev
end
return ""
`)

var deregisterOwnedNodeScript = redis.NewScript(`
if redis.call("get", KEYS[1]) == ARGV[1] then
	redis.call("del", KEYS[1], KEYS[2])
	redis.call("set", KEYS[3], ARGV[2], "EX", tonumber(ARGV[3]))
	return 1
end
return 0
`)

type clusterRouter struct {
	rdb          *redis.Client
	podID        string
	heartbeatTTL time.Duration
	orphanGrace  time.Duration
}

func newClusterRouter(rdb *redis.Client, podID string, hbTTL, orphanGrace time.Duration) *clusterRouter {
	if hbTTL <= 0 {
		hbTTL = 45 * time.Second
	}
	if orphanGrace <= 0 {
		orphanGrace = 60 * time.Second
	}
	return &clusterRouter{
		rdb:          rdb,
		podID:        podID,
		heartbeatTTL: hbTTL,
		orphanGrace:  orphanGrace,
	}
}

func (r *clusterRouter) upsertNode(ctx context.Context, info NodeInfo, owner string) (string, error) {
	info.PodID = r.podID
	info.Status = "ONLINE"
	raw, err := json.Marshal(info)
	if err != nil {
		return "", err
	}
	ttlMs := r.heartbeatTTL.Milliseconds()
	if ttlMs < 50 {
		ttlMs = 50
	}
	res, err := upsertNodeOwnerScript.Run(ctx, r.rdb,
		[]string{
			nodeOwnerKey(info.NodeID),
			nodeInfoKey(info.NodeID),
			allNodesKey(),
			appNodesKey(info.AppName),
			nodeDisconnectedKey(info.NodeID),
		},
		owner,
		strconv.FormatInt(ttlMs, 10),
		string(raw),
		info.NodeID,
		info.AppName,
	).Result()
	if err != nil && err != redis.Nil {
		return "", err
	}
	prev, _ := res.(string)
	return prev, nil
}

func (r *clusterRouter) markNodeDisconnectedIfOwned(ctx context.Context, nodeID, owner string, when time.Time) bool {
	if r.rdb == nil || nodeID == "" || owner == "" {
		return false
	}
	ttlSec := int((r.orphanGrace + 5*time.Minute) / time.Second)
	if ttlSec < 60 {
		ttlSec = 60
	}
	res, err := deregisterOwnedNodeScript.Run(ctx, r.rdb,
		[]string{nodeOwnerKey(nodeID), nodeInfoKey(nodeID), nodeDisconnectedKey(nodeID)},
		owner, when.UTC().Format(time.RFC3339Nano), ttlSec,
	).Int()
	return err == nil && res == 1
}

func parseOwner(owner string) (podID, connID string) {
	idx := strings.LastIndex(owner, ":")
	if idx <= 0 {
		return strings.TrimSpace(owner), ""
	}
	return strings.TrimSpace(owner[:idx]), strings.TrimSpace(owner[idx+1:])
}

func (r *clusterRouter) publishEvict(ctx context.Context, targetPodID, nodeID, oldConnID string) {
	if r.rdb == nil || targetPodID == "" || targetPodID == r.podID {
		return
	}
	payload, _ := json.Marshal(map[string]string{"connId": oldConnID})
	cmdRaw, err := json.Marshal(podCommand{
		Type:    "evict",
		ReqID:   randomTokenHex(8),
		NodeID:  nodeID,
		Payload: payload,
	})
	if err != nil {
		return
	}
	_ = r.rdb.Publish(ctx, podCmdChannel(targetPodID), cmdRaw).Err()
}

func (r *clusterRouter) getNode(ctx context.Context, nodeID string) (NodeInfo, bool, error) {
	raw, err := r.rdb.Get(ctx, nodeInfoKey(nodeID)).Bytes()
	if err == redis.Nil {
		return NodeInfo{}, false, nil
	}
	if err != nil {
		return NodeInfo{}, false, err
	}
	var info NodeInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return NodeInfo{}, false, err
	}
	if ttl, err := r.rdb.TTL(ctx, nodeInfoKey(nodeID)).Result(); err == nil && ttl >= 0 {
		info.TTLSeconds = int64(ttl.Round(time.Second) / time.Second)
	}
	return info, true, nil
}

func (r *clusterRouter) listNodes(ctx context.Context, appName string) ([]NodeInfo, error) {
	setKey := allNodesKey()
	if strings.TrimSpace(appName) != "" {
		setKey = appNodesKey(strings.TrimSpace(appName))
	}
	ids, err := r.rdb.SMembers(ctx, setKey).Result()
	if err != nil {
		return nil, err
	}
	out := make([]NodeInfo, 0, len(ids))
	for _, id := range ids {
		info, ok, err := r.getNode(ctx, id)
		if err != nil {
			return nil, err
		}
		if !ok {
			_ = r.rdb.SRem(ctx, setKey, id).Err()
			if appName == "" {
				_ = r.rdb.SRem(ctx, allNodesKey(), id).Err()
			}
			continue
		}
		if appName != "" && info.AppName != appName {
			_ = r.rdb.SRem(ctx, setKey, id).Err()
			continue
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NodeID < out[j].NodeID })
	return out, nil
}

func (r *clusterRouter) forwardCommand(ctx context.Context, targetPodID, cmdType, nodeID string, payload any) (podReply, error) {
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return podReply{}, err
	}
	reqID := randomTokenHex(12)
	repCh := replyChannel(reqID)
	sub := r.rdb.Subscribe(ctx, repCh)
	defer sub.Close()
	if _, err := sub.Receive(ctx); err != nil {
		return podReply{}, fmt.Errorf("subscribe reply channel: %w", err)
	}

	cmdRaw, err := json.Marshal(podCommand{
		Type:         cmdType,
		ReqID:        reqID,
		ReplyChannel: repCh,
		NodeID:       nodeID,
		Payload:      rawPayload,
	})
	if err != nil {
		return podReply{}, err
	}
	if err := r.rdb.Publish(ctx, podCmdChannel(targetPodID), cmdRaw).Err(); err != nil {
		return podReply{}, err
	}

	msgCh := sub.Channel()
	for {
		select {
		case <-ctx.Done():
			return podReply{}, ctx.Err()
		case msg, ok := <-msgCh:
			if !ok {
				return podReply{}, fmt.Errorf("reply channel closed")
			}
			var rep podReply
			if err := json.Unmarshal([]byte(msg.Payload), &rep); err != nil {
				continue
			}
			if rep.ReqID == reqID {
				return rep, nil
			}
		}
	}
}

func (r *clusterRouter) publishLogEvent(ctx context.Context, logID int64, ev plugin.LogEvent) {
	if r.rdb == nil {
		return
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	_ = r.rdb.Publish(ctx, logStreamChannel(logID), raw).Err()
}

func (r *clusterRouter) disconnectedAt(ctx context.Context, nodeID string) (time.Time, bool) {
	raw, err := r.rdb.Get(ctx, nodeDisconnectedKey(nodeID)).Result()
	if err != nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}

func (r *clusterRouter) markOrReadMissingSince(ctx context.Context, logID int64, nowUTC time.Time) (time.Time, error) {
	key := logMissingSinceKey(logID)
	ts := nowUTC.UTC().Format(time.RFC3339Nano)
	ttl := r.orphanGrace + 5*time.Minute
	ok, err := r.rdb.SetNX(ctx, key, ts, ttl).Result()
	if err != nil {
		return time.Time{}, err
	}
	if ok {
		return nowUTC.UTC(), nil
	}
	raw, err := r.rdb.Get(ctx, key).Result()
	if err != nil {
		return nowUTC.UTC(), nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return nowUTC.UTC(), nil
	}
	return parsed.UTC(), nil
}

func (r *clusterRouter) clearMissingSince(ctx context.Context, logID int64) {
	_ = r.rdb.Del(ctx, logMissingSinceKey(logID)).Err()
}

func (r *clusterRouter) acquireReaperLock(ctx context.Context, ttl time.Duration) (bool, error) {
	return r.rdb.SetNX(ctx, reaperLockKey(), r.podID, ttl).Result()
}

func (r *clusterRouter) releaseReaperLock(ctx context.Context) {
	_ = r.rdb.Del(ctx, reaperLockKey()).Err()
}

func randomTokenHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
