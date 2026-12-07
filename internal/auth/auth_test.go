package auth

import (
	"testing"
	"time"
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
