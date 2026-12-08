// Package job validates executor apps and job definitions.
package job

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/roundjob/roundjob/internal/cronexpr"
	"github.com/roundjob/roundjob/internal/store"
)

const (
	RouteAppRound = "APP_ROUND"
	RouteJobRound = "JOB_ROUND"
	RouteRandom   = "RANDOM"
	RouteFailover = "FAILOVER"
	RouteBusyover = "BUSYOVER"

	// RouteRound is the XXL-JOB name for per-job round-robin. It is stored as JOB_ROUND.
	RouteRound = "ROUND"

	BlockSerial  = "SERIAL_EXECUTION"
	BlockDiscard = "DISCARD_LATER"
	BlockCover   = "COVER_EARLY"

	GlueBean         = "BEAN"
	MisfireDoNothing = "DO_NOTHING"
	AddressAuto      = 0
	AddressManual    = 1
)

var appNameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)

// NormalizeApp trims fields and checks the app name, trigger path, and address mode.
func NormalizeApp(a *store.App) error {
	a.AppName = strings.TrimSpace(a.AppName)
	a.Title = strings.TrimSpace(a.Title)
	a.AddressList = strings.TrimSpace(a.AddressList)
	path, err := NormalizeTriggerPath(a.TriggerPath)
	if err != nil {
		return err
	}
	a.TriggerPath = path
	if !appNameRe.MatchString(a.AppName) {
		return fmt.Errorf("appName must match %s", appNameRe.String())
	}
	if a.Title == "" {
		return fmt.Errorf("title is required")
	}
	switch a.AddressType {
	case AddressAuto:
		a.AddressList = ""
	case AddressManual:
		addrs := ManualAddresses(a.AddressList)
		if len(addrs) == 0 {
			return fmt.Errorf("manual registration requires at least one address")
		}
		for _, addr := range addrs {
			if err := ValidateAddress(addr); err != nil {
				return err
			}
		}
		a.AddressList = strings.Join(addrs, ",")
	default:
		return fmt.Errorf("addressType must be 0 (auto) or 1 (manual)")
	}
	return nil
}

// NormalizeJob trims fields, maps the ROUND alias, and checks cron plus strategies.
func NormalizeJob(j *store.Job) error {
	j.AppName = strings.TrimSpace(j.AppName)
	j.JobDesc = strings.TrimSpace(j.JobDesc)
	j.Cron = strings.TrimSpace(j.Cron)
	j.RouteStrategy = strings.ToUpper(strings.TrimSpace(j.RouteStrategy))
	j.BlockStrategy = strings.ToUpper(strings.TrimSpace(j.BlockStrategy))
	j.ExecutorHandler = strings.TrimSpace(j.ExecutorHandler)
	j.GlueType = strings.ToUpper(strings.TrimSpace(j.GlueType))
	j.MisfireStrategy = strings.ToUpper(strings.TrimSpace(j.MisfireStrategy))
	j.Author = strings.TrimSpace(j.Author)
	j.AlarmEmail = strings.TrimSpace(j.AlarmEmail)
	if !appNameRe.MatchString(j.AppName) {
		return fmt.Errorf("appName must match %s", appNameRe.String())
	}
	if j.JobDesc == "" {
		return fmt.Errorf("jobDesc is required")
	}
	if j.ExecutorHandler == "" {
		return fmt.Errorf("executorHandler is required")
	}
	if _, err := cronexpr.Parse(j.Cron); err != nil {
		return err
	}
	if j.RouteStrategy == RouteRound {
		j.RouteStrategy = RouteJobRound
	}
	switch j.RouteStrategy {
	case RouteAppRound, RouteJobRound, RouteRandom, RouteFailover, RouteBusyover:
	default:
		return fmt.Errorf("routeStrategy must be APP_ROUND, JOB_ROUND, ROUND, RANDOM, FAILOVER, or BUSYOVER")
	}
	if j.BlockStrategy == "" {
		j.BlockStrategy = BlockSerial
	}
	switch j.BlockStrategy {
	case BlockSerial, BlockDiscard, BlockCover:
	default:
		return fmt.Errorf("blockStrategy must be SERIAL_EXECUTION, DISCARD_LATER, or COVER_EARLY")
	}
	if j.GlueType == "" {
		j.GlueType = GlueBean
	}
	if j.GlueType != GlueBean {
		return fmt.Errorf("only BEAN glue type is supported")
	}
	if j.MisfireStrategy == "" {
		j.MisfireStrategy = MisfireDoNothing
	}
	if j.MisfireStrategy != MisfireDoNothing {
		return fmt.Errorf("only DO_NOTHING misfire strategy is supported; missed seconds are not replayed")
	}
	if j.ExecutorTimeout < 0 {
		return fmt.Errorf("executorTimeout must be >= 0")
	}
	if j.FailRetryCount < 0 || j.FailRetryCount > 10 {
		return fmt.Errorf("failRetryCount must be between 0 and 10")
	}
	return nil
}

// NormalizeTriggerPath accepts an empty path (inherit the process default),
// "/run", "/trigger", or any other absolute path. Relative paths are rejected.
func NormalizeTriggerPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", nil
	}
	if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, " \t?#\\") || strings.Contains(p, "..") || len(p) > 128 {
		return "", fmt.Errorf("triggerPath must be empty or an absolute path such as /run or /trigger")
	}
	return p, nil
}

// NormalizeAddress trims space and trailing slashes so registry keys and
// manual lists do not store the same executor twice.
func NormalizeAddress(addr string) string {
	return strings.TrimRight(strings.TrimSpace(addr), "/")
}

// ManualAddresses splits a comma-separated address list, trims, and dedupes.
func ManualAddresses(list string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, part := range strings.Split(list, ",") {
		addr := NormalizeAddress(part)
		if addr == "" {
			continue
		}
		if _, ok := seen[addr]; ok {
			continue
		}
		seen[addr] = struct{}{}
		out = append(out, addr)
	}
	return out
}

// ValidateAddress requires an absolute http(s) URL with a host.
func ValidateAddress(addr string) error {
	u, err := url.Parse(addr)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("address %q must be an absolute http(s) URL", addr)
	}
	if len(addr) > 512 {
		return fmt.Errorf("address is too long")
	}
	return nil
}

// ValidAppName reports whether name can be a registry key.
func ValidAppName(name string) bool {
	return appNameRe.MatchString(name)
}
