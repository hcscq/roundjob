package auth

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/roundjob/roundjob/internal/config"
	"github.com/roundjob/roundjob/internal/store"
	"github.com/roundjob/roundjob/internal/store/mem"
)

func TestSignAndParse(t *testing.T) {
	secret := []byte("session-secret-value")
	exp := time.Now().Add(time.Hour)
	tok, err := Sign(secret, "admin", "ADMIN", exp)
	if err != nil {
		t.Fatal(err)
	}
	c, err := Parse(secret, tok)
	if err != nil {
		t.Fatal(err)
	}
	if c.Sub != "admin" || c.Role != "ADMIN" {
		t.Fatalf("%+v", c)
	}
	if _, err := Parse([]byte("other-secret-value"), tok); err == nil {
		t.Fatal("expected bad signature")
	}
	old, err := Sign(secret, "admin", "ADMIN", time.Now().Add(-time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(secret, old); err == nil {
		t.Fatal("expected expiry")
	}
}

type conflictUsers struct {
	*mem.Store
}

func (conflictUsers) CreateUser(context.Context, string, string, string) error {
	return store.ErrConflict
}

func TestBootstrapIgnoresReplicaRace(t *testing.T) {
	repo := &conflictUsers{Store: mem.New()}
	cfg := config.Config{Env: "development", AdminUser: "admin", AdminPassword: "admin"}
	logger := slog.New(slog.NewTextHandler(nopWriter{}, nil))
	if err := Bootstrap(context.Background(), repo, cfg, logger); err != nil {
		t.Fatal(err)
	}
}

type nopWriter struct{}

func (nopWriter) Write(p []byte) (int, error) { return len(p), nil }
