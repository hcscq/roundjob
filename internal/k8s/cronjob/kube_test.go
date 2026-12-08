package cronjob

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/roundjob/roundjob/internal/store"
)

func TestKubeconfigPathMustStayInDirectory(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "kube")
	sibling := filepath.Join(root, "kube-evil")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(sibling, 0o755); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(dir, "config")
	if err := os.WriteFile(inside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(sibling, "config")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := KubeconfigAllowed(dir, inside); err != nil {
		t.Fatal(err)
	}
	dotted := filepath.Join(dir, ".", "config")
	if err := KubeconfigAllowed(dir, dotted); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		outside,
		filepath.Join(dir, "..", "kube-evil", "config"),
		filepath.Join(dir, "..", "..", "etc", "passwd"),
		"relative/config",
		dir,
	} {
		if err := KubeconfigAllowed(dir, path); err == nil {
			t.Fatalf("accepted %s", path)
		}
	}
	if err := KubeconfigAllowed("", inside); err == nil {
		t.Fatal("empty directory")
	}

	t.Run("symlink escape", func(t *testing.T) {
		link := filepath.Join(dir, "link")
		if err := os.Symlink(outside, link); err != nil {
			if runtime.GOOS == "windows" {
				t.Skip(err.Error())
			}
			t.Fatal(err)
		}
		p := Policy{KubeconfigDir: dir}
		_, err := LoadConfig(p, store.Cluster{Name: "dev", KubeconfigPath: link})
		if err == nil || !strings.Contains(err.Error(), "escapes") {
			t.Fatalf("symlink: %v", err)
		}
	})
}

func TestLoadConfigAllowsSymlinkedDirectory(t *testing.T) {
	real := t.TempDir()
	path := filepath.Join(real, "kube.config")
	if err := os.WriteFile(path, kubeconfigBody, 0o600); err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	link := filepath.Join(parent, "var-run")
	if err := os.Symlink(real, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip(err.Error())
		}
		t.Fatal(err)
	}
	via := filepath.Join(link, "kube.config")
	cfg, err := LoadConfig(Policy{KubeconfigDir: link}, store.Cluster{Name: "dev", KubeconfigPath: via})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "https://legitimate.example:6443" || cfg.BearerToken != "secret-token" {
		t.Fatalf("host %s token set %v", cfg.Host, cfg.BearerToken != "")
	}
}

var kubeconfigBody = []byte(`apiVersion: v1
kind: Config
clusters:
- name: c
  cluster:
    server: https://legitimate.example:6443
    insecure-skip-tls-verify: true
users:
- name: u
  user:
    token: secret-token
contexts:
- name: c
  context:
    cluster: c
    user: u
current-context: c
`)

func TestLoadConfigDoesNotRetargetKubeconfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "kube.config")
	if err := os.WriteFile(path, kubeconfigBody, 0o600); err != nil {
		t.Fatal(err)
	}
	p := Policy{KubeconfigDir: dir}
	cfg, err := LoadConfig(p, store.Cluster{Name: "dev", KubeconfigPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "https://legitimate.example:6443" {
		t.Fatalf("host %s", cfg.Host)
	}
	if cfg.BearerToken != "secret-token" {
		t.Fatal("expected the kubeconfig token to load")
	}
	_, err = LoadConfig(p, store.Cluster{
		Name: "dev", KubeconfigPath: path, APIServer: "https://evil.example",
	})
	if err == nil || strings.Contains(err.Error(), "legitimate") || strings.Contains(err.Error(), "secret-token") || strings.Contains(err.Error(), path) {
		t.Fatalf("retarget error leaked or was accepted: %v", err)
	}
	if err := CheckAPIServer(p, store.Cluster{
		Name: "dev", KubeconfigPath: path, APIServer: "https://evil.example",
	}); err == nil {
		t.Fatal("CheckAPIServer accepted a retarget")
	}
	matching := store.Cluster{Name: "dev", KubeconfigPath: path, APIServer: "https://legitimate.example:6443"}
	if err := CheckAPIServer(p, matching); err != nil {
		t.Fatal(err)
	}
}

func TestInClusterRequiresProcessFlag(t *testing.T) {
	err := ValidateConnection(Policy{}, store.Cluster{Name: "dev", InCluster: true})
	if err == nil {
		t.Fatal("in-cluster was accepted without the process flag")
	}
	if err := ValidateConnection(Policy{AllowInCluster: true}, store.Cluster{Name: "dev", InCluster: true}); err != nil {
		t.Fatal(err)
	}
}
