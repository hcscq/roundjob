package customplugin

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/roundjob/roundjob/pkg/plugin"
	"github.com/roundjob/roundjob/pkg/schema"
	"github.com/roundjob/roundjob/plugins/wsagent"
)

const PluginID = "custom-diag"

// Plugin demonstrates composing a third-party plugin with built-in wsagent.Service
// and contributing both API routes and a console React page without forking RoundJob.
type Plugin struct {
	wsSvc wsagent.Service
}

func New() *Plugin { return &Plugin{} }

func (p *Plugin) ID() string          { return PluginID }
func (p *Plugin) Name() string        { return "Custom Diagnostics" }
func (p *Plugin) Version() string     { return "0.1.0" }
func (p *Plugin) Description() string { return "Example custom plugin inspecting live agent nodes." }

// DependsOn ensures wsagent starts first so Service lookup succeeds cleanly.
func (p *Plugin) DependsOn() []string { return []string{wsagent.PluginID} }

func (p *Plugin) Migrations() []plugin.Migration {
	return []plugin.Migration{
		{
			Version: "001_init",
			SQL: `CREATE TABLE IF NOT EXISTS p_custom_diag_notes (
				id BIGSERIAL PRIMARY KEY,
				note TEXT NOT NULL DEFAULT '',
				created_at TIMESTAMPTZ NOT NULL DEFAULT now()
			);`,
		},
	}
}

func (p *Plugin) Start(_ context.Context, rt plugin.Runtime) error {
	if svc, ok := plugin.LookupService[wsagent.Service](rt, wsagent.ServiceKey); ok {
		p.wsSvc = svc
	}
	return nil
}

func (p *Plugin) Stop(context.Context) error { return nil }

func (p *Plugin) RegisterRoutes(reg plugin.RouteRegistrar) {
	reg.Authenticated(func(r chi.Router) {
		r.With(reg.RequirePerm("job:read")).Get("/summary", func(w http.ResponseWriter, r *http.Request) {
			var nodes []wsagent.NodeInfo
			if p.wsSvc != nil {
				nodes, _ = p.wsSvc.ListNodes(r.Context(), "")
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"plugin":           PluginID,
				"wsagentConnected": p.wsSvc != nil,
				"liveAgentCount":   len(nodes),
				"nodes":            nodes,
			})
		})
	})
}

func (p *Plugin) TaskCatalog(_ context.Context) ([]plugin.TaskDescriptor, error) {
	return []plugin.TaskDescriptor{
		{
			PluginID:     PluginID,
			ExecutorType: wsagent.PluginID,
			Handler:      "diag.health",
			DisplayName:  "Diagnostics Health Check",
			Capabilities: plugin.TaskCapabilities{
				SupportsParams: true,
				SupportsDryRun: true,
			},
			ParamsSchema: &schema.ParamSchema{
				Version: "1",
				Fields: []schema.FieldSchema{
					{Key: "targetNode", Label: "Target Node", Type: schema.FieldString},
				},
			},
		},
	}, nil
}

func (p *Plugin) UIManifest() plugin.UIManifest {
	return plugin.UIManifest{
		PluginID:    PluginID,
		Name:        p.Name(),
		Version:     p.Version(),
		Description: p.Description(),
		Menus: []plugin.UIMenuItem{
			{
				Key:          "custom-diag",
				Label:        "Custom Diagnostics",
				LabelEn:      "Custom Diagnostics",
				Icon:         "DashboardOutlined",
				Path:         "/plugins/custom-diag",
				Group:        "扩展插件",
				Order:        10,
				RequiredPerm: "job:read",
			},
		},
		Routes: []plugin.UIRouteMeta{
			{
				Path:        "/plugins/custom-diag",
				ComponentID: "custom.diag",
				Title:       "Custom Diagnostics",
			},
		},
	}
}
