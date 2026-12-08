// Package alert posts failure events to an operator webhook.
// RoundJob does not send mail. alarmEmail is included so Alertmanager or
// another receiver can route the event.
package alert

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/roundjob/roundjob/internal/job"
)

// Event is the JSON body posted to ROUNDJOB_ALERT_WEBHOOK_URL.
type Event struct {
	JobID      int64  `json:"jobId"`
	AppName    string `json:"appName"`
	LogID      int64  `json:"logId"`
	AlarmEmail string `json:"alarmEmail"`
	Author     string `json:"author"`
	Code       int    `json:"code"`
	Msg        string `json:"msg"`
}

// Webhook delivers events asynchronously. An empty URL is a no-op.
// Dialing reuses the executor address policy, so link-local and metadata
// destinations are refused.
type Webhook struct {
	url     string
	timeout time.Duration
	policy  job.AddressPolicy
	log     *slog.Logger
	client  *http.Client
	sync    bool
}

// New builds a webhook client. url must already pass the address policy.
func New(rawURL string, timeout time.Duration, policy job.AddressPolicy, log *slog.Logger) (*Webhook, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return &Webhook{}, nil
	}
	if err := policy.CheckURL(rawURL); err != nil {
		return nil, fmt.Errorf("alert webhook: %w", err)
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	w := &Webhook{url: rawURL, timeout: timeout, policy: policy, log: log}
	w.client = &http.Client{
		Timeout:   timeout,
		Transport: w.transport(),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return w, nil
}

// SetSync makes Notify wait for the POST. Tests use it.
func (w *Webhook) SetSync(sync bool) {
	if w != nil {
		w.sync = sync
	}
}

func (w *Webhook) transport() http.RoundTripper {
	var base *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		base = dt.Clone()
	} else {
		base = &http.Transport{}
	}
	base.Proxy = nil
	base.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return w.policy.DialContext(ctx, network, addr)
	}
	return base
}

// Notify posts ev without blocking the caller. A nil or unconfigured webhook returns immediately.
func (w *Webhook) Notify(ev Event) {
	if w == nil || w.url == "" {
		return
	}
	if w.sync {
		ctx, cancel := context.WithTimeout(context.Background(), w.timeout)
		defer cancel()
		if err := w.Send(ctx, ev); err != nil && w.log != nil {
			w.log.Warn("alert webhook", "err", err, "jobId", ev.JobID, "logId", ev.LogID)
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), w.timeout)
		defer cancel()
		if err := w.Send(ctx, ev); err != nil && w.log != nil {
			w.log.Warn("alert webhook", "err", err, "jobId", ev.JobID, "logId", ev.LogID)
		}
	}()
}

// Send posts one event. Callers that need the error use this directly.
func (w *Webhook) Send(ctx context.Context, ev Event) error {
	if w == nil || w.url == "" {
		return nil
	}
	if err := w.policy.CheckURL(w.url); err != nil {
		return err
	}
	body, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("alert webhook http %d", resp.StatusCode)
	}
	return nil
}
