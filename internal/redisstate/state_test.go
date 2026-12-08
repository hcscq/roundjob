package redisstate

import (
	"context"
	"strings"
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
	if len(got) != 2 || got[0] != "http://10.0.0.1:9999" || got[1] != "http://10.0.0.2:9999" {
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

func TestListDoesNotDropAReregisteredInstance(t *testing.T) {
	st, mr := newTest(t)
	ctx := context.Background()
	raw := "http://10.0.0.9:9999/"
	canon := "http://10.0.0.9:9999"
	if err := st.Register(ctx, "billing", raw, time.Minute); err != nil {
		t.Fatal(err)
	}
	// The set still names the canonical address, and the inst key is gone,
	// which is what List observes before it cleans up. Register again before that cleanup.
	mr.Del(InstKey("billing", canon))
	if err := st.Register(ctx, "billing", raw, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := st.dropIfAbsent(ctx, "billing", canon); err != nil {
		t.Fatal(err)
	}
	got, err := st.Addresses(ctx, "billing")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != canon {
		t.Fatalf("reregistered instance was dropped: %#v", got)
	}
	n, err := st.CountInstances(ctx)
	if err != nil || n != 1 {
		t.Fatalf("count %d %v", n, err)
	}
}

func TestCountInstancesUsesExpiryIndex(t *testing.T) {
	st, _ := newTest(t)
	ctx := context.Background()
	a := "http://10.0.0.1:9999/"
	b := "http://10.0.0.2:9999/"
	if err := st.Register(ctx, "billing", a, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := st.Register(ctx, "billing", b, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := st.Register(ctx, "billing", b, time.Minute); err != nil {
		t.Fatal(err)
	}
	n, err := st.CountInstances(ctx)
	if err != nil || n != 2 {
		t.Fatalf("count %d %v", n, err)
	}
	if err := st.Deregister(ctx, "billing", a); err != nil {
		t.Fatal(err)
	}
	n, err = st.CountInstances(ctx)
	if err != nil || n != 1 {
		t.Fatalf("after deregister %d %v", n, err)
	}
	if err := st.Client().ZAdd(ctx, ExpiryKey(), redis.Z{
		Score:  float64(time.Now().Add(-time.Minute).Unix()),
		Member: expiryMember("billing", strings.TrimRight(b, "/")),
	}).Err(); err != nil {
		t.Fatal(err)
	}
	n, err = st.CountInstances(ctx)
	if err != nil || n != 0 {
		t.Fatalf("expired index %d %v", n, err)
	}
}

func TestRegistryTrailingSlashIsOneKey(t *testing.T) {
	st, _ := newTest(t)
	ctx := context.Background()
	if err := st.Register(ctx, "billing", "http://10.0.0.1:9999/", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := st.Register(ctx, "billing", "http://10.0.0.1:9999", time.Minute); err != nil {
		t.Fatal(err)
	}
	got, err := st.Addresses(ctx, "billing")
	if err != nil || len(got) != 1 || got[0] != "http://10.0.0.1:9999" {
		t.Fatalf("%v %v", got, err)
	}
	if err := st.Deregister(ctx, "billing", "http://10.0.0.1:9999/"); err != nil {
		t.Fatal(err)
	}
	got, err = st.Addresses(ctx, "billing")
	if err != nil || len(got) != 0 {
		t.Fatalf("still listed %#v %v", got, err)
	}
}

func TestLoginWindowAllow(t *testing.T) {
	st, _ := newTest(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		ok, err := st.Allow(ctx, "login:user:ada", 2, time.Minute)
		if err != nil || !ok {
			t.Fatalf("hit %d ok %v %v", i, ok, err)
		}
	}
	ok, err := st.Allow(ctx, "login:user:ada", 2, time.Minute)
	if err != nil || ok {
		t.Fatalf("third ok %v %v", ok, err)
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
