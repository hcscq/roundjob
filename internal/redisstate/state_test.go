package redisstate

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newTest(t *testing.T) (*State, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return New(rdb, 2*time.Second), mr
}

func TestRegistryExpiresAndIsNotListed(t *testing.T) {
	st, mr := newTest(t)
	ctx := context.Background()
	if err := st.Register(ctx, "billing", "http://10.0.0.1:9999/", 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := st.Register(ctx, "billing", "http://10.0.0.2:9999/", 2*time.Second); err != nil {
		t.Fatal(err)
	}
	got, err := st.Addresses(ctx, "billing")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "http://10.0.0.1:9999/" || got[1] != "http://10.0.0.2:9999/" {
		t.Fatalf("unsorted or missing: %#v", got)
	}
	mr.FastForward(3 * time.Second)
	got, err = st.Addresses(ctx, "billing")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("expired instances still routable: %#v", got)
	}
	n, err := st.CountInstances(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("count %d", n)
	}
}

func TestLockNXAndCursor(t *testing.T) {
	st, _ := newTest(t)
	ctx := context.Background()
	ok, err := st.TryLock(ctx, 7, 1000, time.Minute)
	if err != nil || !ok {
		t.Fatalf("first lock ok=%v err=%v", ok, err)
	}
	ok, err = st.TryLock(ctx, 7, 1000, time.Minute)
	if err != nil || ok {
		t.Fatalf("second lock ok=%v err=%v", ok, err)
	}
	ok, err = st.TryLock(ctx, 7, 2000, time.Minute)
	if err != nil || !ok {
		t.Fatalf("other slot ok=%v err=%v", ok, err)
	}
	n1, err := st.Incr(ctx, AppRouteKey("billing"))
	if err != nil || n1 != 1 {
		t.Fatalf("cursor %d %v", n1, err)
	}
	n2, err := st.Incr(ctx, AppRouteKey("billing"))
	if err != nil || n2 != 2 {
		t.Fatalf("cursor %d %v", n2, err)
	}
}

func TestDeregister(t *testing.T) {
	st, _ := newTest(t)
	ctx := context.Background()
	if err := st.Register(ctx, "billing", "http://10.0.0.1:9999/", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := st.Deregister(ctx, "billing", "http://10.0.0.1:9999/"); err != nil {
		t.Fatal(err)
	}
	got, err := st.Addresses(ctx, "billing")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("still listed: %#v", got)
	}
}
