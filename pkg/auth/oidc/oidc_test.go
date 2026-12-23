package oidc_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-chi/chi/v5"
	"github.com/redis/go-redis/v9"

	"github.com/roundjob/roundjob/pkg/auth"
	"github.com/roundjob/roundjob/pkg/auth/oidc"
)

type stubUserStore struct {
	users map[string]auth.UserRecord
}

func (s *stubUserStore) CountUsers(context.Context) (int, error) { return len(s.users), nil }
func (s *stubUserStore) CreateUser(context.Context, string, string, string) error {
	return nil
}
func (s *stubUserStore) GetUser(context.Context, string) (auth.UserRecord, error) {
	return auth.UserRecord{}, nil
}
func (s *stubUserStore) HasPermission(context.Context, string, string) (bool, error) {
	return true, nil
}
func (s *stubUserStore) UpsertExternalUser(_ context.Context, in auth.ExternalUserInput) (auth.UserRecord, error) {
	k := in.Provider + ":" + in.ExternalSubject
	if u, ok := s.users[k]; ok {
		u.DisplayName = in.DisplayName
		s.users[k] = u
		return u, nil
	}
	u := auth.UserRecord{
		ID:              int64(len(s.users) + 1),
		Username:        in.Username,
		Role:            in.DefaultRole,
		Provider:        in.Provider,
		ExternalSubject: in.ExternalSubject,
		DisplayName:     in.DisplayName,
		IsActive:        true,
	}
	s.users[k] = u
	return u, nil
}

func TestOIDCAuthorizationCodePKCEFlow(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const kid = "test-rsa-1"
	var issuer string
	var lastNonce string
	var lastChallenge string

	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 issuer,
				"authorization_endpoint": issuer + "/authorize",
				"token_endpoint":         issuer + "/token",
				"jwks_uri":               issuer + "/jwks",
			})
		case "/jwks":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []map[string]any{{
					"kty": "RSA",
					"kid": kid,
					"alg": "RS256",
					"n":   base64.RawURLEncoding.EncodeToString(priv.N.Bytes()),
					"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.E)).Bytes()),
				}},
			})
		case "/token":
			_ = r.ParseForm()
			verifier := r.FormValue("code_verifier")
			sum := sha256.Sum256([]byte(verifier))
			gotChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
			if gotChallenge != lastChallenge {
				http.Error(w, "pkce mismatch", http.StatusBadRequest)
				return
			}
			hdr, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": kid, "typ": "JWT"})
			pld, _ := json.Marshal(map[string]any{
				"iss":                issuer,
				"aud":                "roundjob-client",
				"sub":                "ext-1001",
				"preferred_username": "alice",
				"name":               "Alice OIDC",
				"email":              "alice@example.org",
				"groups":             []string{"platform-admins"},
				"nonce":              lastNonce,
				"exp":                time.Now().UTC().Add(5 * time.Minute).Unix(),
			})
			unsigned := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(pld)
			h := sha256.Sum256([]byte(unsigned))
			sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, h[:])
			if err != nil {
				t.Fatal(err)
			}
			idTok := unsigned + "." + base64.RawURLEncoding.EncodeToString(sig)
			_ = json.NewEncoder(w).Encode(map[string]any{"id_token": idTok})
		}
	}))
	defer idp.Close()
	issuer = idp.URL

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	users := &stubUserStore{users: map[string]auth.UserRecord{}}
	sm := auth.NewSessionManager("oidc-test-session-secret", time.Hour, "")
	prov := oidc.New(oidc.Config{
		Issuer:       issuer,
		ClientID:     "roundjob-client",
		ClientSecret: "client-secret",
		RedirectURL:  "http://127.0.0.1/api/auth/oidc/callback",
		AdminGroups:  []string{"platform-admins"},
		DefaultRole:  "PENDING",
	})
	if err := prov.Init(context.Background(), auth.AuthRuntime{
		Users:    users,
		Redis:    rdb,
		Sessions: sm,
	}); err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	r.Route("/api/auth/oidc", prov.RegisterRoutes)

	// Step 1: Login redirect generates PKCE + Redis state
	loginReq := httptest.NewRequest(http.MethodGet, "/api/auth/oidc/login?next=/jobs", nil)
	loginRec := httptest.NewRecorder()
	r.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusFound {
		t.Fatalf("expected 302 redirect, got %d %s", loginRec.Code, loginRec.Body.String())
	}
	loc, err := url.Parse(loginRec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	q := loc.Query()
	state := q.Get("state")
	lastNonce = q.Get("nonce")
	lastChallenge = q.Get("code_challenge")
	if state == "" || lastNonce == "" || lastChallenge == "" {
		t.Fatalf("missing oidc query params: %v", q)
	}

	// Step 2: Callback exchanges code, verifies RSA JWKS signature, issues cookies
	cbReq := httptest.NewRequest(http.MethodGet, "/api/auth/oidc/callback?code=auth-code-1&state="+url.QueryEscape(state), nil)
	cbRec := httptest.NewRecorder()
	r.ServeHTTP(cbRec, cbReq)
	if cbRec.Code != http.StatusFound || cbRec.Header().Get("Location") != "/jobs" {
		t.Fatalf("unexpected callback response: %d loc=%q body=%s", cbRec.Code, cbRec.Header().Get("Location"), cbRec.Body.String())
	}

	// Authenticate using issued session cookie
	authReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	for _, c := range cbRec.Result().Cookies() {
		authReq.AddCookie(c)
	}
	pr, err := prov.Authenticate(context.Background(), authReq)
	if err != nil || pr == nil {
		t.Fatalf("cookie auth failed: pr=%+v err=%v", pr, err)
	}
	if pr.Provider != "oidc" || pr.Subject != "ext-1001" || pr.Role != "ADMIN" || pr.AuthMode != auth.AuthModeCookie {
		t.Fatalf("unexpected principal: %+v", pr)
	}
	if !strings.HasPrefix(pr.CanonicalSubject(), "oidc:") {
		t.Fatalf("expected canonical subject, got %q", pr.CanonicalSubject())
	}

	// Step 3: Replay same state must fail
	replayReq := httptest.NewRequest(http.MethodGet, "/api/auth/oidc/callback?code=auth-code-1&state="+url.QueryEscape(state), nil)
	replayRec := httptest.NewRecorder()
	r.ServeHTTP(replayRec, replayReq)
	if replayRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected replay rejection 401, got %d", replayRec.Code)
	}

	// Cross-provider isolation: reject token issued for "local" provider.
	localTok, _, err := sm.SignToken(auth.Principal{
		Subject:  "admin",
		Username: "admin",
		Role:     "ADMIN",
		Provider: "local",
	})
	if err != nil {
		t.Fatal(err)
	}
	crossReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	crossReq.Header.Set("Authorization", "Bearer "+localTok)
	if _, err := prov.Authenticate(context.Background(), crossReq); err == nil {
		t.Fatal("expected oidc.Authenticate to reject local provider token")
	}
}
