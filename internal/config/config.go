// Package config loads RoundJob from the environment.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/roundjob/roundjob/internal/job"
	"github.com/roundjob/roundjob/internal/k8s/cronjob"
)

const devSessionSecret = "dev-only-session-secret-change-me"

// Config is the process configuration. Every replica of a cluster must share
// the database, Redis, access token, and session secret.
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
	// ShutdownDrain is how long to wait for in-flight fires after the process stops accepting new ones.
	// Zero means 30s, applied by DrainTimeout.
	ShutdownDrain time.Duration
	// LogRetention is how long job_logs rows are kept. Zero disables cleanup.
	LogRetention        time.Duration
	XXLPrefix           string
	TriggerPath         string
	ExecutorHTTPTimeout time.Duration
	// AlertWebhookURL receives JSON when a trigger fails, a callback reports
	// handleCode >= 500, or an execution times out. Empty disables delivery.
	// alarmEmail is included in the payload and is not sent as mail.
	AlertWebhookURL       string
	AlertWebhookTimeout   time.Duration
	Timezone              string
	LogLevel              string
	K8sEnabled            bool
	K8sKubeconfig         string
	K8sKubeconfigDir      string
	K8sInCluster          bool
	K8sDefaultCluster     string
	K8sNamespaceAllowlist string
	// ExecutorAddressAllowlist restricts where the access token may be sent.
	// Empty means any host that is not link-local, metadata, unspecified, or multicast.
	ExecutorAddressAllowlist string
	// ExecutorAllowLoopback permits 127.0.0.0/8 and ::1 when the allowlist is empty.
	// Production defaults this to false. An allowlist entry can still name loopback explicitly.
	ExecutorAllowLoopback bool
	InstanceID            string
	// invalidEnv is set when a present ROUNDJOB_* value cannot be parsed.
	// Empty values still use defaults. Validate fails closed on these.
	invalidEnv []string
}

// Load reads ROUNDJOB_* variables. Missing optional values receive development defaults.
// A value that is present but cannot be parsed is recorded and Validate rejects it
// in every environment, including development. It does not silently fall back.
func Load() Config {
	host, _ := os.Hostname()
	if host == "" {
		host = "roundjob"
	}
	var problems []string
	c := Config{
		Env:                      getenv("ROUNDJOB_ENV", "development"),
		HTTPAddr:                 getenv("ROUNDJOB_HTTP_ADDR", ":8080"),
		DatabaseURL:              os.Getenv("ROUNDJOB_DATABASE_URL"),
		RedisAddr:                os.Getenv("ROUNDJOB_REDIS_ADDR"),
		RedisPassword:            os.Getenv("ROUNDJOB_REDIS_PASSWORD"),
		RedisDB:                  getenvInt("ROUNDJOB_REDIS_DB", 0, &problems),
		AccessToken:              os.Getenv("ROUNDJOB_ACCESS_TOKEN"),
		AllowEmptyAccessToken:    getenvBool("ROUNDJOB_ALLOW_EMPTY_ACCESS_TOKEN", false, &problems),
		AdminUser:                getenv("ROUNDJOB_ADMIN_USER", "admin"),
		AdminPassword:            os.Getenv("ROUNDJOB_ADMIN_PASSWORD"),
		SessionSecret:            os.Getenv("ROUNDJOB_SESSION_SECRET"),
		SessionTTL:               getenvDuration("ROUNDJOB_SESSION_TTL", 24*time.Hour, &problems),
		RegistryTTL:              getenvDuration("ROUNDJOB_REGISTRY_TTL", 90*time.Second, &problems),
		TriggerLockTTL:           getenvDuration("ROUNDJOB_TRIGGER_LOCK_TTL", 60*time.Second, &problems),
		ShutdownDrain:            getenvDuration("ROUNDJOB_SHUTDOWN_DRAIN", 30*time.Second, &problems),
		LogRetention:             getenvDuration("ROUNDJOB_LOG_RETENTION", 30*24*time.Hour, &problems),
		XXLPrefix:                getenv("ROUNDJOB_XXL_PREFIX", "/xxl-job-admin"),
		TriggerPath:              getenv("ROUNDJOB_EXECUTOR_TRIGGER_PATH", "/run"),
		ExecutorHTTPTimeout:      getenvDuration("ROUNDJOB_EXECUTOR_HTTP_TIMEOUT", 3*time.Second, &problems),
		AlertWebhookURL:          strings.TrimSpace(os.Getenv("ROUNDJOB_ALERT_WEBHOOK_URL")),
		AlertWebhookTimeout:      getenvDuration("ROUNDJOB_ALERT_WEBHOOK_TIMEOUT", 5*time.Second, &problems),
		Timezone:                 getenv("ROUNDJOB_TIMEZONE", "Local"),
		LogLevel:                 getenv("ROUNDJOB_LOG_LEVEL", "info"),
		K8sEnabled:               getenvBool("ROUNDJOB_K8S_ENABLED", true, &problems),
		K8sKubeconfig:            os.Getenv("ROUNDJOB_K8S_KUBECONFIG"),
		K8sKubeconfigDir:         os.Getenv("ROUNDJOB_K8S_KUBECONFIG_DIR"),
		K8sInCluster:             getenvBool("ROUNDJOB_K8S_IN_CLUSTER", false, &problems),
		K8sDefaultCluster:        getenv("ROUNDJOB_K8S_DEFAULT_CLUSTER", "default"),
		K8sNamespaceAllowlist:    os.Getenv("ROUNDJOB_K8S_NAMESPACE_ALLOWLIST"),
		ExecutorAddressAllowlist: os.Getenv("ROUNDJOB_EXECUTOR_ADDRESS_ALLOWLIST"),
		InstanceID:               getenv("ROUNDJOB_INSTANCE_ID", fmt.Sprintf("%s-%d", host, os.Getpid())),
	}
	c.XXLPrefix = normalizePrefix(c.XXLPrefix)
	c.TriggerPath = normalizePath(c.TriggerPath)
	c.Env = strings.ToLower(strings.TrimSpace(c.Env))
	c.ExecutorAllowLoopback = c.loadAllowLoopback(&problems)
	c.invalidEnv = problems
	return c
}

// IsProduction reports whether dangerous defaults must be refused.
func (c Config) IsProduction() bool {
	return c.Env == "production" || c.Env == "prod"
}

// Validate rejects a production process that would speak the executor
// protocol without an access token, or that would mint unauthenticated sessions.
func (c Config) Validate() error {
	if len(c.invalidEnv) > 0 {
		return fmt.Errorf("invalid environment: %s", strings.Join(c.invalidEnv, "; "))
	}
	switch c.Env {
	case "development", "dev", "production", "prod":
	default:
		return fmt.Errorf("ROUNDJOB_ENV %q must be development, dev, production, or prod", c.Env)
	}
	switch strings.ToLower(strings.TrimSpace(c.LogLevel)) {
	case "", "debug", "info", "warn", "warning", "error":
	default:
		return fmt.Errorf("ROUNDJOB_LOG_LEVEL %q must be debug, info, warn, or error", c.LogLevel)
	}
	if c.DatabaseURL == "" {
		return fmt.Errorf("ROUNDJOB_DATABASE_URL is required")
	}
	if c.RedisAddr == "" {
		return fmt.Errorf("ROUNDJOB_REDIS_ADDR is required")
	}
	if c.RegistryTTL < time.Second {
		return fmt.Errorf("ROUNDJOB_REGISTRY_TTL must be at least 1s")
	}
	if c.TriggerLockTTL < time.Second {
		return fmt.Errorf("ROUNDJOB_TRIGGER_LOCK_TTL must be at least 1s")
	}
	if c.ShutdownDrain < 0 {
		return fmt.Errorf("ROUNDJOB_SHUTDOWN_DRAIN must not be negative")
	}
	if c.LogRetention < 0 {
		return fmt.Errorf("ROUNDJOB_LOG_RETENTION must not be negative")
	}
	if c.ExecutorHTTPTimeout <= 0 {
		return fmt.Errorf("ROUNDJOB_EXECUTOR_HTTP_TIMEOUT must be positive")
	}
	if c.AlertWebhookURL != "" && c.AlertWebhookTimeout <= 0 {
		return fmt.Errorf("ROUNDJOB_ALERT_WEBHOOK_TIMEOUT must be positive")
	}
	if c.XXLPrefix == "/api" || c.XXLPrefix == "/k8s" || strings.HasPrefix(c.XXLPrefix, "/api/") || strings.HasPrefix(c.XXLPrefix, "/k8s/") {
		return fmt.Errorf("ROUNDJOB_XXL_PREFIX %q collides with the console API", c.XXLPrefix)
	}
	if _, err := c.Location(); err != nil {
		return err
	}
	if c.IsProduction() {
		if strings.TrimSpace(c.AccessToken) == "" && !c.AllowEmptyAccessToken {
			return fmt.Errorf("ROUNDJOB_ACCESS_TOKEN is empty; set a token or explicitly set ROUNDJOB_ALLOW_EMPTY_ACCESS_TOKEN=true to acknowledge open executor traffic")
		}
		if len(c.SessionSecret) < 16 || c.SessionSecret == devSessionSecret {
			return fmt.Errorf("ROUNDJOB_SESSION_SECRET must be at least 16 characters in production")
		}
	}
	policy, err := c.AddressPolicy()
	if err != nil {
		return err
	}
	if c.AlertWebhookURL != "" {
		if err := policy.CheckURL(c.AlertWebhookURL); err != nil {
			return fmt.Errorf("ROUNDJOB_ALERT_WEBHOOK_URL: %w", err)
		}
	}
	if err := cronjob.ValidateNamespaceCap(c.K8sNamespaceAllowlist); err != nil {
		return fmt.Errorf("ROUNDJOB_K8S_NAMESPACE_ALLOWLIST: %w", err)
	}
	dir, err := c.KubeconfigDirectory()
	if err != nil {
		return err
	}
	if strings.TrimSpace(c.K8sKubeconfig) != "" {
		if err := cronjob.KubeconfigAllowed(dir, c.K8sKubeconfig); err != nil {
			return fmt.Errorf("ROUNDJOB_K8S_KUBECONFIG: %w", err)
		}
	}
	return nil
}

// AddressPolicy is the executor dial policy. The allowlist cannot permit
// link-local or metadata destinations.
func (c Config) AddressPolicy() (job.AddressPolicy, error) {
	return job.ParseAddressPolicy(c.ExecutorAddressAllowlist, !c.ExecutorAllowLoopback)
}

// KubeconfigDirectory is ROUNDJOB_K8S_KUBECONFIG_DIR, or the directory of
// ROUNDJOB_K8S_KUBECONFIG when the dir is unset. An empty result means file
// kubeconfigs are refused.
func (c Config) KubeconfigDirectory() (string, error) {
	dir := strings.TrimSpace(c.K8sKubeconfigDir)
	if dir == "" {
		kubeconfig := strings.TrimSpace(c.K8sKubeconfig)
		if kubeconfig == "" {
			return "", nil
		}
		cleaned := filepath.Clean(kubeconfig)
		if !filepath.IsAbs(cleaned) {
			return "", fmt.Errorf("ROUNDJOB_K8S_KUBECONFIG must be absolute when ROUNDJOB_K8S_KUBECONFIG_DIR is unset")
		}
		dir = filepath.Dir(cleaned)
	}
	dir = filepath.Clean(dir)
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("ROUNDJOB_K8S_KUBECONFIG_DIR must be an absolute path")
	}
	return dir, nil
}

func (c Config) loadAllowLoopback(problems *[]string) bool {
	v := strings.TrimSpace(os.Getenv("ROUNDJOB_EXECUTOR_ALLOW_LOOPBACK"))
	if v == "" {
		return !c.IsProduction()
	}
	return getenvBool("ROUNDJOB_EXECUTOR_ALLOW_LOOPBACK", false, problems)
}

// EffectiveSessionSecret returns the configured secret, or a logged development
// fallback. Production must set the secret; Validate enforces that.
func (c Config) EffectiveSessionSecret() (string, bool) {
	if c.SessionSecret != "" {
		return c.SessionSecret, false
	}
	return devSessionSecret, true
}

// DrainTimeout is ROUNDJOB_SHUTDOWN_DRAIN, or 30s when that value is unset or zero.
func (c Config) DrainTimeout() time.Duration {
	if c.ShutdownDrain <= 0 {
		return 30 * time.Second
	}
	return c.ShutdownDrain
}

// Location resolves ROUNDJOB_TIMEZONE. "Local" uses the process local zone.
func (c Config) Location() (*time.Location, error) {
	name := c.Timezone
	if name == "" || strings.EqualFold(name, "local") {
		return time.Local, nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("ROUNDJOB_TIMEZONE %q: %w", name, err)
	}
	return loc, nil
}

func normalizePrefix(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		p = "/xxl-job-admin"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return strings.TrimRight(p, "/")
}

func normalizePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		p = "/run"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
}

func getenv(key, fallback string) string {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	return v
}

func getenvInt(key string, fallback int, problems *[]string) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		*problems = append(*problems, fmt.Sprintf("%s=%q is not an integer", key, v))
		return fallback
	}
	return n
}

func getenvBool(key string, fallback bool, problems *[]string) bool {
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
		*problems = append(*problems, fmt.Sprintf("%s=%q is not a boolean", key, v))
		return fallback
	}
}

func getenvDuration(key string, fallback time.Duration, problems *[]string) time.Duration {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		*problems = append(*problems, fmt.Sprintf("%s=%q is not a duration", key, v))
		return fallback
	}
	return d
}
