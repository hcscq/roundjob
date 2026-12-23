// Package oidc implements a generic OpenID Connect Authorization Code + PKCE
// authentication provider using Redis-backed state/nonce storage and standard-library JWKS validation.
package oidc

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/roundjob/roundjob/pkg/auth"
)

const ProviderID = "oidc"

func init() {
	auth.RegisterProvider(ProviderID, func() auth.Provider {
		return New(Config{})
	})
}

// Config configures the generic OIDC provider. Unset fields fall back to ROUNDJOB_OIDC_* env vars.
type Config struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	Scopes       []string
	AdminGroups  []string
	DefaultRole  string
	DisplayName  string
	HTTPClient   *http.Client
}

type discoveryDoc struct {
	Issuer        string `json:"issuer"`
	Authorization string `json:"authorization_endpoint"`
	Token         string `json:"token_endpoint"`
	JWKSURI       string `json:"jwks_uri"`
	Userinfo      string `json:"userinfo_endpoint"`
}

type jwkKey struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Alg string `json:"alg"`
	Use string `json:"use"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

type jwksDoc struct {
	Keys []jwkKey `json:"keys"`
}

type oidcStateRecord struct {
	Verifier string `json:"verifier"`
	Nonce    string `json:"nonce"`
	Next     string `json:"next"`
}

// Provider implements pkg/auth.Provider using generic OpenID Connect.
type Provider struct {
	cfg Config
	rt  auth.AuthRuntime

	mu          sync.RWMutex
	discovery   *discoveryDoc
	discoveryAt time.Time
	jwks        map[string]jwkKey
	jwksAt      time.Time
}

// New creates a generic OIDC AuthProvider.
func New(cfg Config) *Provider {
	return &Provider{cfg: cfg, jwks: map[string]jwkKey{}}
}

func (p *Provider) ID() string { return ProviderID }

func (p *Provider) Meta() auth.ProviderMeta {
	name := strings.TrimSpace(p.cfg.DisplayName)
	if name == "" {
		name = strings.TrimSpace(os.Getenv("ROUNDJOB_OIDC_DISPLAY_NAME"))
	}
	if name == "" {
		name = "Single Sign-On (OIDC)"
	}
	return auth.ProviderMeta{
		ID:          ProviderID,
		Type:        "oidc",
		DisplayName: name,
		LoginPath:   "/api/auth/oidc/login",
		LogoutPath:  "/api/logout",
		UsesCookie:  true,
	}
}

func (p *Provider) Init(_ context.Context, rt auth.AuthRuntime) error {
	if rt.Users == nil {
		return errors.New("oidc: UserStore is required")
	}
	if rt.Sessions == nil {
		return errors.New("oidc: SessionManager is required")
	}
	if rt.Redis == nil {
		return errors.New("oidc: Redis client is required for multi-replica state")
	}
	p.resolveConfigFromEnv()
	if p.cfg.Issuer == "" || p.cfg.ClientID == "" || p.cfg.RedirectURL == "" {
		return errors.New("oidc: ROUNDJOB_OIDC_ISSUER, ROUNDJOB_OIDC_CLIENT_ID, and ROUNDJOB_OIDC_REDIRECT_URL are required")
	}
	if p.cfg.HTTPClient == nil {
		p.cfg.HTTPClient = &http.Client{Timeout: 10 * time.Second}
	}
	if len(p.cfg.Scopes) == 0 {
		p.cfg.Scopes = []string{"openid", "profile", "email"}
	}
	if p.cfg.DefaultRole == "" {
		p.cfg.DefaultRole = "PENDING"
	}
	p.rt = rt
	return nil
}

func (p *Provider) resolveConfigFromEnv() {
	if p.cfg.Issuer == "" {
		p.cfg.Issuer = strings.TrimSpace(os.Getenv("ROUNDJOB_OIDC_ISSUER"))
	}
	p.cfg.Issuer = strings.TrimRight(p.cfg.Issuer, "/")
	if p.cfg.ClientID == "" {
		p.cfg.ClientID = strings.TrimSpace(os.Getenv("ROUNDJOB_OIDC_CLIENT_ID"))
	}
	if p.cfg.ClientSecret == "" {
		p.cfg.ClientSecret = os.Getenv("ROUNDJOB_OIDC_CLIENT_SECRET")
	}
	if p.cfg.RedirectURL == "" {
		p.cfg.RedirectURL = strings.TrimSpace(os.Getenv("ROUNDJOB_OIDC_REDIRECT_URL"))
	}
	if len(p.cfg.Scopes) == 0 {
		if raw := strings.TrimSpace(os.Getenv("ROUNDJOB_OIDC_SCOPES")); raw != "" {
			for _, f := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' }) {
				if f != "" {
					p.cfg.Scopes = append(p.cfg.Scopes, f)
				}
			}
		}
	}
	if len(p.cfg.AdminGroups) == 0 {
		if raw := strings.TrimSpace(os.Getenv("ROUNDJOB_OIDC_ADMIN_GROUPS")); raw != "" {
			for _, g := range strings.Split(raw, ",") {
				if tg := strings.TrimSpace(g); tg != "" {
					p.cfg.AdminGroups = append(p.cfg.AdminGroups, tg)
				}
			}
		}
	}
	if p.cfg.DefaultRole == "" {
		p.cfg.DefaultRole = strings.ToUpper(strings.TrimSpace(os.Getenv("ROUNDJOB_OIDC_DEFAULT_ROLE")))
	}
	if p.cfg.DisplayName == "" {
		p.cfg.DisplayName = strings.TrimSpace(os.Getenv("ROUNDJOB_OIDC_DISPLAY_NAME"))
	}
}

func (p *Provider) Authenticate(_ context.Context, r *http.Request) (*auth.Principal, error) {
	if p.rt.Sessions == nil {
		return nil, errors.New("oidc provider not initialized")
	}
	if h := strings.TrimSpace(r.Header.Get("Authorization")); len(h) >= 7 && strings.EqualFold(h[:6], "bearer") && (h[6] == ' ' || h[6] == '\t') {
		tok := strings.TrimSpace(h[7:])
		if tok != "" {
			pr, err := p.rt.Sessions.ParseToken(tok)
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(pr.Provider) != p.ID() {
				return nil, errors.New("token provider mismatch")
			}
			pr.AuthMode = auth.AuthModeBearer
			return pr, nil
		}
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

func (p *Provider) RegisterRoutes(r chi.Router) {
	r.Get("/login", p.handleLogin)
	r.Get("/callback", p.handleCallback)
}

func (p *Provider) Logout(w http.ResponseWriter, r *http.Request) error {
	if p.rt.Sessions != nil {
		p.rt.Sessions.ClearSessionCookies(w, r)
	}
	return nil
}

func (p *Provider) handleLogin(w http.ResponseWriter, r *http.Request) {
	doc, err := p.getDiscovery(r.Context())
	if err != nil {
		writeErr(w, http.StatusBadGateway, "oidc discovery unavailable")
		return
	}
	state := randURLToken(24)
	nonce := randURLToken(24)
	verifier := randURLToken(32)
	nextPath := "/"
	if candidate := strings.TrimSpace(r.URL.Query().Get("next")); auth.IsSafeNextPath(candidate) {
		nextPath = candidate
	}
	payload, _ := json.Marshal(oidcStateRecord{Verifier: verifier, Nonce: nonce, Next: nextPath})
	if err := p.rt.Redis.Set(r.Context(), "auth:oidc:state:"+state, payload, 10*time.Minute).Err(); err != nil {
		writeErr(w, http.StatusBadGateway, "failed to persist login state")
		return
	}

	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	u, err := url.Parse(doc.Authorization)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "invalid authorization endpoint")
		return
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", p.cfg.ClientID)
	q.Set("redirect_uri", p.cfg.RedirectURL)
	q.Set("scope", strings.Join(p.cfg.Scopes, " "))
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()

	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (p *Provider) handleCallback(w http.ResponseWriter, r *http.Request) {
	if errParam := strings.TrimSpace(r.URL.Query().Get("error")); errParam != "" {
		writeErr(w, http.StatusUnauthorized, "oidc login rejected: "+errParam)
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	if code == "" || state == "" {
		writeErr(w, http.StatusBadRequest, "missing code or state")
		return
	}

	rawState, err := p.rt.Redis.GetDel(r.Context(), "auth:oidc:state:"+state).Bytes()
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "invalid or expired state")
		return
	}
	var st oidcStateRecord
	if err := json.Unmarshal(rawState, &st); err != nil || st.Verifier == "" {
		writeErr(w, http.StatusUnauthorized, "invalid state payload")
		return
	}

	doc, err := p.getDiscovery(r.Context())
	if err != nil {
		writeErr(w, http.StatusBadGateway, "oidc discovery unavailable")
		return
	}

	idToken, err := p.exchangeCode(r.Context(), doc.Token, code, st.Verifier)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "token exchange failed")
		return
	}
	claims, err := p.verifyIDToken(r.Context(), doc, idToken, st.Nonce)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "id_token verification failed: "+err.Error())
		return
	}

	sub, _ := claims["sub"].(string)
	username := firstNonEmptyString(claims, "preferred_username", "email", "sub")
	displayName := firstNonEmptyString(claims, "name", "preferred_username", "email", "sub")
	email, _ := claims["email"].(string)

	role := p.cfg.DefaultRole
	for _, g := range extractGroups(claims) {
		if slices.Contains(p.cfg.AdminGroups, g) {
			role = "ADMIN"
			break
		}
	}

	userRec, err := p.rt.Users.UpsertExternalUser(r.Context(), auth.ExternalUserInput{
		Provider:        ProviderID,
		ExternalSubject: sub,
		Username:        username,
		DisplayName:     displayName,
		Email:           email,
		DefaultRole:     role,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to provision user")
		return
	}
	if !userRec.IsActive {
		writeErr(w, http.StatusForbidden, "account disabled")
		return
	}

	tok, _, err := p.rt.Sessions.SignToken(auth.Principal{
		Subject:     sub,
		Username:    userRec.Username,
		DisplayName: userRec.DisplayName,
		Email:       email,
		Role:        userRec.Role,
		Provider:    ProviderID,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "session signing failed")
		return
	}
	p.rt.Sessions.SetSessionCookies(w, r, tok, p.rt.Sessions.TTL())
	target := "/"
	if auth.IsSafeNextPath(st.Next) {
		target = st.Next
	}
	http.Redirect(w, r, target, http.StatusFound)
}

func (p *Provider) exchangeCode(ctx context.Context, tokenEndpoint, code, verifier string) (string, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", p.cfg.RedirectURL)
	form.Set("client_id", p.cfg.ClientID)
	form.Set("code_verifier", verifier)
	if p.cfg.ClientSecret != "" {
		form.Set("client_secret", p.cfg.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := p.cfg.HTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token endpoint http %d", resp.StatusCode)
	}
	var tr struct {
		IDToken string `json:"id_token"`
	}
	if err := json.Unmarshal(body, &tr); err != nil || tr.IDToken == "" {
		return "", errors.New("missing id_token")
	}
	return tr.IDToken, nil
}

func (p *Provider) verifyIDToken(ctx context.Context, doc *discoveryDoc, rawJWT, expectedNonce string) (map[string]any, error) {
	parts := strings.Split(rawJWT, ".")
	if len(parts) != 3 {
		return nil, errors.New("malformed jwt")
	}
	hb, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, err
	}
	pb, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, err
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hb, &header); err != nil {
		return nil, err
	}
	var claims map[string]any
	if err := json.Unmarshal(pb, &claims); err != nil {
		return nil, err
	}

	key, err := p.findKey(ctx, doc.JWKSURI, header.Kid)
	if err != nil {
		return nil, err
	}
	if err := verifyJWTSignature(header.Alg, []byte(parts[0]+"."+parts[1]), sig, key); err != nil {
		return nil, err
	}

	now := time.Now().UTC().Unix()
	iss, _ := claims["iss"].(string)
	wantIss := doc.Issuer
	if wantIss == "" {
		wantIss = p.cfg.Issuer
	}
	if strings.TrimRight(iss, "/") != strings.TrimRight(wantIss, "/") {
		return nil, fmt.Errorf("issuer mismatch %q", iss)
	}
	if !audienceMatches(claims["aud"], p.cfg.ClientID) {
		return nil, errors.New("audience mismatch")
	}
	exp, ok := numericClaim(claims["exp"])
	if !ok || exp < now-30 {
		return nil, errors.New("token expired")
	}
	if nbf, ok := numericClaim(claims["nbf"]); ok && nbf > now+30 {
		return nil, errors.New("token not yet valid")
	}
	nonce, _ := claims["nonce"].(string)
	if expectedNonce != "" && nonce != expectedNonce {
		return nil, errors.New("nonce mismatch")
	}
	sub, _ := claims["sub"].(string)
	if strings.TrimSpace(sub) == "" {
		return nil, errors.New("missing sub")
	}
	return claims, nil
}

func (p *Provider) getDiscovery(ctx context.Context) (*discoveryDoc, error) {
	p.mu.RLock()
	if p.discovery != nil && time.Since(p.discoveryAt) < 15*time.Minute {
		d := p.discovery
		p.mu.RUnlock()
		return d, nil
	}
	p.mu.RUnlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.cfg.Issuer+"/.well-known/openid-configuration", nil)
	if err != nil {
		return nil, err
	}
	resp, err := p.cfg.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("discovery http %d", resp.StatusCode)
	}
	var doc discoveryDoc
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.discovery = &doc
	p.discoveryAt = time.Now()
	p.mu.Unlock()
	return &doc, nil
}

func (p *Provider) findKey(ctx context.Context, jwksURI, kid string) (jwkKey, error) {
	p.mu.RLock()
	if time.Since(p.jwksAt) < 15*time.Minute && len(p.jwks) > 0 {
		if k, ok := p.jwks[kid]; ok {
			p.mu.RUnlock()
			return k, nil
		}
		if kid == "" && len(p.jwks) == 1 {
			for _, k := range p.jwks {
				p.mu.RUnlock()
				return k, nil
			}
		}
	}
	p.mu.RUnlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURI, nil)
	if err != nil {
		return jwkKey{}, err
	}
	resp, err := p.cfg.HTTPClient.Do(req)
	if err != nil {
		return jwkKey{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return jwkKey{}, fmt.Errorf("jwks http %d", resp.StatusCode)
	}
	var doc jwksDoc
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return jwkKey{}, err
	}
	byKid := make(map[string]jwkKey, len(doc.Keys))
	for _, k := range doc.Keys {
		byKid[k.Kid] = k
	}
	p.mu.Lock()
	p.jwks = byKid
	p.jwksAt = time.Now()
	p.mu.Unlock()

	if k, ok := byKid[kid]; ok {
		return k, nil
	}
	if kid == "" && len(doc.Keys) == 1 {
		return doc.Keys[0], nil
	}
	return jwkKey{}, fmt.Errorf("jwk %q not found", kid)
}

func verifyJWTSignature(alg string, signingInput, sig []byte, key jwkKey) error {
	var hashAlg crypto.Hash
	switch alg {
	case "RS256", "ES256":
		hashAlg = crypto.SHA256
	case "RS384", "ES384":
		hashAlg = crypto.SHA384
	case "RS512", "ES512":
		hashAlg = crypto.SHA512
	default:
		return fmt.Errorf("unsupported jwt alg %q", alg)
	}
	h := hashAlg.New()
	_, _ = h.Write(signingInput)
	digest := h.Sum(nil)

	switch {
	case strings.HasPrefix(alg, "RS") && key.Kty == "RSA":
		nb, err := base64.RawURLEncoding.DecodeString(key.N)
		if err != nil {
			return err
		}
		eb, err := base64.RawURLEncoding.DecodeString(key.E)
		if err != nil {
			return err
		}
		pub := &rsa.PublicKey{
			N: new(big.Int).SetBytes(nb),
			E: int(new(big.Int).SetBytes(eb).Int64()),
		}
		return rsa.VerifyPKCS1v15(pub, hashAlg, digest, sig)

	case strings.HasPrefix(alg, "ES") && key.Kty == "EC":
		var curve elliptic.Curve
		switch key.Crv {
		case "P-256":
			curve = elliptic.P256()
		case "P-384":
			curve = elliptic.P384()
		case "P-521":
			curve = elliptic.P521()
		default:
			return fmt.Errorf("unsupported curve %q", key.Crv)
		}
		xb, err := base64.RawURLEncoding.DecodeString(key.X)
		if err != nil {
			return err
		}
		yb, err := base64.RawURLEncoding.DecodeString(key.Y)
		if err != nil {
			return err
		}
		pub := &ecdsa.PublicKey{
			Curve: curve,
			X:     new(big.Int).SetBytes(xb),
			Y:     new(big.Int).SetBytes(yb),
		}
		half := len(sig) / 2
		if half == 0 || len(sig)%2 != 0 {
			return errors.New("invalid ecdsa signature length")
		}
		r := new(big.Int).SetBytes(sig[:half])
		s := new(big.Int).SetBytes(sig[half:])
		if !ecdsa.Verify(pub, digest, r, s) {
			return errors.New("ecdsa verification failed")
		}
		return nil
	default:
		return fmt.Errorf("key type %q incompatible with alg %q", key.Kty, alg)
	}
}

func audienceMatches(aud any, clientID string) bool {
	switch v := aud.(type) {
	case string:
		return v == clientID
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && s == clientID {
				return true
			}
		}
	}
	return false
}

func numericClaim(v any) (int64, bool) {
	switch t := v.(type) {
	case float64:
		return int64(t), true
	case int64:
		return t, true
	}
	return 0, false
}

func firstNonEmptyString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func extractGroups(m map[string]any) []string {
	var out []string
	for _, key := range []string{"groups", "roles"} {
		if list, ok := m[key].([]any); ok {
			for _, item := range list {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					out = append(out, strings.TrimSpace(s))
				}
			}
		}
	}
	return out
}

func randURLToken(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
