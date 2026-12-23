package auth_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/roundjob/roundjob/pkg/auth"
)

func TestSegmentPatternValidationAndMatching(t *testing.T) {
	invalid := []string{"", "pay*", "*pay", "a*b", "pay-**-us", "-pay", "pay-", "pay--us"}
	for _, pat := range invalid {
		if err := auth.ValidatePattern(pat); err == nil {
			t.Fatalf("expected invalid pattern %q to be rejected", pat)
		}
		if auth.MatchSegmentPattern(pat, "pay-us") {
			t.Fatalf("invalid pattern %q must fail closed", pat)
		}
	}

	cases := []struct {
		pattern string
		target  string
		want    bool
	}{
		{"*", "", true},
		{"*", "anything", true},
		{"**", "a-b-c", true},
		{"pay-*", "pay-us", true},
		{"pay-*", "payroll", false},
		{"pay-*", "pay_us", false},
		{"pay-*", "pay-us-east", false},
		{"pay-*", "", false},
		{"pay-*", "*", false},
		{"pay-**", "pay-us", true},
		{"pay-**", "pay-us-east", true},
		{"pay-**", "payroll", false},
		{"pay-**", "pay_us", false},
		{"ns:app_1", "ns:app_1", true},
		{"ns:*", "ns:app", true},
		{"ns:*", "ns:app_1", false},
		{"ns:**", "ns:app_1", true},
	}
	for _, tc := range cases {
		if got := auth.MatchSegmentPattern(tc.pattern, tc.target); got != tc.want {
			t.Errorf("MatchSegmentPattern(%q, %q) = %v, want %v", tc.pattern, tc.target, got, tc.want)
		}
	}
}

func TestAuthorizerIsolationExpiryPendingAndBounds(t *testing.T) {
	az := auth.NewAuthorizer()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	past := now.Add(-time.Minute)
	future := now.Add(time.Hour)

	scope := auth.ResourceScope{PluginID: "xxl", AppName: "billing", Handler: "syncReport", JobID: 10}

	// Cross-provider isolation: grant belongs to local:alice, must NEVER apply to oidc:alice.
	grants := []auth.Grant{
		{
			ID:         1,
			Provider:   "local",
			Subject:    "alice",
			PluginID:   "xxl",
			AppPattern: "billing",
			JobPattern: "syncReport",
			Actions:    []string{"job:trigger"},
			ParamBounds: &auth.ParamBounds{
				AllowedValues:     map[string][]string{"region": {"us", "eu"}},
				MaxTimeWindowDays: 7,
			},
			Enabled:   true,
			ExpiresAt: &future,
		},
		{
			ID:        2,
			Provider:  "oidc",
			Subject:   "alice",
			PluginID:  "*",
			AppPattern: "*",
			JobPattern: "*",
			Actions:   []string{"*"},
			Enabled:   true,
			ExpiresAt: &past, // Expired -> ignored
		},
	}

	oidcAlice := &auth.Principal{Subject: "alice", Username: "alice", Role: "VIEWER", Provider: "oidc"}
	if ok, _ := az.Can(oidcAlice, true, false, grants, scope, "job:trigger", now); ok {
		t.Fatal("cross-provider grant leak or expired grant honored for oidc:alice")
	}

	localAlice := &auth.Principal{Subject: "alice", Username: "alice", Role: "VIEWER", Provider: "local"}
	ok, bounds := az.Can(localAlice, true, false, grants, scope, "job:trigger", now)
	if !ok || bounds == nil || len(bounds.AllowedValues["region"]) != 2 || bounds.MaxTimeWindowDays != 7 {
		t.Fatalf("expected valid grant for local:alice, got ok=%v bounds=%+v", ok, bounds)
	}

	// Handler-only matching: job_desc must not match (caller only passes Handler).
	wrongHandler := auth.ResourceScope{PluginID: "xxl", AppName: "billing", Handler: "otherHandler", JobID: 10}
	if ok, _ := az.Can(localAlice, true, false, grants, wrongHandler, "job:trigger", now); ok {
		t.Fatal("expected mismatch on different handler")
	}

	// PENDING role and inactive user must ALWAYS be denied even with grants.
	pendingUser := &auth.Principal{Subject: "alice", Username: "alice", Role: "PENDING", Provider: "local"}
	if ok, _ := az.Can(pendingUser, true, true, grants, scope, "job:trigger", now); ok {
		t.Fatal("PENDING user must be denied")
	}
	if ok, _ := az.Can(localAlice, false, true, grants, scope, "job:trigger", now); ok {
		t.Fatal("inactive user must be denied")
	}

	// Operator baseAllowed=true + grant with tighter bounds -> IntersectBounds applies strictest-wins.
	tightGrants := []auth.Grant{
		{
			ID:         3,
			Provider:   "local",
			Subject:    "op1",
			PluginID:   "xxl",
			AppPattern: "billing",
			JobPattern: "*",
			Actions:    []string{"job:trigger"},
			ParamBounds: &auth.ParamBounds{
				AllowedValues:     map[string][]string{"region": {"us", "eu"}},
				MaxTimeWindowDays: 14,
			},
			Enabled: true,
		},
		{
			ID:         4,
			Provider:   "local",
			Subject:    "op1",
			PluginID:   "xxl",
			AppPattern: "billing",
			JobPattern: "*",
			Actions:    []string{"job:trigger"},
			ParamBounds: &auth.ParamBounds{
				AllowedValues:     map[string][]string{"region": {"ap"}},
				MaxTimeWindowDays: 3,
			},
			Enabled: true,
		},
	}
	op := &auth.Principal{Subject: "op1", Username: "op1", Role: "OPERATOR", Provider: "local"}
	ok, merged := az.Can(op, true, true, tightGrants, scope, "job:trigger", now)
	if !ok || merged == nil || merged.MaxTimeWindowDays != 3 {
		t.Fatalf("expected strictest window 3, got %+v", merged)
	}
	if got := merged.AllowedValues["region"]; len(got) != 1 || got[0] != auth.DisjointEmptySentinel {
		t.Fatalf("expected disjoint sentinel on non-overlapping allowlists, got %v", got)
	}
	if !merged.Impossible {
		t.Fatalf("expected merged.Impossible=true on disjoint AllowedValues, got %+v", merged)
	}
}

func TestCSRFAndCORSMiddleware(t *testing.T) {
	sm := auth.NewSessionManager("csrf-test-secret", time.Hour, "https://console.example.com")
	corsMW := auth.CORSMiddleware(auth.CORSConfig{
		AllowedOrigins:   []string{"https://console.example.com"},
		AllowCredentials: true,
	})
	csrfMW := auth.CSRFMiddleware(auth.CSRFConfig{
		Enabled:       true,
		PublicBaseURL: "https://console.example.com",
		Sessions:      sm,
	})

	okHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// Untrusted CORS origin receives no Allow-Origin header.
	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	req.Header.Set("Origin", "https://evil.example.com")
	rec := httptest.NewRecorder()
	corsMW(okHandler).ServeHTTP(rec, req)
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("unexpected CORS header for untrusted origin: %q", rec.Header().Get("Access-Control-Allow-Origin"))
	}

	// Trusted CORS origin receives exact origin.
	req2 := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	req2.Header.Set("Origin", "https://console.example.com")
	rec2 := httptest.NewRecorder()
	corsMW(okHandler).ServeHTTP(rec2, req2)
	if rec2.Header().Get("Access-Control-Allow-Origin") != "https://console.example.com" {
		t.Fatalf("expected trusted CORS header, got %q", rec2.Header().Get("Access-Control-Allow-Origin"))
	}

	// Cookie auth POST without Origin / CSRF token -> 403.
	cookiePrincipal := &auth.Principal{Subject: "alice", Role: "OPERATOR", Provider: "local", AuthMode: auth.AuthModeCookie}
	setReq := httptest.NewRecorder()
	csrfTok := sm.SetSessionCookies(setReq, httptest.NewRequest(http.MethodGet, "https://console.example.com", nil), "tok", time.Hour)
	cookies := setReq.Result().Cookies()

	badPost := httptest.NewRequest(http.MethodPost, "https://console.example.com/api/jobs", nil)
	badPost = badPost.WithContext(auth.WithPrincipal(badPost.Context(), cookiePrincipal))
	for _, c := range cookies {
		badPost.AddCookie(c)
	}
	badRec := httptest.NewRecorder()
	csrfMW(okHandler).ServeHTTP(badRec, badPost)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without Origin/CSRF, got %d", badRec.Code)
	}

	// Wrong Origin -> 403.
	badOrigin := httptest.NewRequest(http.MethodPost, "https://console.example.com/api/jobs", nil)
	badOrigin = badOrigin.WithContext(auth.WithPrincipal(badOrigin.Context(), cookiePrincipal))
	badOrigin.Header.Set("Origin", "https://evil.example.com")
	badOrigin.Header.Set("X-CSRF-Token", csrfTok)
	for _, c := range cookies {
		badOrigin.AddCookie(c)
	}
	badOriginRec := httptest.NewRecorder()
	csrfMW(okHandler).ServeHTTP(badOriginRec, badOrigin)
	if badOriginRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on wrong origin, got %d", badOriginRec.Code)
	}

	// Valid Origin + matching X-CSRF-Token -> 200.
	goodPost := httptest.NewRequest(http.MethodPost, "https://console.example.com/api/jobs", nil)
	goodPost = goodPost.WithContext(auth.WithPrincipal(goodPost.Context(), cookiePrincipal))
	goodPost.Header.Set("Origin", "https://console.example.com")
	goodPost.Header.Set("X-CSRF-Token", csrfTok)
	for _, c := range cookies {
		goodPost.AddCookie(c)
	}
	goodRec := httptest.NewRecorder()
	csrfMW(okHandler).ServeHTTP(goodRec, goodPost)
	if goodRec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid Origin and CSRF, got %d", goodRec.Code)
	}

	// Bearer auth bypasses CSRF checks.
	bearerPrincipal := &auth.Principal{Subject: "alice", Role: "OPERATOR", Provider: "local", AuthMode: auth.AuthModeBearer}
	bearerPost := httptest.NewRequest(http.MethodPost, "https://console.example.com/api/jobs", nil)
	bearerPost = bearerPost.WithContext(auth.WithPrincipal(bearerPost.Context(), bearerPrincipal))
	bearerRec := httptest.NewRecorder()
	csrfMW(okHandler).ServeHTTP(bearerRec, bearerPost)
	if bearerRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for bearer auth, got %d", bearerRec.Code)
	}
}

func TestUnionBoundsAndConflictingBoolConstraints(t *testing.T) {
	az := auth.NewAuthorizer()
	now := time.Now().UTC()
	viewer := &auth.Principal{
		Provider: "local",
		Subject:  "viewer1",
		Role:     "VIEWER",
	}
	scope := auth.ResourceScope{
		PluginID: "xxl",
		AppName:  "orders",
		Handler:  "syncOrders",
	}
	grants := []auth.Grant{
		{
			Provider:   "local",
			Subject:    "viewer1",
			PluginID:   "xxl",
			AppPattern: "orders",
			JobPattern: "syncOrders",
			Actions:    []string{"job:trigger"},
			Enabled:    true,
			ParamBounds: &auth.ParamBounds{
				AllowedValues:     map[string][]string{"region": {"us", "ap", "us"}},
				MaxTimeWindowDays: 7,
				BoolConstraints:   map[string]bool{"dryRun": true},
			},
		},
		{
			Provider:   "local",
			Subject:    "viewer1",
			PluginID:   "xxl",
			AppPattern: "*",
			JobPattern: "syncOrders",
			Actions:    []string{"job:trigger"},
			Enabled:    true,
			ParamBounds: &auth.ParamBounds{
				AllowedValues:     map[string][]string{"region": {"eu", "ap"}},
				MaxTimeWindowDays: 30,
				BoolConstraints:   map[string]bool{"dryRun": false},
			},
		},
	}

	ok, union := az.Can(viewer, true, false, grants, scope, "job:trigger", now)
	if !ok || union == nil {
		t.Fatalf("expected VIEWER with additive grants to be authorized with union bounds, ok=%v bounds=%+v", ok, union)
	}
	if union.MaxTimeWindowDays != 30 {
		t.Fatalf("expected additive maxTimeWindowDays=30, got %d", union.MaxTimeWindowDays)
	}
	regions := union.AllowedValues["region"]
	if len(regions) != 3 {
		t.Fatalf("expected 3 deduplicated regions [us ap eu], got %v", regions)
	}
	want := map[string]bool{"us": true, "ap": true, "eu": true}
	for _, r := range regions {
		if !want[r] {
			t.Fatalf("unexpected union region %q in %v", r, regions)
		}
		delete(want, r)
	}
	if len(want) != 0 {
		t.Fatalf("missing regions in union: %v", want)
	}
	if union.Impossible {
		t.Fatalf("expected UnionBounds not to mark Impossible on differing boolConstraints")
	}
	if _, exists := union.BoolConstraints["dryRun"]; exists {
		t.Fatalf("expected differing BoolConstraints to be dropped in UnionBounds, got %v", union.BoolConstraints)
	}

	inter := auth.IntersectBounds(grants[0].ParamBounds, grants[1].ParamBounds)
	if inter == nil || !inter.Impossible {
		t.Fatalf("expected IntersectBounds on conflicting BoolConstraints to set Impossible=true, got %+v", inter)
	}
}
