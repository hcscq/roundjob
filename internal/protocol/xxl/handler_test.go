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
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/redis/go-redis/v9"

	"github.com/roundjob/roundjob/internal/job"
	"github.com/roundjob/roundjob/internal/metrics"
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

type appliedTerminal struct{}

func (appliedTerminal) OnCallback(context.Context, []HandleCallback) error {
	return &TerminalCallbackError{Applied: []HandleCallback{{LogID: 2, HandleCode: 200, HandleMsg: "done"}}}
}

func TestMixedTerminalCallbackCountsApplied(t *testing.T) {
	met := metrics.New()
	h := &Handler{Token: "sekret", Callback: appliedTerminal{}, Metrics: met}
	r := chi.NewRouter()
	r.Route("/xxl-job-admin", func(r chi.Router) {
		r.Use(h.CheckToken)
		h.Mount(r)
	})
	body := []byte(`[{"logId":1,"logDateTim":1,"handleCode":500,"handleMsg":"late"},{"logId":2,"logDateTim":1,"handleCode":200,"handleMsg":"done"}]`)
	req := httptest.NewRequest(http.MethodPost, "/xxl-job-admin/api/callback", bytes.NewReader(body))
	req.Header.Set(HeaderAccessToken, "sekret")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"code":200`)) {
		t.Fatalf("mixed: %s", rec.Body.String())
	}
	if n := counterValue(t, met.CallbackTotal.WithLabelValues("success")); n != 1 {
		t.Fatalf("success callbacks %v", n)
	}
	if n := counterValue(t, met.CallbackTotal.WithLabelValues("failure")); n != 0 {
		t.Fatalf("failure callbacks %v", n)
	}

	h.Callback = terminalCB{}
	req = httptest.NewRequest(http.MethodPost, "/xxl-job-admin/api/callback", bytes.NewReader(body))
	req.Header.Set(HeaderAccessToken, "sekret")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if n := counterValue(t, met.CallbackTotal.WithLabelValues("success")); n != 1 {
		t.Fatalf("retry counted a finished log: %v", n)
	}
}

func counterValue(t *testing.T, c prometheus.Counter) float64 {
	t.Helper()
	var metric dto.Metric
	if err := c.Write(&metric); err != nil || metric.Counter == nil {
		t.Fatalf("counter: %v", err)
	}
	return metric.Counter.GetValue()
}

func TestRegistryRejectsDeniedAddress(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	st := redisstate.New(rdb, time.Minute)
	policy, err := job.ParseAddressPolicy("", true)
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{Registry: st, TTL: time.Minute, Token: "sekret", Addresses: policy}
	r := chi.NewRouter()
	r.Route("/xxl-job-admin", func(r chi.Router) {
		r.Use(h.CheckToken)
		h.Mount(r)
	})
	for _, addr := range []string{"http://169.254.169.254/", "http://127.0.0.1:9999/"} {
		body := []byte(`{"registryGroup":"EXECUTOR","registryKey":"billing","registryValue":"` + addr + `"}`)
		req := httptest.NewRequest(http.MethodPost, "/xxl-job-admin/api/registry", bytes.NewReader(body))
		req.Header.Set(HeaderAccessToken, "sekret")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if !bytes.Contains(rec.Body.Bytes(), []byte(`"code":500`)) {
			t.Fatalf("%s: %s", addr, rec.Body.String())
		}
	}
	addrs, err := st.Addresses(context.Background(), "billing")
	if err != nil || len(addrs) != 0 {
		t.Fatalf("stored %v %v", addrs, err)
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
