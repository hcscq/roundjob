package local_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	internalauth "github.com/roundjob/roundjob/internal/auth"
	"github.com/roundjob/roundjob/pkg/auth"
	"github.com/roundjob/roundjob/pkg/auth/local"
)

type memUsers struct {
	users map[string]auth.UserRecord
}

func (m *memUsers) CountUsers(context.Context) (int, error) {
	return len(m.users), nil
}

func (m *memUsers) CreateUser(_ context.Context, username, passwordHash, role string) error {
	m.users[username] = auth.UserRecord{
		ID:           int64(len(m.users) + 1),
		Username:     username,
		PasswordHash: passwordHash,
		Role:         role,
		Provider:     "local",
		IsActive:     true,
	}
	return nil
}

func (m *memUsers) GetUser(_ context.Context, username string) (auth.UserRecord, error) {
	u, ok := m.users[username]
	if !ok {
		return auth.UserRecord{}, errors.New("not found")
	}
	return u, nil
}

func (m *memUsers) UpsertExternalUser(_ context.Context, in auth.ExternalUserInput) (auth.UserRecord, error) {
	key := in.Provider + ":" + in.ExternalSubject
	if existing, ok := m.users[key]; ok {
		existing.DisplayName = in.DisplayName
		m.users[key] = existing
		return existing, nil
	}
	role := in.DefaultRole
	if role == "" {
		role = "PENDING"
	}
	rec := auth.UserRecord{
		ID:              int64(len(m.users) + 1),
		Username:        in.Username,
		Role:            role,
		Provider:        in.Provider,
		ExternalSubject: in.ExternalSubject,
		DisplayName:     in.DisplayName,
		IsActive:        true,
	}
	m.users[key] = rec
	return rec, nil
}

func (m *memUsers) HasPermission(context.Context, string, string) (bool, error) {
	return true, nil
}

func TestLocalProviderLoginBearerCookieAndLegacyCompat(t *testing.T) {
	const secret = "super-secret-session-key"
	hash, err := bcrypt.GenerateFromPassword([]byte("pass123"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	store := &memUsers{users: map[string]auth.UserRecord{}}
	if err := store.CreateUser(context.Background(), "alice", string(hash), "OPERATOR"); err != nil {
		t.Fatal(err)
	}
	store.users["disabled"] = auth.UserRecord{
		Username: "disabled", PasswordHash: string(hash), Role: "VIEWER", Provider: "local", IsActive: false,
	}

	sm := auth.NewSessionManager(secret, time.Hour, "https://roundjob.example.com")
	p := local.New()
	if err := p.Init(context.Background(), auth.AuthRuntime{Users: store, Sessions: sm}); err != nil {
		t.Fatal(err)
	}

	// Unknown user or bad password -> 401
	req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewBufferString(`{"username":"alice","password":"wrong"}`))
	rec := httptest.NewRecorder()
	p.LoginHandler(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad password status=%d", rec.Code)
	}

	// Inactive user -> 401
	req = httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewBufferString(`{"username":"disabled","password":"pass123"}`))
	rec = httptest.NewRecorder()
	p.LoginHandler(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("disabled status=%d", rec.Code)
	}

	// Valid login with SetCookie
	req = httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewBufferString(`{"username":"alice","password":"pass123","setCookie":true}`))
	rec = httptest.NewRecorder()
	p.LoginHandler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Token     string `json:"token"`
		Role      string `json:"role"`
		CSRFToken string `json:"csrfToken"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.Token == "" || resp.Role != "OPERATOR" || resp.CSRFToken == "" {
		t.Fatalf("login response: %s (%v)", rec.Body.String(), err)
	}

	// Bearer auth
	authReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	authReq.Header.Set("Authorization", "Bearer "+resp.Token)
	pr, err := p.Authenticate(context.Background(), authReq)
	if err != nil || pr == nil || pr.Username != "alice" || pr.AuthMode != auth.AuthModeBearer || pr.CanonicalSubject() != "local:alice" {
		t.Fatalf("bearer auth: pr=%+v err=%v", pr, err)
	}

	// Cookie auth
	cookieReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	for _, c := range rec.Result().Cookies() {
		cookieReq.AddCookie(c)
	}
	prCookie, err := p.Authenticate(context.Background(), cookieReq)
	if err != nil || prCookie == nil || prCookie.AuthMode != auth.AuthModeCookie || prCookie.Username != "alice" {
		t.Fatalf("cookie auth: pr=%+v err=%v", prCookie, err)
	}

	// Backward compatibility with internal/auth.Sign
	legacyTok, err := internalauth.Sign([]byte(secret), "admin", "ADMIN", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	legacyReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	legacyReq.Header.Set("Authorization", "Bearer "+legacyTok)
	prLegacy, err := p.Authenticate(context.Background(), legacyReq)
	if err != nil || prLegacy == nil || prLegacy.Subject != "admin" || prLegacy.Role != "ADMIN" || prLegacy.Provider != "local" {
		t.Fatalf("legacy token compat: pr=%+v err=%v", prLegacy, err)
	}

	// UpsertExternalUser auto-provisions PENDING and preserves role on repeat login
	ext, err := store.UpsertExternalUser(context.Background(), auth.ExternalUserInput{
		Provider: "oidc", ExternalSubject: "sub-1", Username: "bob", DisplayName: "Bob",
	})
	if err != nil || ext.Role != "PENDING" {
		t.Fatalf("external provision: %+v %v", ext, err)
	}
	rec2 := store.users["oidc:sub-1"]
	rec2.Role = "VIEWER"
	store.users["oidc:sub-1"] = rec2
	ext2, err := store.UpsertExternalUser(context.Background(), auth.ExternalUserInput{
		Provider: "oidc", ExternalSubject: "sub-1", Username: "bob", DisplayName: "Bob Updated",
	})
	if err != nil || ext2.Role != "VIEWER" || ext2.DisplayName != "Bob Updated" {
		t.Fatalf("external re-login must preserve role: %+v %v", ext2, err)
	}

	// Cross-provider isolation: reject token signed with non-local provider claim.
	oidcTok, _, err := sm.SignToken(auth.Principal{
		Subject:  "alice",
		Username: "alice",
		Role:     "ADMIN",
		Provider: "oidc",
	})
	if err != nil {
		t.Fatal(err)
	}
	crossReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	crossReq.Header.Set("Authorization", "Bearer "+oidcTok)
	if _, err := p.Authenticate(context.Background(), crossReq); err == nil {
		t.Fatal("expected local.Authenticate to reject non-local provider token")
	}
}
