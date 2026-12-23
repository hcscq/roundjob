package customauth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/roundjob/roundjob/pkg/auth"
)

const ProviderID = "header-demo"

// Provider is a minimal stateless AuthProvider demonstrating external header or token auth.
type Provider struct {
	rt auth.AuthRuntime
}

func New() *Provider { return &Provider{} }

func (p *Provider) ID() string { return ProviderID }

func (p *Provider) Meta() auth.ProviderMeta {
	return auth.ProviderMeta{
		ID:          ProviderID,
		Type:        "external",
		DisplayName: "Header Auth Demo",
		UsesCookie:  false,
	}
}

func (p *Provider) Init(_ context.Context, rt auth.AuthRuntime) error {
	p.rt = rt
	return nil
}

// AllowStatelessPrincipals allows demo header identities without requiring pre-seeded rows in users.
func (p *Provider) AllowStatelessPrincipals() bool { return true }

func (p *Provider) Authenticate(_ context.Context, r *http.Request) (*auth.Principal, error) {
	if h := strings.TrimSpace(r.Header.Get("Authorization")); len(h) >= 7 && strings.EqualFold(h[:6], "bearer") {
		tok := strings.TrimSpace(h[7:])
		if tok != "" && p.rt.Sessions != nil {
			pr, err := p.rt.Sessions.ParseToken(tok)
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(pr.Provider) != ProviderID {
				return nil, errors.New("token provider mismatch")
			}
			pr.AuthMode = auth.AuthModeBearer
			return pr, nil
		}
	}
	user := strings.TrimSpace(r.Header.Get("X-Demo-User"))
	if user == "" {
		return nil, nil
	}
	role := strings.ToUpper(strings.TrimSpace(r.Header.Get("X-Demo-Role")))
	if role == "" {
		role = "ADMIN"
	}
	return &auth.Principal{
		Subject:     user,
		Username:    user,
		DisplayName: "Demo User " + user,
		Role:        role,
		Provider:    ProviderID,
		AuthMode:    auth.AuthModeBearer,
		ExpiresAt:   time.Now().UTC().Add(time.Hour),
	}, nil
}

func (p *Provider) RegisterRoutes(chi.Router) {}

func (p *Provider) Logout(http.ResponseWriter, *http.Request) error { return nil }
