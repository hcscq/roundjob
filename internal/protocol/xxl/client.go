package xxl

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Client calls an executor. TriggerPath defaults to /run (xxl-job-core 2.x).
// xxl-job-core 3.5.0 serves the same TriggerRequest on POST /trigger; set
// ROUNDJOB_EXECUTOR_TRIGGER_PATH=/trigger for that generation.
//
// Every call sends XXL-JOB-APPNAME when the caller passes an app name.
// 3.5.0 rejects the request when that header or the access token is blank.
type Client struct {
	token       string
	triggerPath string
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
	return &Client{
		token:       token,
		triggerPath: triggerPath,
		http: &http.Client{
			Timeout: timeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// Beat is the FAILOVER heartbeat. BUSYOVER is a different call (idleBeat) and is not used here.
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

// IdleBeat asks whether one job id is idle. It is not an instance-wide load signal.
func (c *Client) IdleBeat(ctx context.Context, addr, appName string, jobID int64) (int, string, error) {
	return c.post(ctx, addr, appName, "/idleBeat", IdleBeatParam{JobID: jobID})
}

// Run posts TriggerParam to the configured trigger path.
func (c *Client) Run(ctx context.Context, addr, appName string, p TriggerParam) (int, string, error) {
	return c.post(ctx, addr, appName, c.triggerPath, p)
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
