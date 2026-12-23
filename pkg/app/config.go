// Package app provides the embeddable RoundJob application builder and lifecycle runner.
package app

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/roundjob/roundjob/internal/config"
	"github.com/roundjob/roundjob/pkg/plugin"
)

// Config holds process configuration for a RoundJob replica.
// Every ROUNDJOB_* environment variable supported by the standalone binary is preserved.
type Config struct {
	Env                   string
	HTTPAddr              string
	DatabaseURL           string
	RedisAddr             string
	RedisPassword         string
	RedisDB               int
	AccessToken           string
	AllowEmptyAccessToken bool
	AdminUser             string
	AdminPassword         string
	SessionSecret         string
	SessionTTL            time.Duration
	RegistryTTL           time.Duration
	TriggerLockTTL        time.Duration
	XXLPrefix             string
	TriggerPath           string
	ExecutorHTTPTimeout   time.Duration
	Timezone              string
	LogLevel              string
	K8sEnabled            bool
	K8sKubeconfig         string
	K8sInCluster          bool
	K8sDefaultCluster     string
	K8sNamespaceAllowlist string
	InstanceID            string

	// Pluggable framework options (all optional).
	PublicBaseURL           string
	AuthProvider            string
	AllowedOrigins          []string
	CSRFEnabled             bool
	WSAgentEnabled          bool
	WSAgentHeartbeatTTL     time.Duration
	WSAgentOrphanGrace      time.Duration
	WSAgentMaxLogBytes      int64
	WSAgentLogRetentionDays int
	PluginConfigs           map[string]any
}

// LoadConfig loads ROUNDJOB_* environment variables with development defaults.
func LoadConfig() Config {
	ic := config.Load()
	c := FromInternalConfig(ic)
	c.PublicBaseURL = strings.TrimSpace(os.Getenv("ROUNDJOB_PUBLIC_BASE_URL"))
	c.AuthProvider = strings.TrimSpace(os.Getenv("ROUNDJOB_AUTH_PROVIDER"))
	if c.AuthProvider == "" {
		c.AuthProvider = "local"
	}
	if rawOrigins := strings.TrimSpace(os.Getenv("ROUNDJOB_ALLOWED_ORIGINS")); rawOrigins != "" {
		for _, part := range strings.Split(rawOrigins, ",") {
			if p := strings.TrimSpace(part); p != "" {
				c.AllowedOrigins = append(c.AllowedOrigins, p)
			}
		}
	}
	c.CSRFEnabled = getenvBool("ROUNDJOB_CSRF_ENABLED", true)
	c.WSAgentEnabled = getenvBool("ROUNDJOB_WSAGENT_ENABLED", true)
	c.WSAgentHeartbeatTTL = getenvDuration("ROUNDJOB_WSAGENT_HEARTBEAT_TTL", 45*time.Second)
	c.WSAgentOrphanGrace = getenvDuration("ROUNDJOB_WSAGENT_ORPHAN_GRACE", 60*time.Second)
	c.WSAgentMaxLogBytes = getenvInt64("ROUNDJOB_WSAGENT_MAX_LOG_BYTES", 2*1024*1024)
	c.WSAgentLogRetentionDays = getenvInt("ROUNDJOB_WSAGENT_LOG_RETENTION_DAYS", 14)
	return c
}

// FromInternalConfig converts an internal/config.Config into an app.Config.
func FromInternalConfig(ic config.Config) Config {
	return Config{
		Env:                   ic.Env,
		HTTPAddr:              ic.HTTPAddr,
		DatabaseURL:           ic.DatabaseURL,
		RedisAddr:             ic.RedisAddr,
		RedisPassword:         ic.RedisPassword,
		RedisDB:               ic.RedisDB,
		AccessToken:           ic.AccessToken,
		AllowEmptyAccessToken: ic.AllowEmptyAccessToken,
		AdminUser:             ic.AdminUser,
		AdminPassword:         ic.AdminPassword,
		SessionSecret:         ic.SessionSecret,
		SessionTTL:            ic.SessionTTL,
		RegistryTTL:           ic.RegistryTTL,
		TriggerLockTTL:        ic.TriggerLockTTL,
		XXLPrefix:             ic.XXLPrefix,
		TriggerPath:           ic.TriggerPath,
		ExecutorHTTPTimeout:   ic.ExecutorHTTPTimeout,
		Timezone:              ic.Timezone,
		LogLevel:              ic.LogLevel,
		K8sEnabled:            ic.K8sEnabled,
		K8sKubeconfig:         ic.K8sKubeconfig,
		K8sInCluster:          ic.K8sInCluster,
		K8sDefaultCluster:     ic.K8sDefaultCluster,
		K8sNamespaceAllowlist: ic.K8sNamespaceAllowlist,
		InstanceID:            ic.InstanceID,
		AuthProvider:            "local",
		CSRFEnabled:             true,
		WSAgentEnabled:          true,
		WSAgentHeartbeatTTL:     45 * time.Second,
		WSAgentOrphanGrace:      60 * time.Second,
		WSAgentMaxLogBytes:      2 * 1024 * 1024,
		WSAgentLogRetentionDays: 14,
	}
}

func (c Config) toInternal() config.Config {
	return config.Config{
		Env:                   c.Env,
		HTTPAddr:              c.HTTPAddr,
		DatabaseURL:           c.DatabaseURL,
		RedisAddr:             c.RedisAddr,
		RedisPassword:         c.RedisPassword,
		RedisDB:               c.RedisDB,
		AccessToken:           c.AccessToken,
		AllowEmptyAccessToken: c.AllowEmptyAccessToken,
		AdminUser:             c.AdminUser,
		AdminPassword:         c.AdminPassword,
		SessionSecret:         c.SessionSecret,
		SessionTTL:            c.SessionTTL,
		RegistryTTL:           c.RegistryTTL,
		TriggerLockTTL:        c.TriggerLockTTL,
		XXLPrefix:             c.XXLPrefix,
		TriggerPath:           c.TriggerPath,
		ExecutorHTTPTimeout:   c.ExecutorHTTPTimeout,
		Timezone:              c.Timezone,
		LogLevel:              c.LogLevel,
		K8sEnabled:            c.K8sEnabled,
		K8sKubeconfig:         c.K8sKubeconfig,
		K8sInCluster:          c.K8sInCluster,
		K8sDefaultCluster:     c.K8sDefaultCluster,
		K8sNamespaceAllowlist: c.K8sNamespaceAllowlist,
		InstanceID:            c.InstanceID,
		PublicBaseURL:         c.PublicBaseURL,
		AllowedOrigins:        c.AllowedOrigins,
		CSRFEnabled:           c.CSRFEnabled,
	}
}

func (c Config) toConfigView() plugin.ConfigView {
	return plugin.ConfigView{
		Env:                   c.Env,
		InstanceID:            c.InstanceID,
		PublicBaseURL:         c.PublicBaseURL,
		AuthProvider:          c.AuthProvider,
		AccessToken:           c.AccessToken,
		AllowEmptyAccessToken: c.AllowEmptyAccessToken,
		XXLPrefix:             c.XXLPrefix,
		TriggerPath:           c.TriggerPath,
		RegistryTTL:           c.RegistryTTL,
		TriggerLockTTL:        c.TriggerLockTTL,
		ExecutorHTTPTimeout:   c.ExecutorHTTPTimeout,
		K8sEnabled:            c.K8sEnabled,
		K8sKubeconfig:         c.K8sKubeconfig,
		K8sInCluster:          c.K8sInCluster,
		K8sDefaultCluster:     c.K8sDefaultCluster,
		K8sNamespaceAllowlist: c.K8sNamespaceAllowlist,
		WSAgentEnabled:          c.WSAgentEnabled,
		WSAgentHeartbeatTTL:     c.WSAgentHeartbeatTTL,
		WSAgentOrphanGrace:      c.WSAgentOrphanGrace,
		WSAgentMaxLogBytes:      c.WSAgentMaxLogBytes,
		WSAgentLogRetentionDays: c.WSAgentLogRetentionDays,
		PluginConfigs:           c.PluginConfigs,
	}
}

// IsProduction reports whether production safety checks apply.
func (c Config) IsProduction() bool {
	return c.toInternal().IsProduction()
}

// EffectiveSessionSecret returns the configured secret or the development fallback.
func (c Config) EffectiveSessionSecret() (string, bool) {
	return c.toInternal().EffectiveSessionSecret()
}

// Location resolves the configured timezone.
func (c Config) Location() (*time.Location, error) {
	return c.toInternal().Location()
}

// Validate validates the full configuration including database and Redis URLs.
func (c Config) Validate() error {
	return c.validateWithDeps(false, false)
}

func (c Config) validateWithDeps(hasDB, hasRedis bool) error {
	ic := c.toInternal()
	if hasDB && ic.DatabaseURL == "" {
		ic.DatabaseURL = "in-memory"
	}
	if hasRedis && ic.RedisAddr == "" {
		ic.RedisAddr = "injected"
	}
	if err := ic.Validate(); err != nil {
		return err
	}
	if c.WSAgentHeartbeatTTL < 0 {
		return fmt.Errorf("ROUNDJOB_WSAGENT_HEARTBEAT_TTL must be >= 0")
	}
	if c.WSAgentOrphanGrace < 0 {
		return fmt.Errorf("ROUNDJOB_WSAGENT_ORPHAN_GRACE must be >= 0")
	}
	if c.WSAgentMaxLogBytes < 0 {
		return fmt.Errorf("ROUNDJOB_WSAGENT_MAX_LOG_BYTES must be >= 0")
	}
	if c.WSAgentLogRetentionDays < 0 {
		return fmt.Errorf("ROUNDJOB_WSAGENT_LOG_RETENTION_DAYS must be >= 0")
	}
	return nil
}

func applyDefaults(c Config) Config {
	if strings.TrimSpace(c.Env) == "" {
		c.Env = "development"
	}
	c.Env = strings.ToLower(strings.TrimSpace(c.Env))
	if strings.TrimSpace(c.HTTPAddr) == "" {
		c.HTTPAddr = ":8080"
	}
	if strings.TrimSpace(c.AdminUser) == "" {
		c.AdminUser = "admin"
	}
	if c.SessionTTL <= 0 {
		c.SessionTTL = 24 * time.Hour
	}
	if c.RegistryTTL <= 0 {
		c.RegistryTTL = 90 * time.Second
	}
	if c.TriggerLockTTL <= 0 {
		c.TriggerLockTTL = 60 * time.Second
	}
	if strings.TrimSpace(c.XXLPrefix) == "" {
		c.XXLPrefix = "/xxl-job-admin"
	}
	if !strings.HasPrefix(c.XXLPrefix, "/") {
		c.XXLPrefix = "/" + c.XXLPrefix
	}
	c.XXLPrefix = strings.TrimRight(c.XXLPrefix, "/")
	if strings.TrimSpace(c.TriggerPath) == "" {
		c.TriggerPath = "/run"
	}
	if !strings.HasPrefix(c.TriggerPath, "/") {
		c.TriggerPath = "/" + c.TriggerPath
	}
	if c.ExecutorHTTPTimeout <= 0 {
		c.ExecutorHTTPTimeout = 3 * time.Second
	}
	if strings.TrimSpace(c.LogLevel) == "" {
		c.LogLevel = "info"
	}
	if strings.TrimSpace(c.K8sDefaultCluster) == "" {
		c.K8sDefaultCluster = "default"
	}
	if strings.TrimSpace(c.InstanceID) == "" {
		host, _ := os.Hostname()
		if host == "" {
			host = "roundjob"
		}
		c.InstanceID = fmt.Sprintf("%s-%d", host, os.Getpid())
	}
	if strings.TrimSpace(c.AuthProvider) == "" {
		c.AuthProvider = "local"
	}
	if c.WSAgentHeartbeatTTL <= 0 {
		c.WSAgentHeartbeatTTL = 45 * time.Second
	}
	if c.WSAgentOrphanGrace <= 0 {
		c.WSAgentOrphanGrace = 60 * time.Second
	}
	if c.WSAgentMaxLogBytes <= 0 {
		c.WSAgentMaxLogBytes = 2 * 1024 * 1024
	}
	if c.WSAgentLogRetentionDays <= 0 {
		c.WSAgentLogRetentionDays = 14
	}
	return c
}

func getenvBool(key string, fallback bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	switch strings.ToLower(v) {
	case "1", "t", "true", "y", "yes", "on":
		return true
	case "0", "f", "false", "n", "no", "off":
		return false
	default:
		return fallback
	}
}

func getenvDuration(key string, fallback time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fallback
	}
	return d
}

func getenvInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

func getenvInt64(key string, fallback int64) int64 {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return fallback
	}
	return n
}
