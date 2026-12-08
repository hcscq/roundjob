package xxl

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/roundjob/roundjob/internal/job"
)

// Client calls an executor. TriggerPath defaults to /run (xxl-job-core 2.x).
// xxl-job-core 3.5.0 serves the same TriggerRequest on POST /trigger; set
// ROUNDJOB_EXECUTOR_TRIGGER_PATH=/trigger for that generation.
//
// Every call sends XXL-JOB-APPNAME when the caller passes an app name.
// 3.5.0 rejects the request when that header or the access token is blank.
// Addresses are checked before the access token is attached. The client does
// not use HTTP_PROXY, so a proxy cannot skip that check.
type Client struct {
	token       string
	triggerPath string
	policy      job.AddressPolicy
	http        *http.Client
}

// NewClient builds an executor client. timeout covers the whole request.
func NewClient(token, triggerPath string, timeout time.Duration) *Client {
	if triggerPath == "" {
		triggerPath = "/run"
	}
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	c := &Client{
		token:       token,
		triggerPath: triggerPath,
		policy:      job.AddressPolicy{},
	}
	c.http = &http.Client{
		Timeout:   timeout,
		Transport: c.transport(),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return c
}

// SetAddressPolicy replaces the dial policy. The default policy already
// refuses link-local and metadata destinations and allows loopback.
func (c *Client) SetAddressPolicy(p job.AddressPolicy) {
	c.policy = p
	if c.http != nil {
		c.http.Transport = c.transport()
	}
}

func (c *Client) transport() http.RoundTripper {
	var base *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		base = dt.Clone()
	} else {
		base = &http.Transport{}
	}
	// Proxy would connect before DialContext and could forward the token.
	base.Proxy = nil
	// DefaultTransport keeps two idle connections per host. One app often
	// dials the same executor for /beat, /idleBeat, and /run, and several
	// jobs share that host. A larger pool avoids redialing those keep-alives.
	base.MaxIdleConns = 256
	base.MaxIdleConnsPerHost = 32
	base.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return c.policy.DialContext(ctx, network, addr)
	}
	return base
}

// Beat is the FAILOVER heartbeat.
// appName is the executor AppName sent as XXL-JOB-APPNAME.
func (c *Client) Beat(ctx context.Context, addr, appName string) error {
	code, _, err := c.post(ctx, addr, appName, "/beat", map[string]any{})
	if err != nil {
		return err
	}
	if code != CodeSuccess {
		return fmt.Errorf("beat code %d", code)
	}
	return nil
}

// IdleBeat asks whether jobID is idle on this executor. BUSYOVER uses it.
// Code 200 means idle. It is not an instance-wide load signal.
func (c *Client) IdleBeat(ctx context.Context, addr, appName string, jobID int64) (int, string, error) {
	return c.post(ctx, addr, appName, "/idleBeat", IdleBeatParam{JobID: jobID})
}

// Run posts TriggerParam. path overrides the client default when it is not empty.
// An empty path uses ROUNDJOB_EXECUTOR_TRIGGER_PATH, which NewClient stored.
func (c *Client) Run(ctx context.Context, addr, appName, path string, p TriggerParam) (int, string, error) {
	if strings.TrimSpace(path) == "" {
		path = c.triggerPath
	}
	return c.post(ctx, addr, appName, path, p)
}

// Kill asks the executor to stop a job id.
func (c *Client) Kill(ctx context.Context, addr, appName string, jobID int64) (int, string, error) {
	return c.post(ctx, addr, appName, "/kill", KillParam{JobID: jobID})
}

// FetchLog reads rolling executor output. p is normalized so both date spellings are sent.
func (c *Client) FetchLog(ctx context.Context, addr, appName string, p LogParam) (LogResult, error) {
	var zero LogResult
	body, err := c.postRaw(ctx, addr, appName, "/log", p.withBothDates())
	if err != nil {
		return zero, err
	}
	var env ReturnT
	if err := json.Unmarshal(body, &env); err != nil {
		return zero, fmt.Errorf("decode log: %w", err)
	}
	if env.Code != CodeSuccess {
		msg := ""
		if env.Msg != nil {
			msg = *env.Msg
		}
		return zero, fmt.Errorf("log code %d: %s", env.Code, msg)
	}
	raw := env.payload()
	if len(raw) == 0 || string(raw) == "null" {
		return zero, nil
	}
	var result LogResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return zero, err
	}
	return result, nil
}

func (c *Client) post(ctx context.Context, addr, appName, path string, payload any) (int, string, error) {
	body, err := c.postRaw(ctx, addr, appName, path, payload)
	if err != nil {
		return 0, "", err
	}
	var env ReturnT
	if err := json.Unmarshal(body, &env); err != nil {
		return 0, "", fmt.Errorf("decode executor response: %w", err)
	}
	msg := ""
	if env.Msg != nil {
		msg = *env.Msg
	}
	return env.Code, msg, nil
}

func (c *Client) postRaw(ctx context.Context, addr, appName, path string, payload any) ([]byte, error) {
	if err := c.policy.CheckURL(addr); err != nil {
		return nil, err
	}
	buf := &bytes.Buffer{}
	if payload == nil {
		buf.WriteString("{}")
	} else if err := json.NewEncoder(buf).Encode(payload); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, joinURL(addr, path), buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", ContentTypeJSON)
	if c.token != "" {
		req.Header.Set(HeaderAccessToken, c.token)
	}
	if appName != "" {
		req.Header.Set(HeaderAppName, appName)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("executor http %d", resp.StatusCode)
	}
	return body, nil
}

func joinURL(addr, path string) string {
	base := strings.TrimRight(addr, "/")
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return base + path
}
