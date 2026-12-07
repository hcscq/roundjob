// Package stubexec is a small XXL-JOB executor used for local demos and tests.
// It registers with an admin, accepts /beat /idleBeat /run /kill /log, and
// posts /api/callback. It is not a copy of xxl-job-core.
package stubexec

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/roundjob/roundjob/internal/protocol/xxl"
)

// Config is the stub process configuration. Environment variables are applied by main.
type Config struct {
	Admin     string
	App       string
	Listen    string
	Advertise string
	Token     string
	Interval  time.Duration
}

// Executor is an in-memory executor. Handler can be mounted on httptest.
type Executor struct {
	Admin string
	Token string
	Log   *slog.Logger

	mu       sync.Mutex
	runs     []xxl.TriggerParam
	logs     map[int64]string
	inflight map[int64]int
	sticky   map[int64]bool
}

// New builds an executor that callbacks to admin (for example http://host:8080/xxl-job-admin).
func New(admin, token string) *Executor {
	return &Executor{
		Admin: admin,
		Token: token,
		Log:   slog.Default(),
		logs:  map[int64]string{},
	}
}

// SetBusy forces /idleBeat for jobID to fail until cleared.
// A non-positive jobID is ignored. A trigger that was accepted also reports
// busy until the callback is sent, even when SetBusy was not used.
func (e *Executor) SetBusy(jobID int64, busy bool) {
	if jobID <= 0 {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sticky == nil {
		e.sticky = map[int64]bool{}
	}
	if busy {
		e.sticky[jobID] = true
		return
	}
	delete(e.sticky, jobID)
}

// Runs returns trigger requests received so far.
func (e *Executor) Runs() []xxl.TriggerParam {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]xxl.TriggerParam, len(e.runs))
	copy(out, e.runs)
	return out
}

// Handler is the executor HTTP API.
func (e *Executor) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/beat", e.ok)
	mux.HandleFunc("/idleBeat", e.idle)
	mux.HandleFunc("/run", e.run)
	mux.HandleFunc("/kill", e.ok)
	mux.HandleFunc("/log", e.log)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		e.ok(w, r)
	})
	return mux
}

func (e *Executor) ok(w http.ResponseWriter, r *http.Request) {
	xxl.WriteReturn(w, xxl.CodeSuccess, "", nil)
}

func (e *Executor) idle(w http.ResponseWriter, r *http.Request) {
	var p xxl.IdleBeatParam
	_ = json.NewDecoder(r.Body).Decode(&p)
	if p.JobID == 0 {
		xxl.WriteReturn(w, xxl.CodeFail, "jobId required", nil)
		return
	}
	if e.jobBusy(p.JobID) {
		xxl.WriteReturn(w, xxl.CodeFail, "job is running", nil)
		return
	}
	xxl.WriteReturn(w, xxl.CodeSuccess, "", nil)
}

func (e *Executor) jobBusy(jobID int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.sticky[jobID] || e.inflight[jobID] > 0
}

func (e *Executor) markDone(jobID int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.inflight[jobID] == 0 {
		return
	}
	e.inflight[jobID]--
	if e.inflight[jobID] == 0 {
		delete(e.inflight, jobID)
	}
}

func (e *Executor) run(w http.ResponseWriter, r *http.Request) {
	var p xxl.TriggerParam
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		xxl.WriteReturn(w, xxl.CodeFail, "bad trigger", nil)
		return
	}
	e.mu.Lock()
	e.runs = append(e.runs, p)
	e.logs[p.LogID] = fmt.Sprintf("handler=%s params=%s logDateTime=%d\n", p.ExecutorHandler, p.ExecutorParams, p.LogDateTime)
	accepted := p.ExecutorHandler != "deny"
	if accepted {
		if e.inflight == nil {
			e.inflight = map[int64]int{}
		}
		e.inflight[p.JobID]++
	}
	e.mu.Unlock()
	if !accepted {
		xxl.WriteReturn(w, xxl.CodeFail, "denied", nil)
		return
	}
	handle := xxl.CodeSuccess
	msg := "stub success"
	if p.ExecutorHandler == "fail" {
		handle = xxl.CodeFail
		msg = "stub failure"
	}
	// Callback after the response so the admin can finish updating trigger_code.
	// idleBeat reports this job busy until that callback is sent.
	go func() {
		defer e.markDone(p.JobID)
		time.Sleep(20 * time.Millisecond)
		e.callback(p, handle, msg)
	}()
	xxl.WriteReturn(w, xxl.CodeSuccess, "", nil)
}

func (e *Executor) log(w http.ResponseWriter, r *http.Request) {
	var p xxl.LogParam
	_ = json.NewDecoder(r.Body).Decode(&p)
	e.mu.Lock()
	content := e.logs[p.LogID]
	e.mu.Unlock()
	if content == "" {
		content = "no output\n"
	}
	xxl.WriteReturn(w, xxl.CodeSuccess, "", xxl.LogResult{
		FromLineNum: p.FromLineNum,
		ToLineNum:   p.FromLineNum + 1,
		LogContent:  content,
		IsEnd:       true,
	})
}

func (e *Executor) callback(p xxl.TriggerParam, handle int, msg string) {
	if e.Admin == "" {
		return
	}
	body, _ := json.Marshal([]xxl.HandleCallback{{
		LogID:      p.LogID,
		LogDateTim: p.LogDateTime,
		HandleCode: handle,
		HandleMsg:  msg,
	}})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, trimRight(e.Admin)+"/api/callback", bytes.NewReader(body))
	if err != nil {
		e.Log.Error("callback request", "err", err)
		return
	}
	req.Header.Set("Content-Type", xxl.ContentTypeJSON)
	if e.Token != "" {
		req.Header.Set(xxl.HeaderAccessToken, e.Token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.Log.Error("callback", "err", err, "logId", p.LogID)
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
}

// Register posts one registry heartbeat.
func Register(ctx context.Context, admin, app, advertise, token string) error {
	body, _ := json.Marshal(xxl.RegistryParam{
		RegistryGroup: "EXECUTOR",
		RegistryKey:   app,
		RegistryValue: advertise,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, trimRight(admin)+"/api/registry", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", xxl.ContentTypeJSON)
	if token != "" {
		req.Header.Set(xxl.HeaderAccessToken, token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("registry http %d: %s", resp.StatusCode, raw)
	}
	var env xxl.ReturnT
	if err := json.Unmarshal(raw, &env); err != nil {
		return err
	}
	if env.Code != xxl.CodeSuccess {
		msg := ""
		if env.Msg != nil {
			msg = *env.Msg
		}
		return fmt.Errorf("registry code %d: %s", env.Code, msg)
	}
	return nil
}

// Run serves the executor and refreshes registration until ctx is cancelled.
func Run(ctx context.Context, cfg Config, logger *slog.Logger) error {
	if cfg.Interval <= 0 {
		cfg.Interval = 20 * time.Second
	}
	ex := New(cfg.Admin, cfg.Token)
	ex.Log = logger
	srv := &http.Server{Addr: cfg.Listen, Handler: ex.Handler(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		sh, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(sh)
	}()
	go func() {
		t := time.NewTicker(cfg.Interval)
		defer t.Stop()
		for {
			rctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			if err := Register(rctx, cfg.Admin, cfg.App, cfg.Advertise, cfg.Token); err != nil {
				logger.Error("registry", "err", err)
			} else {
				logger.Info("registered", "app", cfg.App, "addr", cfg.Advertise)
			}
			cancel()
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	logger.Info("stub executor listening", "addr", cfg.Listen, "advertise", cfg.Advertise)
	err := srv.ListenAndServe()
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

func trimRight(s string) string {
	for len(s) > 0 && s[len(s)-1] == '/' {
		s = s[:len(s)-1]
	}
	return s
}
