// Package local implements RoundJob's built-in username/password authentication
// provider using bcrypt password hashes and HMAC-SHA256 tokens.
package local

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/roundjob/roundjob/pkg/auth"
)

const ProviderID = "local"

func init() {
	auth.RegisterProvider(ProviderID, func() auth.Provider {
		return New()
	})
}

// Provider authenticates users against the local user store using bcrypt + HS256.
type Provider struct {
	rt auth.AuthRuntime
}

// New constructs a local authentication provider.
func New() *Provider {
	return &Provider{}
}

// ID returns "local".
func (p *Provider) ID() string { return ProviderID }

// Meta returns provider metadata for the console login page.
func (p *Provider) Meta() auth.ProviderMeta {
	return auth.ProviderMeta{
		ID:          ProviderID,
		Type:        "password",
		DisplayName: "Local Account",
		LoginPath:   "/api/login",
		LogoutPath:  "/api/logout",
		UsesCookie:  true,
	}
}

// Init wires shared auth runtime dependencies.
func (p *Provider) Init(_ context.Context, rt auth.AuthRuntime) error {
	if rt.Users == nil {
		return errors.New("local auth: UserStore is required")
	}
	if rt.Sessions == nil {
		return errors.New("local auth: SessionManager is required")
	}
	p.rt = rt
	return nil
}

// Authenticate extracts and validates a bearer token or session cookie.
// Missing credentials return (nil, nil); malformed or expired credentials return an error.
func (p *Provider) Authenticate(_ context.Context, r *http.Request) (*auth.Principal, error) {
	if p.rt.Sessions == nil {
		return nil, errors.New("local auth provider is not initialized")
	}
	if raw, ok := extractBearerToken(r.Header.Get("Authorization")); ok {
		pr, err := p.rt.Sessions.ParseToken(raw)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(pr.Provider) != p.ID() {
			return nil, errors.New("token provider mismatch")
		}
		pr.AuthMode = auth.AuthModeBearer
		return pr, nil
	}
	if raw, ok := p.rt.Sessions.ReadSessionCookie(r); ok {
		pr, err := p.rt.Sessions.ParseToken(raw)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(pr.Provider) != p.ID() {
			return nil, errors.New("token provider mismatch")
		}
		pr.AuthMode = auth.AuthModeCookie
		return pr, nil
	}
	return nil, nil
}

// RegisterRoutes mounts /login and /logout on the provider's router.
func (p *Provider) RegisterRoutes(r chi.Router) {
	r.Post("/login", p.LoginHandler)
	r.Post("/logout", func(w http.ResponseWriter, req *http.Request) {
		_ = p.Logout(w, req)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
}

// Login verifies username and password and issues a signed Principal and token.
func (p *Provider) Login(ctx context.Context, username, password string) (token string, exp time.Time, pr *auth.Principal, err error) {
	user, err := p.rt.Users.GetUser(ctx, username)
	if err != nil {
		return "", time.Time{}, nil, errors.New("invalid username or password")
	}
	if !user.IsActive {
		return "", time.Time{}, nil, errors.New("account disabled")
	}
	if user.PasswordHash == "" || bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)) != nil {
		return "", time.Time{}, nil, errors.New("invalid username or password")
	}
	principal := &auth.Principal{
		Subject:     user.Username,
		Username:    user.Username,
		DisplayName: user.DisplayName,
		Role:        user.Role,
		Provider:    ProviderID,
	}
	token, exp, err = p.rt.Sessions.SignToken(*principal)
	if err != nil {
		return "", time.Time{}, nil, err
	}
	principal.ExpiresAt = exp
	return token, exp, principal, nil
}

// LoginHandler handles POST /api/login (and /api/auth/local/login).
func (p *Provider) LoginHandler(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username  string `json:"username"`
		Password  string `json:"password"`
		SetCookie bool   `json:"setCookie"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	token, exp, principal, err := p.Login(r.Context(), body.Username, body.Password)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	resp := map[string]any{
		"token":     token,
		"username":  principal.Username,
		"role":      principal.Role,
		"provider":  ProviderID,
		"expiresAt": exp,
	}
	if body.SetCookie {
		csrf := p.rt.Sessions.SetSessionCookies(w, r, token, p.rt.Sessions.TTL())
		resp["csrfToken"] = csrf
	}
	writeJSON(w, http.StatusOK, resp)
}

// Logout clears any session cookies issued by the local provider.
func (p *Provider) Logout(w http.ResponseWriter, r *http.Request) error {
	if p.rt.Sessions != nil {
		p.rt.Sessions.ClearSessionCookies(w, r)
	}
	return nil
}

func extractBearerToken(header string) (string, bool) {
	trimmed := strings.TrimSpace(header)
	if len(trimmed) < 7 || !strings.EqualFold(trimmed[:6], "bearer") {
		return "", false
	}
	if trimmed[6] != ' ' && trimmed[6] != '\t' {
		return "", false
	}
	tok := strings.TrimSpace(trimmed[7:])
	if tok == "" {
		return "", false
	}
	return tok, true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
