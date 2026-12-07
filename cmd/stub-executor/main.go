// Command stub-executor is a tiny XXL-JOB protocol peer for local verification.
// Point xxl.job.admin.addresses at RoundJob and use the same access token.
package main

import (
	"context"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/roundjob/roundjob/internal/stubexec"
)

func main() {
	cfg := stubexec.Config{
		Admin:     getenv("STUB_ADMIN", "http://127.0.0.1:8080/xxl-job-admin"),
		App:       getenv("STUB_APP", "sample-executor"),
		Listen:    getenv("STUB_LISTEN", ":9999"),
		Advertise: os.Getenv("STUB_ADVERTISE"),
		Token:     os.Getenv("STUB_TOKEN"),
		Interval:  20 * time.Second,
	}
	if v := os.Getenv("STUB_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			cfg.Interval = d
		}
	}
	if cfg.Advertise == "" {
		host, port, err := net.SplitHostPort(cfg.Listen)
		if err != nil {
			host, port = "127.0.0.1", "9999"
		}
		if host == "" || host == "0.0.0.0" || host == "::" {
			host = "127.0.0.1"
		}
		cfg.Advertise = "http://" + net.JoinHostPort(host, port) + "/"
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil)).With("service", "stub-executor", "app", cfg.App)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := stubexec.Run(ctx, cfg, logger); err != nil {
		logger.Error("exit", "err", err)
		os.Exit(1)
	}
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
