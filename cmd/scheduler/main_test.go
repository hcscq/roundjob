package main

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"

	"github.com/roundjob/roundjob/internal/config"
)

func TestHealthcheckURL(t *testing.T) {
	cases := []struct {
		addr string
		want string
	}{
		{"", "http://127.0.0.1:8080/healthz"},
		{":8080", "http://127.0.0.1:8080/healthz"},
		{"0.0.0.0:8080", "http://127.0.0.1:8080/healthz"},
		{"[::]:8080", "http://127.0.0.1:8080/healthz"},
		{"127.0.0.1:9090", "http://127.0.0.1:9090/healthz"},
		{"10.1.2.3:8080", "http://10.1.2.3:8080/healthz"},
		{"[::1]:8080", "http://[::1]:8080/healthz"},
	}
	for _, tc := range cases {
		got, err := healthcheckURL(tc.addr)
		if err != nil || got != tc.want {
			t.Fatalf("addr %q: %q %v", tc.addr, got, err)
		}
	}
	if _, err := healthcheckURL("not-a-hostport"); err == nil {
		t.Fatal("expected SplitHostPort to reject a bare hostname")
	}
}

func TestOpenRedisPings(t *testing.T) {
	mr := miniredis.RunT(t)
	addr := mr.Addr()
	rdb, err := openRedis(context.Background(), config.Config{RedisAddr: addr})
	if err != nil {
		t.Fatal(err)
	}
	_ = rdb.Close()
	mr.Close()
	if _, err := openRedis(context.Background(), config.Config{RedisAddr: addr}); err == nil {
		t.Fatal("ping against a stopped redis succeeded")
	}
	if _, err := openRedis(context.Background(), config.Config{RedisAddr: "://bad"}); err == nil {
		t.Fatal("bad redis url was accepted")
	}
}
