package cronjob

import "strings"

// EffectiveAllow intersects a stored cluster allow-list with the process cap.
// all is true only when both sides contain "*". Otherwise names is the
// intersection. A stored "*" is the process cap, not every namespace the
// ServiceAccount can see. An empty intersection is an error.
func EffectiveAllow(cap, clusterAllow string) (all bool, names []string, err error) {
	hard := splitAllow(cap)
	if len(hard) == 0 {
		return false, nil, invalidf("ROUNDJOB_K8S_NAMESPACE_ALLOWLIST is empty")
	}
	got := splitAllow(clusterAllow)
	if len(got) == 0 {
		return false, nil, invalidf("cluster has an empty namespace allow-list")
	}
	if err := validateAllowTokens(hard); err != nil {
		return false, nil, err
	}
	if err := validateAllowTokens(got); err != nil {
		return false, nil, err
	}
	hardStar := hasStar(hard)
	gotStar := hasStar(got)
	if hardStar && gotStar {
		return true, nil, nil
	}
	if gotStar {
		return false, filterStar(hard), nil
	}
	if hardStar {
		return false, dedupe(filterStar(got)), nil
	}
	allow := map[string]struct{}{}
	for _, h := range hard {
		if h != "*" {
			allow[h] = struct{}{}
		}
	}
	var out []string
	seen := map[string]struct{}{}
	for _, n := range got {
		if _, ok := allow[n]; !ok {
			continue
		}
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	if len(out) == 0 {
		return false, nil, invalidf("namespace allow-list is outside ROUNDJOB_K8S_NAMESPACE_ALLOWLIST")
	}
	return false, out, nil
}

// NormalizeAllowlist stores a cluster allow-list that is a subset of the process cap.
// A requested "*" is saved as the explicit cap when the cap itself is not "*".
// Names outside the cap are rejected instead of being dropped silently.
func NormalizeAllowlist(cap, requested string) (string, error) {
	hard := splitAllow(cap)
	if len(hard) == 0 {
		return "", invalidf("ROUNDJOB_K8S_NAMESPACE_ALLOWLIST is empty")
	}
	req := splitAllow(requested)
	if len(req) == 0 {
		return "", invalidf("namespace allow-list is required")
	}
	if err := validateAllowTokens(hard); err != nil {
		return "", err
	}
	if err := validateAllowTokens(req); err != nil {
		return "", err
	}
	hardStar := hasStar(hard)
	if hasStar(req) {
		for _, n := range req {
			if n == "*" {
				continue
			}
			if !hardStar && !containsAllow(hard, n) {
				return "", invalidf("namespace %s is outside ROUNDJOB_K8S_NAMESPACE_ALLOWLIST", n)
			}
		}
		if hardStar {
			return "*", nil
		}
		return strings.Join(filterStar(hard), ","), nil
	}
	if !hardStar {
		for _, n := range req {
			if !containsAllow(hard, n) {
				return "", invalidf("namespace %s is outside ROUNDJOB_K8S_NAMESPACE_ALLOWLIST", n)
			}
		}
	}
	return strings.Join(dedupe(req), ","), nil
}

// ValidateNamespaceCap checks the process allow-list. Empty is valid and denies every call.
func ValidateNamespaceCap(cap string) error {
	tokens := splitAllow(cap)
	if len(tokens) == 0 {
		return nil
	}
	return validateAllowTokens(tokens)
}

func validateAllowTokens(tokens []string) error {
	for _, n := range tokens {
		if n != "*" && !validNamespace(n) {
			return invalidf("namespace allow-list entry %q is not a DNS-1123 label or *", n)
		}
	}
	return nil
}

func hasStar(items []string) bool {
	for _, n := range items {
		if n == "*" {
			return true
		}
	}
	return false
}

func filterStar(items []string) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, n := range items {
		if n == "*" {
			continue
		}
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	return out
}

func dedupe(items []string) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, n := range items {
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	return out
}

func containsAllow(items []string, want string) bool {
	for _, n := range items {
		if n == want {
			return true
		}
	}
	return false
}
