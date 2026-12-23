package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	customauth "example.com/custom-distro/auth"
	customplugin "example.com/custom-distro/plugin"
	customweb "example.com/custom-distro/web"

	"github.com/roundjob/roundjob/pkg/app"
	_ "github.com/roundjob/roundjob/plugins/k8s"
	_ "github.com/roundjob/roundjob/plugins/wsagent"
	_ "github.com/roundjob/roundjob/plugins/xxl"
)

func TestCustomDistroSingleBinaryAssembly(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	cfg := app.Config{
		Env:            "development",
		HTTPAddr:       ":0",
		AccessToken:    "custom-tok",
		Timezone:       "UTC",
		AuthProvider:   customauth.ProviderID,
		WSAgentEnabled: true,
		InstanceID:     "custom-distro-test",
		SessionTTL:     time.Hour,
	}

	plug := customplugin.New()
	a, err := app.New(
		context.Background(),
		app.WithConfig(cfg),
		app.WithInMemoryStore(),
		app.WithRedisClient(rdb),
		app.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
		app.WithPlugin(plug),
		app.WithAuthProvider(customauth.New()),
		app.WithWebFS(customweb.FS),
	)
	if err != nil {
		t.Fatalf("app.New custom distro: %v", err)
	}
	defer a.Close(context.Background())

	if gotPlug, ok := a.Plugins().Get(customplugin.PluginID); !ok || gotPlug == nil {
		t.Fatal("expected custom-diag plugin registered on App")
	}
	if len(plug.Migrations()) == 0 {
		t.Fatal("expected custom-diag Migrations() to declare schema DDL")
	}

	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)

	// 1. Custom AuthProvider authenticates /api/me & /api/plugins/manifest.
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/me", nil)
	req.Header.Set("X-Demo-User", "demo-admin")
	req.Header.Set("X-Demo-Role", "ADMIN")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rawMe, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !bytes.Contains(rawMe, []byte(`"header-demo"`)) {
		t.Fatalf("expected 200 from custom AuthProvider, got %d %s", res.StatusCode, rawMe)
	}

	mfReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/plugins/manifest", nil)
	mfReq.Header.Set("X-Demo-User", "demo-admin")
	mfReq.Header.Set("X-Demo-Role", "ADMIN")
	mfRes, err := http.DefaultClient.Do(mfReq)
	if err != nil {
		t.Fatal(err)
	}
	rawMF, _ := io.ReadAll(mfRes.Body)
	mfRes.Body.Close()
	if mfRes.StatusCode != http.StatusOK || !bytes.Contains(rawMF, []byte(`"custom-diag"`)) || !bytes.Contains(rawMF, []byte(`"wsagent"`)) {
		t.Fatalf("manifest missing custom-diag or wsagent: %d %s", mfRes.StatusCode, rawMF)
	}

	// 2. Custom plugin summary confirms DependsOn(wsagent) Service lookup.
	sumReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/plugins/custom-diag/summary", nil)
	sumReq.Header.Set("X-Demo-User", "demo-admin")
	sumReq.Header.Set("X-Demo-Role", "ADMIN")
	sumRes, err := http.DefaultClient.Do(sumReq)
	if err != nil {
		t.Fatal(err)
	}
	rawSum, _ := io.ReadAll(sumRes.Body)
	sumRes.Body.Close()
	var sumBody struct {
		Plugin           string `json:"plugin"`
		WSAgentConnected bool   `json:"wsagentConnected"`
	}
	if sumRes.StatusCode != http.StatusOK || json.Unmarshal(rawSum, &sumBody) != nil || !sumBody.WSAgentConnected || sumBody.Plugin != "custom-diag" {
		t.Fatalf("unexpected custom-diag summary: %d %s", sumRes.StatusCode, rawSum)
	}

	// 3. Embedded custom frontend bundle contains the custom extension page & branding.
	idxRes, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	idxBody, _ := io.ReadAll(idxRes.Body)
	idxRes.Body.Close()
	if idxRes.StatusCode != http.StatusOK || !bytes.Contains(idxBody, []byte("Custom RoundJob Distro")) {
		t.Fatalf("expected custom web index.html title, got %d %s", idxRes.StatusCode, idxBody)
	}

	var jsContent strings.Builder
	_ = fs.WalkDir(customweb.FS, ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(p, ".js") {
			return walkErr
		}
		b, _ := customweb.FS.ReadFile(p)
		jsContent.Write(b)
		return nil
	})
	if !strings.Contains(jsContent.String(), "Custom Diagnostics") {
		t.Fatal("expected custom extension React page in embedded custom web dist")
	}
}
