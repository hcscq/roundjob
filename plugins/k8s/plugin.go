// Package k8splugin packages RoundJob's Kubernetes CronJob control plane
// as a first-party pkg/plugin implementation.
package k8splugin

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/go-chi/chi/v5"

	"github.com/roundjob/roundjob/internal/k8s/cronjob"
	"github.com/roundjob/roundjob/internal/store"
	"github.com/roundjob/roundjob/internal/version"
	"github.com/roundjob/roundjob/pkg/plugin"
)

const PluginID = "k8s"

func init() {
	plugin.Register(PluginID, func() plugin.Plugin {
		return New()
	})
}

// Option configures the Kubernetes CronJob plugin (e.g. injecting a fake clientset factory in tests).
type Option func(*Plugin)

// WithClientFactory overrides the Kubernetes client factory.
func WithClientFactory(f cronjob.Factory) Option {
	return func(p *Plugin) {
		p.factory = f
	}
}

// Plugin implements Kubernetes CronJob management endpoints and menus.
type Plugin struct {
	repo    store.Repository
	svc     *cronjob.Service
	factory cronjob.Factory
	enabled bool
	logger  *slog.Logger
}

// New creates a new Kubernetes CronJob plugin instance.
func New(opts ...Option) *Plugin {
	p := &Plugin{}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	return p
}

func (p *Plugin) ID() string      { return PluginID }
func (p *Plugin) Name() string    { return "Kubernetes CronJob" }
func (p *Plugin) Version() string { return version.Version }
func (p *Plugin) Description() string {
	return "Manage Kubernetes batch/v1 CronJobs across configured clusters."
}

// Start resolves the repository service, upserts the default cluster reference if configured,
// and initializes the CronJob service when enabled.
func (p *Plugin) Start(ctx context.Context, rt plugin.Runtime) error {
	repo, ok := plugin.LookupService[store.Repository](rt, store.ServiceKeyRepo)
	if !ok || repo == nil {
		return fmt.Errorf("k8s plugin: store repository service is required")
	}
	p.repo = repo
	p.logger = rt.Logger
	if p.logger == nil {
		p.logger = slog.Default()
	}
	p.enabled = rt.Config.K8sEnabled
	if !p.enabled {
		p.svc = nil
		return nil
	}
	if rt.Config.K8sKubeconfig != "" || rt.Config.K8sInCluster {
		if _, err := repo.UpsertClusterByName(ctx, store.Cluster{
			Name:               rt.Config.K8sDefaultCluster,
			KubeconfigPath:     rt.Config.K8sKubeconfig,
			InCluster:          rt.Config.K8sInCluster,
			NamespaceAllowlist: rt.Config.K8sNamespaceAllowlist,
		}); err != nil {
			return fmt.Errorf("k8s plugin default cluster: %w", err)
		}
	}
	factory := p.factory
	if factory == nil {
		factory = cronjob.RealFactory
	}
	p.svc = cronjob.New(repo, factory)
	return nil
}

// Stop releases plugin resources.
func (p *Plugin) Stop(context.Context) error { return nil }

// RegisterRoutes mounts the authenticated /k8s management plane endpoints.
func (p *Plugin) RegisterRoutes(reg plugin.RouteRegistrar) {
	reg.CustomRoot("/k8s", plugin.RootMountOptions{RequireAuth: true}, func(r chi.Router) {
		r.With(reg.RequirePerm("k8s:read")).Get("/clusters", p.listClusters)
		r.With(reg.RequirePerm("k8s:read")).Get("/clusters/{name}", p.getCluster)
		r.With(reg.RequirePerm("k8s:write")).Post("/clusters", p.createCluster)
		r.With(reg.RequirePerm("k8s:write")).Put("/clusters/{name}", p.updateCluster)
		r.With(reg.RequirePerm("k8s:write")).Delete("/clusters/{name}", p.deleteCluster)

		r.With(reg.RequirePerm("k8s:read")).Get("/cronjobs", p.listCronJobs)
		r.With(reg.RequirePerm("k8s:read")).Get("/cronjobs/{cluster}/{namespace}/{name}", p.getCronJob)
		r.With(reg.RequirePerm("k8s:write")).Put("/cronjobs/{cluster}/{namespace}/{name}", p.updateCronJob)
		r.With(reg.RequirePerm("k8s:write")).Post("/cronjobs/{cluster}/{namespace}/{name}/suspend", p.suspendCronJob(true))
		r.With(reg.RequirePerm("k8s:write")).Post("/cronjobs/{cluster}/{namespace}/{name}/resume", p.suspendCronJob(false))
		r.With(reg.RequirePerm("k8s:write")).Post("/cronjobs/{cluster}/{namespace}/{name}/trigger", p.triggerCronJob)
	})
}

// UIManifest declares the "Cluster CronJob" top-level console menu group.
func (p *Plugin) UIManifest() plugin.UIManifest {
	return plugin.UIManifest{
		PluginID:    PluginID,
		Name:        p.Name(),
		Version:     p.Version(),
		Description: p.Description(),
		Menus: []plugin.UIMenuItem{
			{Key: "k8s-clusters", Label: "集群连接", LabelEn: "Connections", Icon: "ApiOutlined", Path: "/clusters", Group: "集群 CronJob", Order: 10, RequiredPerm: "k8s:read"},
			{Key: "k8s-cronjobs", Label: "CronJob", LabelEn: "CronJobs", Icon: "DeploymentUnitOutlined", Path: "/cronjobs", Group: "集群 CronJob", Order: 20, RequiredPerm: "k8s:read"},
		},
	}
}
