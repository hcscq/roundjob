package xxl

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/roundjob/roundjob/internal/job"
)

func TestClientSendsAppNameAndReadsData(t *testing.T) {
	var gotPath, gotToken, gotApp, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotToken = r.Header.Get(HeaderAccessToken)
		gotApp = r.Header.Get(HeaderAppName)
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "text/html;charset=UTF-8")
		switch r.URL.Path {
		case "/log":
			_, _ = w.Write([]byte(`{"code":200,"msg":"Success","data":{"fromLineNum":1,"toLineNum":2,"logContent":"roundjob-core-it param=hello-core\n","isEnd":false}}`))
		default:
			_, _ = w.Write([]byte(`{"code":200,"msg":"Success","data":null}`))
		}
	}))
	t.Cleanup(srv.Close)

	c := NewClient("roundjob-dev-token", "/trigger", time.Second)
	code, msg, err := c.Run(context.Background(), srv.URL, "core-executor", "", TriggerParam{
		JobID: 7, ExecutorHandler: "demoJobHandler", ExecutorParams: "hello-core",
		ExecutorBlockStrategy: "SERIAL_EXECUTION", GlueType: "BEAN",
		LogID: 11, LogDateTime: 1700000000000, BroadcastTotal: 1,
	})
	if err != nil || code != CodeSuccess || msg != "Success" {
		t.Fatalf("run %d %q %v", code, msg, err)
	}
	if gotPath != "/trigger" || gotToken != "roundjob-dev-token" || gotApp != "core-executor" {
		t.Fatalf("path=%s token=%s app=%s", gotPath, gotToken, gotApp)
	}
	if !strings.Contains(gotBody, `"glueType":"BEAN"`) || !strings.Contains(gotBody, `"logDateTime":1700000000000`) {
		t.Fatalf("trigger body %s", gotBody)
	}
	if _, _, err := c.Run(context.Background(), srv.URL, "core-executor", "/custom", TriggerParam{JobID: 8}); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/custom" {
		t.Fatalf("override path %s", gotPath)
	}

	// Only the 2.x spelling is set. The client must also send logDateTime or
	// 3.5.0 looks up the log file under 1970-01-01.
	log, err := c.FetchLog(context.Background(), srv.URL+"/", "core-executor", LogParam{
		LogDateTim: 1700000000000, LogID: 11, FromLineNum: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotBody, `"logDateTim":1700000000000`) || !strings.Contains(gotBody, `"logDateTime":1700000000000`) {
		t.Fatalf("log body %s", gotBody)
	}
	if log.FromLineNum != 1 || !strings.Contains(log.LogContent, "hello-core") || log.IsEnd {
		t.Fatalf("log result %+v", log)
	}

	code, msg, err = c.IdleBeat(context.Background(), srv.URL, "core-executor", 7)
	if err != nil || code != CodeSuccess {
		t.Fatalf("idle %d %q %v", code, msg, err)
	}
	if !strings.Contains(gotBody, `"jobId":7`) || gotApp != "core-executor" {
		t.Fatalf("idle body %s app %s", gotBody, gotApp)
	}
}

func TestClientReadsLegacyContent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":200,"msg":null,"content":{"fromLineNum":1,"toLineNum":1,"logContent":"stub\n","isEnd":true}}`))
	}))
	t.Cleanup(srv.Close)
	c := NewClient("", "/run", time.Second)
	log, err := c.FetchLog(context.Background(), srv.URL, "", LogParam{LogID: 1, LogDateTime: 5, FromLineNum: 1})
	if err != nil {
		t.Fatal(err)
	}
	if log.LogContent != "stub\n" || !log.IsEnd {
		t.Fatalf("%+v", log)
	}
}

func TestClientPoolsIdleConnsPerHost(t *testing.T) {
	c := NewClient("t", "/run", time.Second)
	tr, ok := c.http.Transport.(*http.Transport)
	if !ok || tr.MaxIdleConnsPerHost < 32 || tr.MaxIdleConns < 256 {
		t.Fatalf("pool per-host=%d idle=%d ok=%v", tr.MaxIdleConnsPerHost, tr.MaxIdleConns, ok)
	}
	c.SetAddressPolicy(job.AddressPolicy{})
	tr, ok = c.http.Transport.(*http.Transport)
	if !ok || tr.MaxIdleConnsPerHost < 32 || tr.MaxIdleConns < 256 {
		t.Fatal("replacing the address policy rebuilt a transport with the default pool")
	}
}

func TestClientDoesNotSendTokenToDeniedAddress(t *testing.T) {
	hit := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit++
		if r.Header.Get(HeaderAccessToken) != "" {
			t.Errorf("access token was sent")
		}
		_, _ = w.Write([]byte(`{"code":200,"msg":"ok"}`))
	}))
	t.Cleanup(srv.Close)

	c := NewClient("sekret", "/run", time.Second)
	if _, _, err := c.Run(context.Background(), "http://169.254.169.254/latest/meta-data/", "app", "", TriggerParam{}); err == nil {
		t.Fatal("metadata address was accepted")
	}
	if hit != 0 {
		t.Fatalf("metadata request was sent, hits=%d", hit)
	}

	p, err := job.ParseAddressPolicy("", true)
	if err != nil {
		t.Fatal(err)
	}
	c.SetAddressPolicy(p)
	if _, _, err := c.Run(context.Background(), srv.URL, "app", "", TriggerParam{JobID: 1}); err == nil || hit != 0 {
		t.Fatalf("loopback dialed: err=%v hits=%d", err, hit)
	}

	p.Lookup = func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("169.254.169.254")}, nil
	}
	c.SetAddressPolicy(p)
	if _, _, err := c.Run(context.Background(), "http://evil.test:9999/", "app", "/run", TriggerParam{}); err == nil || hit != 0 {
		t.Fatalf("dns rebinding dialed: err=%v hits=%d", err, hit)
	}
}
