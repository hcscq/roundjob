// Package auth covers password checks, HMAC session tokens, and first-boot admin creation.
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/roundjob/roundjob/internal/config"
	"github.com/roundjob/roundjob/internal/store"
)

// Claims is the signed console session.
type Claims struct {
	Sub  string `json:"sub"`
	Role string `json:"role"`
	Exp  int64  `json:"exp"`
}

// compareHash is bcrypt.CompareHashAndPassword. Tests replace it to prove a
// missing account still pays for a hash comparison.
var compareHash = bcrypt.CompareHashAndPassword

// dummyHash is a real bcrypt hash so a missing username takes the same work
// as a wrong password. It is not a credential.
var dummyHash []byte

func init() {
	hash, err := bcrypt.GenerateFromPassword([]byte("roundjob-login-dummy"), bcrypt.DefaultCost)
	if err != nil {
		panic(err)
	}
	dummyHash = hash
}

// Authenticator issues and checks bearer tokens.
type Authenticator struct {
	repo   store.Repository
	secret []byte
	ttl    time.Duration
}

// New builds an authenticator. secret must already be resolved for the environment.
func New(repo store.Repository, secret string, ttl time.Duration) *Authenticator {
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	return &Authenticator{repo: repo, secret: []byte(secret), ttl: ttl}
}

// Login verifies a password and returns a bearer token.
func (a *Authenticator) Login(ctx context.Context, username, password string) (token string, exp time.Time, role string, err error) {
	user, err := a.repo.GetUser(ctx, username)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			_ = compareHash(dummyHash, []byte(password))
			return "", time.Time{}, "", fmt.Errorf("invalid username or password")
		}
		return "", time.Time{}, "", err
	}
	if compareHash([]byte(user.PasswordHash), []byte(password)) != nil {
		return "", time.Time{}, "", fmt.Errorf("invalid username or password")
	}
	exp = time.Now().Add(a.ttl)
	token, err = Sign(a.secret, user.Username, user.Role, exp)
	if err != nil {
		return "", time.Time{}, "", err
	}
	return token, exp, user.Role, nil
}

// Parse validates a bearer token.
func (a *Authenticator) Parse(token string) (Claims, error) {
	return Parse(a.secret, token)
}

// Allow reports whether the role holds permission. ADMIN's '*' row matches everything.
func (a *Authenticator) Allow(ctx context.Context, role, permission string) (bool, error) {
	return a.repo.HasPermission(ctx, role, permission)
}

// Sign creates a compact HMAC token: base64url(header).base64url(payload).base64url(mac).
func Sign(secret []byte, username, role string, exp time.Time) (string, error) {
	header, err := json.Marshal(map[string]string{"alg": "HS256", "typ": "JWT"})
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(Claims{Sub: username, Role: role, Exp: exp.Unix()})
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	unsigned := enc.EncodeToString(header) + "." + enc.EncodeToString(payload)
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(unsigned))
	return unsigned + "." + enc.EncodeToString(mac.Sum(nil)), nil
}

// Parse checks the MAC and the expiry.
func Parse(secret []byte, token string) (Claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return Claims{}, fmt.Errorf("invalid token")
	}
	unsigned := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(unsigned))
	want := mac.Sum(nil)
	got, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(want, got) {
		return Claims{}, fmt.Errorf("invalid token")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Claims{}, fmt.Errorf("invalid token")
	}
	var c Claims
	if err := json.Unmarshal(raw, &c); err != nil {
		return Claims{}, fmt.Errorf("invalid token")
	}
	if c.Sub == "" || c.Exp < time.Now().Unix() {
		return Claims{}, fmt.Errorf("invalid token")
	}
	return c, nil
}

// ValidRole reports whether role is one of the console roles.
func ValidRole(role string) bool {
	switch role {
	case "ADMIN", "OPERATOR", "VIEWER":
		return true
	default:
		return false
	}
}

var usernameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,63}$`)

// NormalizeUsername trims and checks the console login name.
func NormalizeUsername(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !usernameRe.MatchString(name) {
		return "", fmt.Errorf("username must match %s", usernameRe.String())
	}
	return name, nil
}

// HashPassword checks the length and returns a bcrypt hash.
// bcrypt only uses the first 72 bytes, so longer passwords are rejected.
func HashPassword(password string) (string, error) {
	if len(password) < 8 || len(password) > 72 {
		return "", fmt.Errorf("password must be 8 to 72 bytes")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// CheckPassword reports whether password matches hash.
func CheckPassword(hash, password string) error {
	if compareHash([]byte(hash), []byte(password)) != nil {
		return fmt.Errorf("invalid username or password")
	}
	return nil
}

// Bootstrap creates the first admin when the user table is empty.
// Production refuses the well-known password "admin" and an empty password.
func Bootstrap(ctx context.Context, repo store.Repository, cfg config.Config, logger *slog.Logger) error {
	n, err := repo.CountUsers(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	password := cfg.AdminPassword
	if cfg.IsProduction() {
		if password == "" || password == "admin" {
			return fmt.Errorf("set ROUNDJOB_ADMIN_PASSWORD to a non-default value before the first production boot")
		}
	}
	devDefault := false
	if password == "" {
		password = "admin"
		devDefault = true
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	user := cfg.AdminUser
	if user == "" {
		user = "admin"
	}
	if err := repo.CreateUser(ctx, user, string(hash), "ADMIN"); err != nil {
		// Two replicas can both observe an empty user table. The loser of the
		// unique insert should keep running; the winner already created admin.
		if errors.Is(err, store.ErrConflict) {
			if logger != nil {
				logger.Info("admin user already bootstrapped by another replica", "username", user)
			}
			return nil
		}
		return err
	}
	if devDefault && logger != nil {
		logger.Warn("bootstrapped admin with the development password; set ROUNDJOB_ADMIN_PASSWORD before exposing the console")
	} else if logger != nil {
		logger.Info("bootstrapped admin user", "username", user)
	}
	return nil
}
