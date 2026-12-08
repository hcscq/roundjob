// Command scheduler is the RoundJob control plane.
// Every replica serves the console API, the XXL-JOB admin protocol, the
// scheduler tick, and the Kubernetes CronJob management plane.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/roundjob/roundjob/internal/alert"
	"github.com/roundjob/roundjob/internal/api"
	"github.com/roundjob/roundjob/internal/auth"
	"github.com/roundjob/roundjob/internal/config"
	"github.com/roundjob/roundjob/internal/k8s/cronjob"
	"github.com/roundjob/roundjob/internal/metrics"
	"github.com/roundjob/roundjob/internal/protocol/xxl"
	"github.com/roundjob/roundjob/internal/redisstate"
	"github.com/roundjob/roundjob/internal/scheduler"
	"github.com/roundjob/roundjob/internal/store"
	"github.com/roundjob/roundjob/internal/store/pg"
	"github.com/roundjob/roundjob/internal/version"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
	cfg := config.Load()
	logger := newLogger(cfg)
	if err := cfg.Validate(); err != nil {
		logger.Error("invalid configuration", "err", err)
		os.Exit(1)
	}
	secret, devSecret := cfg.EffectiveSessionSecret()
	if devSecret {
		logger.Warn("ROUNDJOB_SESSION_SECRET is empty; replicas share the built-in development secret. Set a real secret before production.")
	}
	loc, err := cfg.Location()
	if err != nil {
		logger.Error("timezone", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	repo, err := pg.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("postgres", "err", err)
		os.Exit(1)
	}
	defer repo.Close()
	if err := repo.Migrate(ctx); err != nil {
		logger.Error("migrate", "err", err)
		os.Exit(1)
	}
	if err := auth.Bootstrap(ctx, repo, cfg, logger); err != nil {
		logger.Error("bootstrap", "err", err)
		os.Exit(1)
	}
	if err := upsertDefaultCluster(ctx, repo, cfg); err != nil {
		logger.Error("k8s cluster reference", "err", err)
		os.Exit(1)
	}

	rdb, err := openRedis(ctx, cfg)
	if err != nil {
		logger.Error("redis", "err", err)
		os.Exit(1)
	}
	defer rdb.Close()
	state := redisstate.New(rdb, cfg.RegistryTTL)
	met := metrics.New()
	exec := xxl.NewClient(cfg.AccessToken, cfg.TriggerPath, cfg.ExecutorHTTPTimeout)
	addrPolicy, err := cfg.AddressPolicy()
	if err != nil {
		logger.Error("executor address allowlist", "err", err)
		os.Exit(1)
	}
	exec.SetAddressPolicy(addrPolicy)
	var alerter scheduler.Alerter
	if cfg.AlertWebhookURL != "" {
		hook, err := alert.New(cfg.AlertWebhookURL, cfg.AlertWebhookTimeout, addrPolicy, logger)
		if err != nil {
			logger.Error("alert webhook", "err", err)
			os.Exit(1)
		}
		alerter = hook
	}
	sched := scheduler.New(scheduler.Options{
		Repo: repo, Locks: state, Cursors: state, Directory: state, Exec: exec, Alerts: alerter,
		Metrics: met, Logger: logger, Location: loc, LockTTL: cfg.TriggerLockTTL, InstanceID: cfg.InstanceID,
		LogRetention: cfg.LogRetention,
	})
	xxlHandler := &xxl.Handler{
		Registry: state, TTL: cfg.RegistryTTL, Token: cfg.AccessToken, Callback: sched, Metrics: met,
		Addresses: addrPolicy,
	}
	var k8sSvc *cronjob.Service
	if cfg.K8sEnabled {
		dir, err := cfg.KubeconfigDirectory()
		if err != nil {
			logger.Error("kubeconfig directory", "err", err)
			os.Exit(1)
		}
		policy := cronjob.Policy{KubeconfigDir: dir, AllowInCluster: cfg.K8sInCluster}
		k8sSvc = cronjob.New(repo, cronjob.RealFactory(policy), cfg.K8sNamespaceAllowlist)
	}
	authenticator := auth.New(repo, secret, cfg.SessionTTL)
	srv := api.New(api.Dependencies{
		Config: cfg, Logger: logger, Repo: repo, State: state, Sched: sched,
		K8s: k8sSvc, Metrics: met, Auth: authenticator, XXL: xxlHandler,
	})

	httpSrv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	go func() {
		logger.Info("listening", "addr", cfg.HTTPAddr, "version", version.Version, "env", cfg.Env, "xxlPrefix", cfg.XXLPrefix, "triggerPath", cfg.TriggerPath)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http", "err", err)
			stop()
		}
	}()
	go sched.Run(ctx)
	go sched.SweepLoop(ctx)
	go registryGauge(ctx, state, met, logger)

	<-ctx.Done()
	srv.SetDraining()
	drainCtx, drainCancel := context.WithTimeout(context.Background(), cfg.DrainTimeout())
	defer drainCancel()
	if err := sched.Drain(drainCtx); err != nil {
		logger.Error("drain", "err", err)
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		logger.Error("shutdown", "err", err)
	}
	logger.Info("stopped")
}

func healthcheck() int {
	url, err := healthcheckURL(os.Getenv("ROUNDJOB_HTTP_ADDR"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	client := http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, resp.Status)
		return 1
	}
	return 0
}

// healthcheckURL turns the listen address into a loopback probe URL.
// SplitHostPort accepts ":8080", "0.0.0.0:8080", and "[::]:8080". Unspecified
// bind addresses are dialed on 127.0.0.1. A specific host is left as-is.
func healthcheckURL(addr string) (string, error) {
	if addr == "" {
		addr = ":8080"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", err
	}
	switch host {
	case "", "0.0.0.0", "::":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/healthz", nil
}

func newLogger(cfg config.Config) *slog.Logger {
	level := slog.LevelInfo
	switch strings.ToLower(cfg.LogLevel) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	// instance is attached once. Log call sites must not add it again, or JSON
	// output contains the key twice.
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level})).With(
		"service", "roundjob",
		"instance", cfg.InstanceID,
	)
}

func openRedis(ctx context.Context, cfg config.Config) (*redis.Client, error) {
	rdb, err := newRedis(cfg)
	if err != nil {
		return nil, err
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := rdb.Ping(pingCtx).Err(); err != nil {
		_ = rdb.Close()
		return nil, fmt.Errorf("redis ping: %w", err)
	}
	return rdb, nil
}

func newRedis(cfg config.Config) (*redis.Client, error) {
	if strings.Contains(cfg.RedisAddr, "://") {
		opt, err := redis.ParseURL(cfg.RedisAddr)
		if err != nil {
			return nil, err
		}
		if cfg.RedisPassword != "" {
			opt.Password = cfg.RedisPassword
		}
		return redis.NewClient(opt), nil
	}
	return redis.NewClient(&redis.Options{
		Addr:     cfg.RedisAddr,
		Password: cfg.RedisPassword,
		DB:       cfg.RedisDB,
	}), nil
}

func upsertDefaultCluster(ctx context.Context, repo store.Repository, cfg config.Config) error {
	if !cfg.K8sEnabled {
		return nil
	}
	if cfg.K8sKubeconfig == "" && !cfg.K8sInCluster {
		return nil
	}
	dir, err := cfg.KubeconfigDirectory()
	if err != nil {
		return err
	}
	cluster := store.Cluster{
		Name:               cfg.K8sDefaultCluster,
		KubeconfigPath:     cfg.K8sKubeconfig,
		InCluster:          cfg.K8sInCluster,
		NamespaceAllowlist: cfg.K8sNamespaceAllowlist,
	}
	if err := cronjob.ValidateConnection(cronjob.Policy{KubeconfigDir: dir, AllowInCluster: cfg.K8sInCluster}, cluster); err != nil {
		return err
	}
	// Insert only. A later restart must not overwrite a console edit.
	// The process allow-list is still enforced when CronJobs are listed.
	_, err = repo.UpsertClusterByName(ctx, cluster)
	return err
}

func registryGauge(ctx context.Context, state *redisstate.State, met *metrics.Metrics, logger *slog.Logger) {
	update := func() {
		n, err := state.CountInstances(ctx)
		if err != nil {
			logger.Debug("registry count", "err", err)
			return
		}
		met.RegistryInstances.Set(float64(n))
	}
	update()
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			update()
		}
	}
}
