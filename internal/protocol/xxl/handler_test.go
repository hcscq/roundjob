package xxl

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-chi/chi/v5"
	"github.com/redis/go-redis/v9"

	"github.com/roundjob/roundjob/internal/redisstate"
)

func TestCallbackJSONUsesHistoricalTypo(t *testing.T) {
	b, err := json.Marshal(HandleCallback{LogID: 1, LogDateTim: 2, HandleCode: 200, HandleMsg: "ok"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, []byte(`"logDateTim"`)) {
		t.Fatalf("missing logDateTim: %s", b)
	}
	if bytes.Contains(b, []byte(`"logDateTime"`)) {
		t.Fatalf("callback must not spell logDateTime: %s", b)
	}
	tb, err := json.Marshal(TriggerParam{LogID: 1, LogDateTime: 2, ExecutorParams: "p"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(tb, []byte(`"logDateTime"`)) || !bytes.Contains(tb, []byte(`"executorParams"`)) {
		t.Fatalf("trigger fields: %s", tb)
	}
}

type captureCB struct{ items []HandleCallback }

func (c *captureCB) OnCallback(ctx context.Context, items []HandleCallback) error {
	c.items = append(c.items, items...)
	return nil
}

type terminalCB struct{}

func (terminalCB) OnCallback(context.Context, []HandleCallback) error {
	return ErrTerminalCallback
}

func TestTerminalCallbackIsAcknowledged(t *testing.T) {
	h := &Handler{Token: "sekret", Callback: terminalCB{}}
	r := chi.NewRouter()
	r.Route("/xxl-job-admin", func(r chi.Router) {
		r.Use(h.CheckToken)
		h.Mount(r)
	})
	body := []byte(`[{"logId":9,"logDateTim":1,"handleCode":500,"handleMsg":"late"}]`)
	req := httptest.NewRequest(http.MethodPost, "/xxl-job-admin/api/callback", bytes.NewReader(body))
	req.Header.Set(HeaderAccessToken, "sekret")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"code":200`)) || !bytes.Contains(rec.Body.Bytes(), []byte(`log already finished`)) {
		t.Fatalf("terminal callback: %s", rec.Body.String())
	}
}

func TestRegistryAndToken(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	st := redisstate.New(rdb, time.Minute)
	h := &Handler{Registry: st, TTL: time.Minute, Token: "sekret", Callback: &captureCB{}}
	r := chi.NewRouter()
	r.Route("/xxl-job-admin", func(r chi.Router) {
		r.Use(h.CheckToken)
		h.Mount(r)
	})

	body := []byte(`{"registryGroup":"EXECUTOR","registryKey":"billing","registryValue":"http://10.0.0.9:9999/"}`)
	req := httptest.NewRequest(http.MethodPost, "/xxl-job-admin/api/registry", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 200 || !bytes.Contains(rec.Body.Bytes(), []byte(`"code":500`)) {
		t.Fatalf("missing token: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/xxl-job-admin/api/registry", bytes.NewReader(body))
	req.Header.Set(HeaderAccessToken, "sekret")
	req.Header.Set("Content-Type", ContentTypeJSON)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"code":200`)) {
		t.Fatalf("registry: %s", rec.Body.String())
	}
	addrs, err := st.Addresses(context.Background(), "billing")
	if err != nil || len(addrs) != 1 {
		t.Fatalf("%v %v", addrs, err)
	}

	cb := []byte(`[{"logId":9,"logDateTim":1700000000000,"handleCode":200,"handleMsg":"done"}]`)
	req = httptest.NewRequest(http.MethodPost, "/xxl-job-admin/api/callback", bytes.NewReader(cb))
	req.Header.Set(HeaderAccessToken, "sekret")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"code":200`)) {
		t.Fatalf("callback: %s", rec.Body.String())
	}
}

func TestCallbackListFromCore35(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	st := redisstate.New(rdb, time.Minute)
	got := &captureCB{}
	h := &Handler{Registry: st, TTL: time.Minute, Token: "sekret", Callback: got}
	r := chi.NewRouter()
	r.Route("/xxl-job-admin", func(r chi.Router) {
		r.Use(h.CheckToken)
		h.Mount(r)
	})

	// xxl-job-core 3.5.0 AdminBiz.callback posts CallbackRequest, not a raw array.
	// The trigger time field is logDateTime (the 2.x logDateTim typo was removed).
	body := []byte(`{"callbackList":[{"logId":9,"logDateTime":1700000000000,"handleCode":200,"handleMsg":"core-it ok"}]}`)
	req := httptest.NewRequest(http.MethodPost, "/xxl-job-admin/api/callback", bytes.NewReader(body))
	req.Header.Set(HeaderAccessToken, "sekret")
	req.Header.Set(HeaderAppName, "core-executor")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"code":200`)) || !bytes.Contains(rec.Body.Bytes(), []byte(`"data":null`)) {
		t.Fatalf("callbackList: %s", rec.Body.String())
	}
	if len(got.items) != 1 || got.items[0].LogID != 9 || got.items[0].LogDateTime != 1700000000000 || got.items[0].HandleMsg != "core-it ok" {
		t.Fatalf("parsed %+v", got.items)
	}

	// A wrapper with no list is not a 2.x array and is not a 3.5 callback.
	req = httptest.NewRequest(http.MethodPost, "/xxl-job-admin/api/callback", bytes.NewReader([]byte(`{"logId":1}`)))
	req.Header.Set(HeaderAccessToken, "sekret")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"code":500`)) {
		t.Fatalf("bare object should fail: %s", rec.Body.String())
	}
}
