package config

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProductionRejectsEmptyAccessToken(t *testing.T) {
	c := Load()
	c.Env = "production"
	c.DatabaseURL = "postgres://localhost/roundjob"
	c.RedisAddr = "127.0.0.1:6379"
	c.AccessToken = ""
	c.AllowEmptyAccessToken = false
	c.SessionSecret = "a-real-production-secret"
	if err := c.Validate(); err == nil {
		t.Fatal("expected empty access token to be refused in production")
	}
	c.AllowEmptyAccessToken = true
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	c.AllowEmptyAccessToken = false
	c.AccessToken = "token"
	c.SessionSecret = ""
	if err := c.Validate(); err == nil {
		t.Fatal("expected empty session secret to be refused in production")
	}
}

func TestDevelopmentAllowsEmptyToken(t *testing.T) {
	c := Config{
		Env:                 "development",
		DatabaseURL:         "postgres://localhost/roundjob",
		RedisAddr:           "127.0.0.1:6379",
		RegistryTTL:         90 * time.Second,
		TriggerLockTTL:      60 * time.Second,
		ExecutorHTTPTimeout: 3 * time.Second,
		XXLPrefix:           "/xxl-job-admin",
		TriggerPath:         "/run",
		Timezone:            "UTC",
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	c.LogRetention = -time.Second
	if err := c.Validate(); err == nil {
		t.Fatal("negative log retention should be rejected")
	}
}

func TestLoadDrainAndRetentionDefaults(t *testing.T) {
	t.Setenv("ROUNDJOB_SHUTDOWN_DRAIN", "")
	t.Setenv("ROUNDJOB_LOG_RETENTION", "")
	c := Load()
	if c.ShutdownDrain != 30*time.Second || c.DrainTimeout() != 30*time.Second {
		t.Fatalf("drain %s", c.ShutdownDrain)
	}
	if c.LogRetention != 30*24*time.Hour {
		t.Fatalf("retention %s", c.LogRetention)
	}
	t.Setenv("ROUNDJOB_LOG_RETENTION", "0s")
	t.Setenv("ROUNDJOB_SHUTDOWN_DRAIN", "5s")
	c = Load()
	if c.LogRetention != 0 || c.DrainTimeout() != 5*time.Second {
		t.Fatalf("retention %s drain %s", c.LogRetention, c.DrainTimeout())
	}
}

func TestExecutorAndKubeconfigDefaults(t *testing.T) {
	root := t.TempDir()
	kube := filepath.Join(root, "kubeconfig")
	t.Setenv("ROUNDJOB_ENV", "production")
	t.Setenv("ROUNDJOB_EXECUTOR_ALLOW_LOOPBACK", "")
	t.Setenv("ROUNDJOB_K8S_KUBECONFIG", kube)
	t.Setenv("ROUNDJOB_K8S_KUBECONFIG_DIR", "")
	c := Load()
	if c.ExecutorAllowLoopback {
		t.Fatal("production should deny loopback unless the variable is set")
	}
	dir, err := c.KubeconfigDirectory()
	if err != nil || dir != root {
		t.Fatalf("dir %q %v want %q", dir, err, root)
	}
	t.Setenv("ROUNDJOB_EXECUTOR_ALLOW_LOOPBACK", "true")
	c = Load()
	if !c.ExecutorAllowLoopback {
		t.Fatal("explicit loopback opt-in")
	}
	c.DatabaseURL = "postgres://localhost/roundjob"
	c.RedisAddr = "127.0.0.1:6379"
	c.AccessToken = "token"
	c.SessionSecret = "a-real-production-secret"
	c.Env = "production"
	c.ExecutorAddressAllowlist = "169.254.169.254/32"
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "ROUNDJOB_EXECUTOR_ADDRESS_ALLOWLIST") {
		t.Fatalf("metadata CIDR: %v", err)
	}
	c.ExecutorAddressAllowlist = "10.0.0.0/8"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidEnvDoesNotSilentlyFallBack(t *testing.T) {
	t.Setenv("ROUNDJOB_REGISTRY_TTL", "soon")
	t.Setenv("ROUNDJOB_REDIS_DB", "nope")
	t.Setenv("ROUNDJOB_K8S_ENABLED", "maybe")
	t.Setenv("ROUNDJOB_LOG_LEVEL", "loud")
	c := Load()
	c.DatabaseURL = "postgres://localhost/roundjob"
	c.RedisAddr = "127.0.0.1:6379"
	err := c.Validate()
	if err == nil {
		t.Fatal("expected invalid environment to fail")
	}
	msg := err.Error()
	for _, part := range []string{"ROUNDJOB_REGISTRY_TTL", "ROUNDJOB_REDIS_DB", "ROUNDJOB_K8S_ENABLED"} {
		if !strings.Contains(msg, part) {
			t.Fatalf("missing %s in %s", part, msg)
		}
	}
	t.Setenv("ROUNDJOB_REGISTRY_TTL", "")
	t.Setenv("ROUNDJOB_REDIS_DB", "")
	t.Setenv("ROUNDJOB_K8S_ENABLED", "")
	c = Load()
	c.DatabaseURL = "postgres://localhost/roundjob"
	c.RedisAddr = "127.0.0.1:6379"
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "ROUNDJOB_LOG_LEVEL") {
		t.Fatalf("log level: %v", err)
	}
}

func TestUnknownEnvIsRejected(t *testing.T) {
	for _, env := range []string{"staging", "prd", "prodution"} {
		t.Setenv("ROUNDJOB_ENV", env)
		c := Load()
		c.DatabaseURL = "postgres://localhost/roundjob"
		c.RedisAddr = "127.0.0.1:6379"
		err := c.Validate()
		if err == nil || !strings.Contains(err.Error(), "ROUNDJOB_ENV") {
			t.Fatalf("%s: %v", env, err)
		}
		if c.IsProduction() {
			t.Fatalf("%s was treated as production", env)
		}
	}
	t.Setenv("ROUNDJOB_ENV", "dev")
	c := Load()
	if c.Env != "dev" || c.IsProduction() {
		t.Fatalf("dev %+v", c.Env)
	}
	c.DatabaseURL = "postgres://localhost/roundjob"
	c.RedisAddr = "127.0.0.1:6379"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ROUNDJOB_ENV", "prod")
	c = Load()
	if !c.IsProduction() {
		t.Fatal("prod should be production")
	}
}

func TestAlertWebhookUsesAddressPolicy(t *testing.T) {
	c := Config{
		Env: "development", DatabaseURL: "postgres://localhost/roundjob", RedisAddr: "127.0.0.1:6379",
		RegistryTTL: time.Second, TriggerLockTTL: time.Second, ExecutorHTTPTimeout: time.Second,
		XXLPrefix: "/xxl-job-admin", TriggerPath: "/run", Timezone: "UTC",
		AlertWebhookURL: "http://169.254.169.254/alert", AlertWebhookTimeout: time.Second,
	}
	if err := c.Validate(); err == nil {
		t.Fatal("metadata webhook")
	}
	c.AlertWebhookURL = ""
	c.AlertWebhookTimeout = 0
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestPrefixNormalization(t *testing.T) {
	t.Setenv("ROUNDJOB_XXL_PREFIX", "xxl-job-admin/")
	t.Setenv("ROUNDJOB_EXECUTOR_TRIGGER_PATH", "run")
	c := Load()
	if c.XXLPrefix != "/xxl-job-admin" {
		t.Fatalf("prefix %s", c.XXLPrefix)
	}
	if c.TriggerPath != "/run" {
		t.Fatalf("path %s", c.TriggerPath)
	}
}
