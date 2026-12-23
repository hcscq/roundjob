package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	DefaultSessionCookieName = "roundjob_session"
	DefaultCSRFCookieName    = "roundjob_csrf"
)

// SessionManager issues and verifies HMAC-SHA256 tokens and session/CSRF cookies.
type SessionManager struct {
	secret         []byte
	ttl            time.Duration
	publicBaseURL  string
	cookieName     string
	csrfCookieName string
}

// NewSessionManager constructs a SessionManager.
func NewSessionManager(secret string, ttl time.Duration, publicBaseURL string) *SessionManager {
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	return &SessionManager{
		secret:         []byte(secret),
		ttl:            ttl,
		publicBaseURL:  strings.TrimSpace(publicBaseURL),
		cookieName:     DefaultSessionCookieName,
		csrfCookieName: DefaultCSRFCookieName,
	}
}

// TTL returns the configured session lifetime.
func (m *SessionManager) TTL() time.Duration {
	return m.ttl
}

// CookieName returns the session cookie name.
func (m *SessionManager) CookieName() string {
	return m.cookieName
}

// CSRFCookieName returns the double-submit CSRF cookie name.
func (m *SessionManager) CSRFCookieName() string {
	return m.csrfCookieName
}

type tokenPayload struct {
	Sub  string         `json:"sub"`
	Usr  string         `json:"usr,omitempty"`
	Name string         `json:"name,omitempty"`
	Role string         `json:"role"`
	Prv  string         `json:"prv,omitempty"`
	Sid  string         `json:"sid,omitempty"`
	Exp  int64          `json:"exp"`
	Attr map[string]any `json:"attr,omitempty"`
}

// SignToken signs a Principal into a compact HS256 JWT backward-compatible with
// RoundJob's original {sub, role, exp} token layout.
func (m *SessionManager) SignToken(p Principal) (string, time.Time, error) {
	exp := p.ExpiresAt
	if exp.IsZero() {
		exp = time.Now().UTC().Add(m.ttl)
	} else {
		exp = exp.UTC()
	}
	sub := strings.TrimSpace(p.Subject)
	if sub == "" {
		sub = strings.TrimSpace(p.Username)
	}
	if sub == "" {
		return "", time.Time{}, fmt.Errorf("subject is required")
	}
	prv := strings.TrimSpace(p.Provider)
	if prv == "" {
		prv = "local"
	}
	usr := strings.TrimSpace(p.Username)
	if usr == "" {
		usr = sub
	}
	header, err := json.Marshal(map[string]string{"alg": "HS256", "typ": "JWT"})
	if err != nil {
		return "", time.Time{}, err
	}
	payload, err := json.Marshal(tokenPayload{
		Sub:  sub,
		Usr:  usr,
		Name: p.DisplayName,
		Role: p.Role,
		Prv:  prv,
		Sid:  p.SessionID,
		Exp:  exp.Unix(),
		Attr: p.Attributes,
	})
	if err != nil {
		return "", time.Time{}, err
	}
	enc := base64.RawURLEncoding
	unsigned := enc.EncodeToString(header) + "." + enc.EncodeToString(payload)
	mac := hmac.New(sha256.New, m.secret)
	_, _ = mac.Write([]byte(unsigned))
	return unsigned + "." + enc.EncodeToString(mac.Sum(nil)), exp, nil
}

// ParseToken verifies the HMAC signature and expiration, returning a Principal.
func (m *SessionManager) ParseToken(raw string) (*Principal, error) {
	parts := strings.Split(strings.TrimSpace(raw), ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("invalid token")
	}
	unsigned := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, m.secret)
	_, _ = mac.Write([]byte(unsigned))
	want := mac.Sum(nil)
	got, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(want, got) {
		return nil, fmt.Errorf("invalid token")
	}
	rawPayload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("invalid token")
	}
	var tp tokenPayload
	if err := json.Unmarshal(rawPayload, &tp); err != nil {
		return nil, fmt.Errorf("invalid token")
	}
	if tp.Sub == "" || tp.Exp < time.Now().Unix() {
		return nil, fmt.Errorf("invalid token")
	}
	prv := tp.Prv
	if prv == "" {
		prv = "local"
	}
	usr := tp.Usr
	if usr == "" {
		usr = tp.Sub
	}
	return &Principal{
		Subject:     tp.Sub,
		Username:    usr,
		DisplayName: tp.Name,
		Role:        tp.Role,
		Provider:    prv,
		SessionID:   tp.Sid,
		ExpiresAt:   time.Unix(tp.Exp, 0).UTC(),
		Attributes:  tp.Attr,
	}, nil
}

func (m *SessionManager) isHTTPS(r *http.Request) bool {
	if strings.HasPrefix(strings.ToLower(m.publicBaseURL), "https://") {
		return true
	}
	if r != nil {
		if r.TLS != nil {
			return true
		}
		if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
			return true
		}
	}
	return false
}

// SetSessionCookies writes the HttpOnly session cookie and a readable CSRF cookie.
func (m *SessionManager) SetSessionCookies(w http.ResponseWriter, r *http.Request, token string, maxAge time.Duration) string {
	if maxAge <= 0 {
		maxAge = m.ttl
	}
	sec := m.isHTTPS(r)
	maxAgeSec := int(maxAge / time.Second)
	http.SetCookie(w, &http.Cookie{
		Name:     m.cookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAgeSec,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   sec,
	})
	csrf := randomHex(16)
	http.SetCookie(w, &http.Cookie{
		Name:     m.csrfCookieName,
		Value:    csrf,
		Path:     "/",
		MaxAge:   maxAgeSec,
		HttpOnly: false,
		SameSite: http.SameSiteLaxMode,
		Secure:   sec,
	})
	return csrf
}

// ClearSessionCookies expires both session and CSRF cookies.
func (m *SessionManager) ClearSessionCookies(w http.ResponseWriter, r *http.Request) {
	sec := m.isHTTPS(r)
	clearOne := func(name string, httpOnly bool) {
		http.SetCookie(w, &http.Cookie{
			Name:     name,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			Expires:  time.Unix(0, 0).UTC(),
			HttpOnly: httpOnly,
			SameSite: http.SameSiteLaxMode,
			Secure:   sec,
		})
	}
	clearOne(m.cookieName, true)
	clearOne(m.csrfCookieName, false)
}

// ReadSessionCookie returns the session cookie value if present.
func (m *SessionManager) ReadSessionCookie(r *http.Request) (string, bool) {
	if r == nil {
		return "", false
	}
	c, err := r.Cookie(m.cookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return "", false
	}
	return strings.TrimSpace(c.Value), true
}

// CSRFCookieValue returns the CSRF cookie value if present.
func (m *SessionManager) CSRFCookieValue(r *http.Request) (string, bool) {
	if r == nil {
		return "", false
	}
	c, err := r.Cookie(m.csrfCookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return "", false
	}
	return strings.TrimSpace(c.Value), true
}

// IsSafeNextPath verifies that a post-login redirect path is a relative path
// without open-redirect prefixes.
func IsSafeNextPath(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") {
		return false
	}
	if strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, `/\`) {
		return false
	}
	return !strings.ContainsAny(raw, "\r\n\\")
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
