package auth

import (
	"fmt"
	"strings"
	"time"
)

// Grant represents a parsed dynamic resource authorization entry.
type Grant struct {
	ID          int64
	Provider    string
	Subject     string
	PluginID    string
	AppPattern  string
	JobPattern  string
	Actions     []string
	ParamBounds *ParamBounds
	Enabled     bool
	ExpiresAt   *time.Time
}

// Authorizer evaluates RBAC + dynamic grants + ParamBounds guardrails.
type Authorizer struct{}

// NewAuthorizer constructs an Authorizer.
func NewAuthorizer() *Authorizer {
	return &Authorizer{}
}

// Can evaluates whether principal p is authorized to perform action on scope at nowUTC.
//
// Precedence rules:
//  1. nil principal, inactive user, empty role, or PENDING role -> always denied.
//  2. ADMIN -> always allowed with unbounded (nil) ParamBounds.
//  3. Matching enabled, non-expired grants are evaluated strictly scoped by
//     (provider, subject) and segment-aware wildcards (PluginID, AppName, Handler / job:<id>).
//  4. If baseAllowed is true, action is allowed and any matching grants attach their
//     strictest intersected ParamBounds (guardrails cannot be bypassed).
//  5. If baseAllowed is false, at least one matching grant is required; multiple
//     additive grants combine via UnionBounds.
func (a *Authorizer) Can(
	p *Principal,
	isActive bool,
	baseAllowed bool,
	grants []Grant,
	scope ResourceScope,
	action string,
	nowUTC time.Time,
) (bool, *ParamBounds) {
	if p == nil || !isActive {
		return false, nil
	}
	role := strings.ToUpper(strings.TrimSpace(p.Role))
	if role == "" || role == "PENDING" {
		return false, nil
	}
	if role == "ADMIN" {
		return true, nil
	}

	effProvider := strings.TrimSpace(p.Provider)
	if effProvider == "" {
		effProvider = "local"
	}
	effSubject := strings.TrimSpace(p.Subject)
	if effSubject == "" {
		effSubject = strings.TrimSpace(p.Username)
	}
	if effSubject == "" {
		return false, nil
	}
	if nowUTC.IsZero() {
		nowUTC = time.Now().UTC()
	} else {
		nowUTC = nowUTC.UTC()
	}

	matchedGrant := false
	hasUnboundedGrant := false
	var combinedAdditive *ParamBounds
	var strictestBaseBounds *ParamBounds

	for _, g := range grants {
		if !g.Enabled {
			continue
		}
		gProv := strings.TrimSpace(g.Provider)
		if gProv == "" {
			gProv = "local"
		}
		if !strings.EqualFold(gProv, effProvider) || g.Subject != effSubject {
			continue
		}
		if g.ExpiresAt != nil && !g.ExpiresAt.UTC().After(nowUTC) {
			continue
		}
		if !MatchSegmentPattern(g.PluginID, scope.PluginID) {
			continue
		}
		if !MatchSegmentPattern(g.AppPattern, scope.AppName) {
			continue
		}
		if !matchJobTarget(g.JobPattern, scope) {
			continue
		}
		if !grantHasAction(g.Actions, action) {
			continue
		}

		b := g.ParamBounds.Clone()
		if b != nil && !b.IsEmpty() {
			if strictestBaseBounds == nil {
				strictestBaseBounds = b
			} else {
				strictestBaseBounds = IntersectBounds(strictestBaseBounds, b)
			}
		}

		if !matchedGrant {
			matchedGrant = true
			if b == nil || b.IsEmpty() {
				hasUnboundedGrant = true
			} else {
				combinedAdditive = b
			}
		} else if !hasUnboundedGrant {
			if b == nil || b.IsEmpty() {
				hasUnboundedGrant = true
				combinedAdditive = nil
			} else {
				combinedAdditive = UnionBounds(combinedAdditive, b)
			}
		}
	}

	if baseAllowed {
		return true, strictestBaseBounds
	}
	if !matchedGrant {
		return false, nil
	}
	if hasUnboundedGrant {
		return true, nil
	}
	return true, combinedAdditive
}

// EffectiveCapabilities computes coarse UI visibility flags across actions.
// Server-side Can() remains authoritative on concrete targets.
func (a *Authorizer) EffectiveCapabilities(
	p *Principal,
	isActive bool,
	baseAllowedFn func(action string) bool,
	grants []Grant,
	allActions []string,
	nowUTC time.Time,
) map[string]bool {
	caps := make(map[string]bool, len(allActions))
	if p == nil || !isActive {
		return caps
	}
	role := strings.ToUpper(strings.TrimSpace(p.Role))
	if role == "" || role == "PENDING" {
		return caps
	}
	if role == "ADMIN" {
		for _, act := range allActions {
			caps[act] = true
		}
		return caps
	}

	effProvider := strings.TrimSpace(p.Provider)
	if effProvider == "" {
		effProvider = "local"
	}
	effSubject := strings.TrimSpace(p.Subject)
	if effSubject == "" {
		effSubject = strings.TrimSpace(p.Username)
	}
	if nowUTC.IsZero() {
		nowUTC = time.Now().UTC()
	} else {
		nowUTC = nowUTC.UTC()
	}

	for _, act := range allActions {
		if baseAllowedFn != nil && baseAllowedFn(act) {
			caps[act] = true
			continue
		}
		for _, g := range grants {
			if !g.Enabled {
				continue
			}
			gProv := strings.TrimSpace(g.Provider)
			if gProv == "" {
				gProv = "local"
			}
			if !strings.EqualFold(gProv, effProvider) || g.Subject != effSubject {
				continue
			}
			if g.ExpiresAt != nil && !g.ExpiresAt.UTC().After(nowUTC) {
				continue
			}
			if grantHasAction(g.Actions, act) {
				caps[act] = true
				break
			}
		}
	}
	return caps
}

func matchJobTarget(pattern string, scope ResourceScope) bool {
	if MatchSegmentPattern(pattern, scope.Handler) {
		return true
	}
	if scope.JobID > 0 {
		idTarget := fmt.Sprintf("job:%d", scope.JobID)
		if MatchSegmentPattern(pattern, idTarget) {
			return true
		}
	}
	return false
}

func grantHasAction(actions []string, want string) bool {
	for _, a := range actions {
		a = strings.TrimSpace(a)
		if a == "*" || a == want {
			return true
		}
	}
	return false
}
