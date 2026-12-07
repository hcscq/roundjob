package config

import (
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
