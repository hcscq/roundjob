// Command ws-agent is a lightweight outbound WebSocket worker for RoundJob.
// It connects outbound to any RoundJob control-plane replica without requiring
// inbound ports on the host or edge node.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/roundjob/roundjob/internal/version"
	"github.com/roundjob/roundjob/pkg/wsagent"
)

func main() {
	serverURL := flag.String("server", envOrDefault("ROUNDJOB_AGENT_SERVER", "http://127.0.0.1:8080"), "RoundJob control-plane URL (http(s):// or ws(s)://)")
	token := flag.String("token", firstEnv("ROUNDJOB_AGENT_TOKEN", "ROUNDJOB_ACCESS_TOKEN"), "Access token matching ROUNDJOB_ACCESS_TOKEN")
	nodeID := flag.String("node-id", envOrDefault("ROUNDJOB_AGENT_NODE_ID", ""), "Unique node identifier (defaults to hostname)")
	appName := flag.String("app", envOrDefault("ROUNDJOB_AGENT_APP", "default"), "RoundJob application group name")
	labelsRaw := flag.String("labels", envOrDefault("ROUNDJOB_AGENT_LABELS", ""), "Comma-separated key=value node labels")
	hb := flag.Duration("heartbeat", envDurationOrDefault("ROUNDJOB_AGENT_HEARTBEAT", 15*time.Second), "Heartbeat interval")
	allowExec := flag.Bool("allow-exec", envBoolOrDefault("ROUNDJOB_AGENT_ALLOW_EXEC", false), "Enable generic 'exec' command handler")
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	client := wsagent.NewClient(wsagent.Config{
		ServerURL:         *serverURL,
		Token:             *token,
		NodeID:            *nodeID,
		AppName:           *appName,
		Labels:            parseLabels(*labelsRaw),
		Version:           version.Version,
		HeartbeatInterval: *hb,
		Logger:            logger,
	})

	registerDefaultHandlers(client, *allowExec)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	logger.Info("ws-agent starting", "server", *serverURL, "app", *appName, "nodeId", *nodeID, "allowExec", *allowExec)
	if err := client.Run(ctx); err != nil {
		logger.Error("ws-agent stopped with error", "err", err)
		os.Exit(1)
	}
	logger.Info("ws-agent stopped")
}

func registerDefaultHandlers(client *wsagent.Client, allowExec bool) {
	client.RegisterHandler("echo", func(_ context.Context, tc *wsagent.TaskContext) error {
		tc.Logf("echo jobId=%d logId=%d params=%s", tc.JobID, tc.LogID, tc.Params)
		return nil
	})

	client.RegisterHandler("sleep", func(ctx context.Context, tc *wsagent.TaskContext) error {
		var p struct {
			Seconds int    `json:"seconds"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal([]byte(tc.Params), &p); err != nil || p.Seconds <= 0 {
			p.Seconds = 5
		}
		tc.Logf("sleep starting for %ds (msg=%q)", p.Seconds, p.Message)
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for elapsed := 1; elapsed <= p.Seconds; elapsed++ {
			select {
			case <-ctx.Done():
				tc.Log("sleep interrupted by cancellation")
				return ctx.Err()
			case <-t.C:
				tc.Logf("sleep tick %d/%d", elapsed, p.Seconds)
			}
		}
		tc.Log("sleep finished")
		return nil
	})

	if allowExec {
		client.RegisterHandler("exec", func(ctx context.Context, tc *wsagent.TaskContext) error {
			var p struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
				Dir     string   `json:"dir"`
			}
			if err := json.Unmarshal([]byte(tc.Params), &p); err != nil || strings.TrimSpace(p.Command) == "" {
				return fmt.Errorf("exec requires JSON {\"command\":\"...\",\"args\":[...]}")
			}
			cmd := exec.CommandContext(ctx, p.Command, p.Args...)
			if p.Dir != "" {
				cmd.Dir = p.Dir
			}
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				return err
			}
			cmd.Stderr = cmd.Stdout
			if err := cmd.Start(); err != nil {
				return err
			}
			sc := bufio.NewScanner(stdout)
			sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
			for sc.Scan() {
				tc.Log(sc.Text())
			}
			return cmd.Wait()
		})
	}

	client.RegisterRPC("agent.ping", func(_ context.Context, payload json.RawMessage) (json.RawMessage, error) {
		return json.Marshal(map[string]any{
			"pong": true,
			"time": time.Now().UTC(),
			"echo": payload,
		})
	})

	client.RegisterRPC("agent.info", func(_ context.Context, _ json.RawMessage) (json.RawMessage, error) {
		host, _ := os.Hostname()
		return json.Marshal(map[string]any{
			"hostname": host,
			"os":       runtime.GOOS,
			"arch":     runtime.GOARCH,
			"version":  version.Version,
		})
	})
}

func parseLabels(raw string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if k != "" {
			out[k] = strings.TrimSpace(v)
		}
	}
	return out
}

func envOrDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func envDurationOrDefault(key string, def time.Duration) time.Duration {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return def
}

func envBoolOrDefault(key string, def bool) bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv(key)))
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}
