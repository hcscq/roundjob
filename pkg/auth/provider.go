// Package auth defines RoundJob's pluggable authentication provider contract,
// session management, and resource-level authorization types.
package auth

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/redis/go-redis/v9"
)

// AuthMode indicates how a request was authenticated.
type AuthMode string

const (
	AuthModeBearer AuthMode = "bearer"
	AuthModeCookie AuthMode = "cookie"
)

// Principal represents an authenticated caller.
type Principal struct {
	Subject     string         `json:"subject"`
	Username    string         `json:"username"`
	DisplayName string         `json:"displayName,omitempty"`
	Email       string         `json:"email,omitempty"`
	Role        string         `json:"role"`
	Provider    string         `json:"provider"`
	AuthMode    AuthMode       `json:"-"`
	SessionID   string         `json:"sessionId,omitempty"`
	ExpiresAt   time.Time      `json:"expiresAt"`
	Attributes  map[string]any `json:"attributes,omitempty"`
}

// CanonicalSubject returns a provider-qualified subject ("{provider}:{subject}")
// to prevent identity collisions across authentication providers.
func (p Principal) CanonicalSubject() string {
	prov := strings.TrimSpace(p.Provider)
	if prov == "" {
		prov = "local"
	}
	sub := strings.TrimSpace(p.Subject)
	if sub == "" {
		sub = strings.TrimSpace(p.Username)
	}
	return prov + ":" + sub
}

// ProviderMeta describes an authentication provider for the console login UI.
type ProviderMeta struct {
	ID          string `json:"id"`
	Type        string `json:"type"` // "password" | "oidc" | "external"
	DisplayName string `json:"displayName"`
	LoginPath   string `json:"loginPath,omitempty"`
	LogoutPath  string `json:"logoutPath,omitempty"`
	UsesCookie  bool   `json:"usesCookie"`
}

// UserRecord is the persistent user representation shared with UserStore.
type UserRecord struct {
	ID              int64     `json:"id"`
	Username        string    `json:"username"`
	PasswordHash    string    `json:"-"`
	Role            string    `json:"role"`
	Provider        string    `json:"provider"`
	ExternalSubject string    `json:"externalSubject,omitempty"`
	DisplayName     string    `json:"displayName,omitempty"`
	IsActive        bool      `json:"isActive"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// ExternalUserInput carries identity attributes from an external AuthProvider.
type ExternalUserInput struct {
	Provider        string
	ExternalSubject string
	Username        string
	DisplayName     string
	Email           string
	DefaultRole     string // Defaults to "PENDING" when empty.
}

// UserStore provides user lookup, provisioning, and role permission checks
// to authentication providers.
type UserStore interface {
	CountUsers(ctx context.Context) (int, error)
	CreateUser(ctx context.Context, username, passwordHash, role string) error
	GetUser(ctx context.Context, username string) (UserRecord, error)
	UpsertExternalUser(ctx context.Context, in ExternalUserInput) (UserRecord, error)
	HasPermission(ctx context.Context, role, permission string) (bool, error)
}

// AuthRuntime supplies shared dependencies when initializing an AuthProvider.
type AuthRuntime struct {
	Users         UserStore
	Redis         *redis.Client
	Sessions      *SessionManager
	Logger        *slog.Logger
	PublicBaseURL string
	Env           string
	Config        map[string]any
}

// Provider is the pluggable authentication provider interface.
type Provider interface {
	ID() string
	Meta() ProviderMeta
	Init(ctx context.Context, rt AuthRuntime) error
	Authenticate(ctx context.Context, r *http.Request) (*Principal, error)
	RegisterRoutes(r chi.Router)
	Logout(w http.ResponseWriter, r *http.Request) error
}

// StatelessPrincipalProvider may be implemented by custom AuthProviders that mint
// verifiable stateless tokens without requiring a row in the local users table.
type StatelessPrincipalProvider interface {
	AllowStatelessPrincipals() bool
}

type principalKey struct{}

// WithPrincipal attaches an authenticated Principal to ctx.
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFromContext extracts the authenticated Principal from ctx.
func PrincipalFromContext(ctx context.Context) (*Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(*Principal)
	if !ok || p == nil {
		return nil, false
	}
	return p, true
}

var (
	providerIDRe    = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	providerMu      sync.RWMutex
	providerFactory = map[string]func() Provider{}
)

// RegisterProvider registers an AuthProvider factory by ID at compile time.
func RegisterProvider(id string, factory func() Provider) {
	if !providerIDRe.MatchString(id) {
		panic(fmt.Sprintf("auth: invalid provider id %q", id))
	}
	if factory == nil {
		panic(fmt.Sprintf("auth: nil factory for provider %q", id))
	}
	providerMu.Lock()
	defer providerMu.Unlock()
	if _, exists := providerFactory[id]; exists {
		panic(fmt.Sprintf("auth: duplicate provider registration %q", id))
	}
	providerFactory[id] = factory
}

// LookupProviderFactory looks up a compile-time registered AuthProvider factory.
func LookupProviderFactory(id string) (func() Provider, bool) {
	providerMu.RLock()
	defer providerMu.RUnlock()
	f, ok := providerFactory[strings.TrimSpace(id)]
	return f, ok
}

// RegisteredProviders returns all registered provider IDs sorted alphabetically.
func RegisteredProviders() []string {
	providerMu.RLock()
	defer providerMu.RUnlock()
	out := make([]string, 0, len(providerFactory))
	for id := range providerFactory {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
