//go:build integration

// Package xxlcore drives RoundJob against a live official xxl-job-core 3.5.0 executor.
//
// It is not part of `go test ./...`. Start the stack with scripts/xxl-core-it.sh,
// which sets ROUNDJOB_IT_URL. Unset ROUNDJOB_IT_URL skips the test.
package xxlcore

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/roundjob/roundjob/internal/protocol/xxl"
)

func TestOfficialXxlJobCore(t *testing.T) {
	if os.Getenv("ROUNDJOB_IT_PHASE") == "remove" {
		t.Skip("registry-remove phase")
	}
	env := loadEnv(t)
	token := login(t, env)

	status, raw := do(t, http.MethodPost, env.base+"/api/apps", token, map[string]any{
		"appName": env.app, "title": "Official core", "addressType": 0,
	})
	if status != http.StatusCreated && status != http.StatusConflict {
		t.Fatalf("create app %d %s", status, raw)
	}

	addr := waitAddress(t, env, token)
	t.Logf("registered %s", addr)
	execURL := addr
	if env.execURL != "" {
		execURL = env.execURL
	}
	client := xxl.NewClient(env.accessToken, "/trigger", 5*time.Second)

	status, raw = do(t, http.MethodPost, env.base+"/api/jobs", token, map[string]any{
		"appName": env.app, "jobDesc": "core-it demo", "cron": "0 0 0 1 1 ?",
		"routeStrategy": "APP_ROUND", "blockStrategy": "SERIAL_EXECUTION",
		"executorHandler": "demoJobHandler", "executorParam": "hello-core",
		"executorTimeout": 0, "failRetryCount": 0, "enabled": false,
	})
	if status != http.StatusCreated {
		t.Fatalf("create job %d %s", status, raw)
	}
	var job struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(raw, &job); err != nil || job.ID <= 0 {
		t.Fatalf("job %s", raw)
	}

	// idleBeat before any run: the executor has no job thread, so 3.5.0 returns success.
	code, msg, err := client.IdleBeat(context.Background(), execURL, env.app, job.ID)
	if err != nil || code != xxl.CodeSuccess {
		t.Fatalf("idleBeat before run: %d %q %v", code, msg, err)
	}

	logRow := trigger(t, env, token, job.ID, nil)
	if logRow.TriggerCode != xxl.CodeSuccess || logRow.ExecutorAddress == "" {
		t.Fatalf("trigger %+v", logRow)
	}
	logRow = waitHandle(t, env, token, logRow.ID, xxl.CodeSuccess)
	if !strings.Contains(logRow.HandleMsg, "core-it ok") {
		t.Fatalf("callback msg %+v", logRow)
	}

	var rolled struct {
		LogContent string `json:"logContent"`
		IsEnd      bool   `json:"isEnd"`
	}
	status, raw = do(t, http.MethodGet, fmt.Sprintf("%s/api/logs/%d/executor-log?fromLineNum=1", env.base, logRow.ID), token, nil)
	if status != http.StatusOK {
		t.Fatalf("executor log %d %s", status, raw)
	}
	if err := json.Unmarshal(raw, &rolled); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rolled.LogContent, "hello-core") || strings.Contains(rolled.LogContent, "readLog fail") {
		t.Fatalf("rolling log %s", rolled.LogContent)
	}

	sleepParam := "sleep"
	sleepLog := trigger(t, env, token, job.ID, &sleepParam)
	if sleepLog.TriggerCode != xxl.CodeSuccess {
		t.Fatalf("sleep trigger %+v", sleepLog)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		code, msg, err = client.IdleBeat(context.Background(), execURL, env.app, job.ID)
		if err == nil && code == xxl.CodeFail {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("idleBeat never reported busy: %d %q %v", code, msg, err)
		}
		time.Sleep(200 * time.Millisecond)
	}

	status, raw = do(t, http.MethodPost, fmt.Sprintf("%s/api/logs/%d/kill", env.base, sleepLog.ID), token, map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("kill %d %s", status, raw)
	}
	var killed struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &killed); err != nil {
		t.Fatal(err)
	}
	if killed.Code != xxl.CodeSuccess {
		t.Fatalf("kill result %+v", killed)
	}

	deadline = time.Now().Add(15 * time.Second)
	for {
		code, msg, err = client.IdleBeat(context.Background(), execURL, env.app, job.ID)
		if err == nil && code == xxl.CodeSuccess {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("idleBeat after kill: %d %q %v", code, msg, err)
		}
		time.Sleep(200 * time.Millisecond)
	}

	assertBusyover(t, env, token, execURL)
}

// assertBusyover checks BUSYOVER against the single official executor.
// While demoJobHandler is sleeping, idleBeat fails and the scheduler must not
// send another /trigger. Multi-address preference is covered by the stub tests.
func assertBusyover(t *testing.T, env stackEnv, token, execURL string) {
	t.Helper()
	status, raw := do(t, http.MethodPost, env.base+"/api/jobs", token, map[string]any{
		"appName": env.app, "jobDesc": "core-it busyover", "cron": "0 0 0 1 1 ?",
		"routeStrategy": "BUSYOVER", "blockStrategy": "SERIAL_EXECUTION",
		"executorHandler": "demoJobHandler", "executorParam": "busyover",
		"executorTimeout": 0, "failRetryCount": 0, "enabled": false,
	})
	if status != http.StatusCreated {
		t.Fatalf("create busyover job %d %s", status, raw)
	}
	var job struct {
		ID            int64  `json:"id"`
		RouteStrategy string `json:"routeStrategy"`
	}
	if err := json.Unmarshal(raw, &job); err != nil || job.ID <= 0 || job.RouteStrategy != "BUSYOVER" {
		t.Fatalf("job %s", raw)
	}
	client := xxl.NewClient(env.accessToken, "/trigger", 5*time.Second)
	waitJobIdle(t, client, execURL, env.app, job.ID)

	row := trigger(t, env, token, job.ID, nil)
	if row.TriggerCode != xxl.CodeSuccess || row.ExecutorAddress == "" {
		t.Fatalf("busyover idle trigger %+v", row)
	}
	if !strings.Contains(row.TriggerMsg, "idleBeat") || !strings.Contains(row.TriggerMsg, "BUSYOVER") {
		t.Fatalf("idle trace %s", row.TriggerMsg)
	}
	waitJobIdle(t, client, execURL, env.app, job.ID)

	sleepParam := "sleep"
	sleepLog := trigger(t, env, token, job.ID, &sleepParam)
	if sleepLog.TriggerCode != xxl.CodeSuccess {
		t.Fatalf("busyover sleep %+v", sleepLog)
	}
	waitJobBusy(t, client, execURL, env.app, job.ID)

	blocked := trigger(t, env, token, job.ID, nil)
	if blocked.TriggerCode == xxl.CodeSuccess || blocked.ExecutorAddress != "" {
		t.Fatalf("busyover ran while the job was busy: %+v", blocked)
	}
	if !strings.Contains(blocked.TriggerMsg, "idleBeat") || !strings.Contains(blocked.TriggerMsg, "no idle executor") {
		t.Fatalf("busy trace %s", blocked.TriggerMsg)
	}

	status, raw = do(t, http.MethodPost, fmt.Sprintf("%s/api/logs/%d/kill", env.base, sleepLog.ID), token, map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("kill busyover sleep %d %s", status, raw)
	}
	var killed struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(raw, &killed); err != nil || killed.Code != xxl.CodeSuccess {
		t.Fatalf("kill busyover %s", raw)
	}
}

func waitJobIdle(t *testing.T, client *xxl.Client, execURL, app string, jobID int64) {
	t.Helper()
	waitIdleCode(t, client, execURL, app, jobID, xxl.CodeSuccess, 15*time.Second)
}

func waitJobBusy(t *testing.T, client *xxl.Client, execURL, app string, jobID int64) {
	t.Helper()
	waitIdleCode(t, client, execURL, app, jobID, xxl.CodeFail, 20*time.Second)
}

func waitIdleCode(t *testing.T, client *xxl.Client, execURL, app string, jobID int64, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var code int
	var msg string
	var err error
	for {
		code, msg, err = client.IdleBeat(context.Background(), execURL, app, jobID)
		if err == nil && code == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("idleBeat code %d, want %d (%q, %v)", code, want, msg, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func TestOfficialXxlJobCoreRegistryRemove(t *testing.T) {
	if os.Getenv("ROUNDJOB_IT_PHASE") != "remove" {
		t.Skip("set ROUNDJOB_IT_PHASE=remove after a graceful executor stop")
	}
	env := loadEnv(t)
	token := login(t, env)
	deadline := time.Now().Add(20 * time.Second)
	var last []string
	for {
		last = addresses(t, env, token)
		if len(last) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("executor still registered after shutdown: %v", last)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

type stackEnv struct {
	base        string
	app         string
	user        string
	password    string
	accessToken string
	execURL     string
}

func loadEnv(t *testing.T) stackEnv {
	t.Helper()
	base := strings.TrimRight(os.Getenv("ROUNDJOB_IT_URL"), "/")
	if base == "" {
		t.Skip("ROUNDJOB_IT_URL is unset")
	}
	app := os.Getenv("ROUNDJOB_IT_APP")
	if app == "" {
		app = "core-executor"
	}
	user := os.Getenv("ROUNDJOB_IT_USER")
	if user == "" {
		user = "admin"
	}
	pass := os.Getenv("ROUNDJOB_IT_PASSWORD")
	if pass == "" {
		pass = "admin"
	}
	access := os.Getenv("ROUNDJOB_IT_TOKEN")
	if access == "" {
		access = "roundjob-dev-token"
	}
	return stackEnv{
		base: base, app: app, user: user, password: pass,
		accessToken: access, execURL: strings.TrimRight(os.Getenv("ROUNDJOB_IT_EXECUTOR_URL"), "/"),
	}
}

type jobLog struct {
	ID              int64  `json:"id"`
	TriggerCode     int    `json:"triggerCode"`
	TriggerMsg      string `json:"triggerMsg"`
	ExecutorAddress string `json:"executorAddress"`
	HandleCode      int    `json:"handleCode"`
	HandleMsg       string `json:"handleMsg"`
}

func login(t *testing.T, env stackEnv) string {
	t.Helper()
	status, raw := do(t, http.MethodPost, env.base+"/api/login", "", map[string]any{
		"username": env.user, "password": env.password,
	})
	if status != http.StatusOK {
		t.Fatalf("login %d %s", status, raw)
	}
	var resp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || resp.Token == "" {
		t.Fatalf("login body %s", raw)
	}
	return resp.Token
}

func waitAddress(t *testing.T, env stackEnv, token string) string {
	t.Helper()
	deadline := time.Now().Add(45 * time.Second)
	var last []string
	for {
		last = addresses(t, env, token)
		if len(last) > 0 && strings.HasPrefix(last[0], "http") {
			return last[0]
		}
		if time.Now().After(deadline) {
			t.Fatalf("executor did not register: %v", last)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func addresses(t *testing.T, env stackEnv, token string) []string {
	t.Helper()
	var inst struct {
		Items []struct {
			Address string `json:"address"`
		} `json:"items"`
	}
	status, raw := do(t, http.MethodGet, env.base+"/api/apps/"+env.app+"/instances", token, nil)
	if status != http.StatusOK {
		t.Fatalf("instances %d %s", status, raw)
	}
	if err := json.Unmarshal(raw, &inst); err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(inst.Items))
	for _, it := range inst.Items {
		out = append(out, it.Address)
	}
	return out
}

func trigger(t *testing.T, env stackEnv, token string, jobID int64, param *string) jobLog {
	t.Helper()
	var body any
	if param != nil {
		body = map[string]any{"executorParam": *param}
	} else {
		body = map[string]any{}
	}
	status, raw := do(t, http.MethodPost, fmt.Sprintf("%s/api/jobs/%d/trigger", env.base, jobID), token, body)
	if status != http.StatusOK {
		t.Fatalf("trigger %d %s", status, raw)
	}
	var row jobLog
	if err := json.Unmarshal(raw, &row); err != nil {
		t.Fatal(err)
	}
	return row
}

func waitHandle(t *testing.T, env stackEnv, token string, logID int64, want int) jobLog {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	var row jobLog
	for {
		status, raw := do(t, http.MethodGet, fmt.Sprintf("%s/api/logs/%d", env.base, logID), token, nil)
		if status != http.StatusOK {
			t.Fatalf("get log %d %s", status, raw)
		}
		if err := json.Unmarshal(raw, &row); err != nil {
			t.Fatal(err)
		}
		if row.HandleCode == want {
			return row
		}
		if time.Now().After(deadline) {
			t.Fatalf("handle code %d, want %d: %+v", row.HandleCode, want, row)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func do(t *testing.T, method, url, token string, body any) (int, []byte) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, raw
}
