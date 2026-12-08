package cronjob

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/roundjob/roundjob/internal/store"
	"github.com/roundjob/roundjob/internal/version"
)

// Policy is the process trust boundary for cluster connections.
// KubeconfigDir is the only directory a kubeconfig file may live in.
// AllowInCluster is ROUNDJOB_K8S_IN_CLUSTER. The console cannot turn
// in-cluster mode on when the process was not started that way.
type Policy struct {
	KubeconfigDir  string
	AllowInCluster bool
}

// RealFactory loads a client from an in-cluster service account or a kubeconfig file.
// It refuses paths outside Policy.KubeconfigDir. Symlinks are resolved on both the
// file and the directory before that check, so an Alpine /var/run -> /run mount
// still counts as inside the directory, and the resolved file is what client-go
// opens. apiServer is never a server override: a stored value must match the
// server already written in the kubeconfig.
func RealFactory(p Policy) Factory {
	return func(c store.Cluster) (kubernetes.Interface, error) {
		cfg, err := LoadConfig(p, c)
		if err != nil {
			return nil, err
		}
		cfg.UserAgent = "roundjob/" + version.Version
		cfg.Timeout = 20 * time.Second
		return kubernetes.NewForConfig(cfg)
	}
}

// ValidateConnection checks fields the console is allowed to store.
// An empty apiServer skips the kubeconfig server comparison so a file that
// is mounted later can still be saved. A non-empty apiServer is checked by
// CheckAPIServer, which has to read the file.
func ValidateConnection(p Policy, c store.Cluster) error {
	if c.InCluster && !p.AllowInCluster {
		return invalidf("in-cluster connections are disabled; set ROUNDJOB_K8S_IN_CLUSTER=true on the process")
	}
	path := strings.TrimSpace(c.KubeconfigPath)
	if c.InCluster && path == "" {
		return nil
	}
	if path == "" {
		return invalidf("set kubeconfigPath or inCluster")
	}
	return KubeconfigAllowed(p.KubeconfigDir, path)
}

// CheckAPIServer loads the kubeconfig without applying apiServer and rejects
// a mismatch. Client errors are rewritten so the HTTP response has no path.
func CheckAPIServer(p Policy, c store.Cluster) error {
	if strings.TrimSpace(c.APIServer) == "" || c.InCluster {
		return nil
	}
	_, err := LoadConfig(p, c)
	if err == nil {
		return nil
	}
	var input *InputError
	if errors.As(err, &input) {
		return err
	}
	return invalidf("kubeconfig could not be loaded")
}

// LoadConfig builds a REST config. apiServer is never a master URL override.
func LoadConfig(p Policy, c store.Cluster) (*rest.Config, error) {
	if err := ValidateConnection(p, c); err != nil {
		return nil, err
	}
	if c.InCluster {
		cfg, err := rest.InClusterConfig()
		if err != nil {
			return nil, invalidf("in-cluster configuration is unavailable")
		}
		return cfg, nil
	}
	path := filepath.Clean(strings.TrimSpace(c.KubeconfigPath))
	openPath, err := kubeconfigOpenPath(p.KubeconfigDir, path)
	if err != nil {
		return nil, err
	}
	cfg, err := clientcmd.BuildConfigFromFlags("", openPath)
	if err != nil {
		return nil, err
	}
	if api := strings.TrimSpace(c.APIServer); api != "" && !sameServer(cfg.Host, api) {
		return nil, invalidf("apiServer does not match the server in the kubeconfig")
	}
	return cfg, nil
}

// kubeconfigOpenPath is the file client-go should read.
// EvalSymlinks turns /var/run into /run and a Secret mount into its data file.
// The directory is resolved the same way before the containment check, then the
// resolved file path is returned. A missing file keeps the original path; the
// lexical check has already run.
func kubeconfigOpenPath(dir, path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path, nil
	}
	resolvedDir, dirErr := filepath.EvalSymlinks(dir)
	if dirErr != nil {
		resolvedDir = filepath.Clean(dir)
	}
	if err := KubeconfigAllowed(resolvedDir, resolved); err != nil {
		return "", invalidf("kubeconfig path escapes ROUNDJOB_K8S_KUBECONFIG_DIR")
	}
	return resolved, nil
}

// KubeconfigAllowed reports whether path is a file inside dir.
// Both must be absolute. Clean and Rel reject ".." and a sibling prefix
// such as /allowed-evil matching /allowed.
func KubeconfigAllowed(dir, path string) error {
	dir = filepath.Clean(strings.TrimSpace(dir))
	path = filepath.Clean(strings.TrimSpace(path))
	if dir == "" || !filepath.IsAbs(dir) || !filepath.IsAbs(path) {
		return invalidf("kubeconfigPath must be an absolute path inside ROUNDJOB_K8S_KUBECONFIG_DIR")
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return invalidf("kubeconfigPath must be an absolute path inside ROUNDJOB_K8S_KUBECONFIG_DIR")
	}
	return nil
}

func sameServer(have, want string) bool {
	left, err1 := url.Parse(strings.TrimSpace(have))
	right, err2 := url.Parse(strings.TrimSpace(want))
	if err1 != nil || err2 != nil || left.Host == "" || right.Host == "" || left.Scheme == "" || right.Scheme == "" {
		return false
	}
	return strings.EqualFold(left.Scheme, right.Scheme) && strings.EqualFold(left.Host, right.Host)
}
