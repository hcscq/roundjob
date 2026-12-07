package cronjob

import (
	"fmt"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/roundjob/roundjob/internal/store"
	"github.com/roundjob/roundjob/internal/version"
)

// RealFactory loads a client from an in-cluster service account or a kubeconfig file.
// It refuses to invent credentials from database fields.
func RealFactory(c store.Cluster) (kubernetes.Interface, error) {
	var (
		cfg *rest.Config
		err error
	)
	switch {
	case c.InCluster:
		cfg, err = rest.InClusterConfig()
	case c.KubeconfigPath != "":
		cfg, err = clientcmd.BuildConfigFromFlags(c.APIServer, c.KubeconfigPath)
	default:
		return nil, fmt.Errorf("cluster %q has no kubeconfig file and is not marked in-cluster", c.Name)
	}
	if err != nil {
		return nil, err
	}
	cfg.UserAgent = "roundjob/" + version.Version
	cfg.Timeout = 20 * time.Second
	return kubernetes.NewForConfig(cfg)
}
