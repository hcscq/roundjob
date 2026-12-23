// Package xxlplugin packages RoundJob's built-in XXL-JOB protocol adapter and
// HTTP executor as a first-party pkg/plugin implementation.
package xxlplugin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/roundjob/roundjob/internal/job"
	"github.com/roundjob/roundjob/internal/protocol/xxl"
	"github.com/roundjob/roundjob/internal/redisstate"
	"github.com/roundjob/roundjob/internal/router"
	"github.com/roundjob/roundjob/internal/store"
	"github.com/roundjob/roundjob/internal/version"
	"github.com/roundjob/roundjob/pkg/plugin"
)

const PluginID = "xxl"

func init() {
	plugin.Register(PluginID, func() plugin.Plugin {
		return New()
	})
}

// Plugin implements RoundJob's built-in XXL-JOB executor protocol support.
type Plugin struct {
	prefix  string
	state   *redisstate.State
	client  *xxl.Client
	handler *xxl.Handler
	logger  *slog.Logger
	svc     plugin.CoreServices

	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New creates a new XXL-JOB built-in plugin instance.
func New() *Plugin {
	return &Plugin{prefix: "/xxl-job-admin"}
}

func (p *Plugin) ID() string   { return PluginID }
func (p *Plugin) Name() string { return "XXL-JOB Executor" }
func (p *Plugin) Version() string {
	return version.Version
}
func (p *Plugin) Description() string {
	return "HTTP protocol adapter and executor client for XXL-JOB compatible workers."
}

// ExecutorType returns "xxl".
func (p *Plugin) ExecutorType() string { return "xxl" }

// State returns the underlying Redis state handle once started (used by core stats/testing).
func (p *Plugin) State() *redisstate.State { return p.state }

// Start initializes Redis state, XXL HTTP client/handler, and the registry gauge loop.
func (p *Plugin) Start(_ context.Context, rt plugin.Runtime) error {
	if rt.Redis == nil {
		return fmt.Errorf("xxl plugin: redis client is required")
	}
	p.logger = rt.Logger
	if p.logger == nil {
		p.logger = slog.Default()
	}
	p.svc = rt.Services
	prefix := strings.TrimRight(strings.TrimSpace(rt.Config.XXLPrefix), "/")
	if prefix == "" {
		prefix = "/xxl-job-admin"
	}
	p.prefix = prefix
	ttl := rt.Config.RegistryTTL
	if ttl <= 0 {
		ttl = 90 * time.Second
	}
	p.state = redisstate.New(rt.Redis, ttl)
	p.client = xxl.NewClient(rt.Config.AccessToken, rt.Config.TriggerPath, rt.Config.ExecutorHTTPTimeout)
	p.handler = &xxl.Handler{
		Registry: p.state,
		TTL:      ttl,
		Token:    rt.Config.AccessToken,
		Callback: &callbackAdapter{svc: rt.Services},
	}

	bgCtx, cancel := context.WithCancel(context.Background())
	p.mu.Lock()
	p.cancel = cancel
	p.wg.Add(1)
	p.mu.Unlock()

	go p.gaugeLoop(bgCtx)
	return nil
}

// Stop terminates background loops cleanly.
func (p *Plugin) Stop(ctx context.Context) error {
	p.mu.Lock()
	cancel := p.cancel
	p.cancel = nil
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	done := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *Plugin) gaugeLoop(ctx context.Context) {
	defer p.wg.Done()
	update := func() {
		if p.state == nil || p.svc == nil {
			return
		}
		n, err := p.state.CountInstances(ctx)
		if err != nil {
			if p.logger != nil {
				p.logger.Debug("registry count", "err", err)
			}
			return
		}
		p.svc.SetRegistryInstanceCount(n)
	}
	update()
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			update()
		}
	}
}

// RegisterRoutes mounts /api/registry, /api/registryRemove, and /api/callback
// under the configured XXLPrefix with XXL-JOB access token checking.
func (p *Plugin) RegisterRoutes(reg plugin.RouteRegistrar) {
	reg.CustomRoot(p.prefix, plugin.RootMountOptions{RequireAuth: false}, func(r chi.Router) {
		r.Use(p.handler.CheckToken)
		p.handler.Mount(r)
	})
}

// ResolveTargets resolves manual HTTP URLs or live auto-registered instances from Redis.
func (p *Plugin) ResolveTargets(ctx context.Context, req plugin.TargetRequest) ([]plugin.TargetInstance, error) {
	if req.AddressType == job.AddressManual {
		addrs := router.SortAddresses(job.ManualAddresses(req.ManualList))
		out := make([]plugin.TargetInstance, 0, len(addrs))
		for _, addr := range addrs {
			out = append(out, plugin.TargetInstance{
				Address:    addr,
				TTLSeconds: -1,
				Static:     true,
			})
		}
		return out, nil
	}
	if p.state == nil {
		return nil, fmt.Errorf("xxl plugin not started")
	}
	list, err := p.state.List(ctx, req.AppName)
	if err != nil {
		return nil, err
	}
	out := make([]plugin.TargetInstance, 0, len(list))
	for _, inst := range list {
		out = append(out, plugin.TargetInstance{
			Address:    inst.Address,
			TTLSeconds: inst.TTLSeconds,
			LastUnix:   inst.LastUnix,
			Static:     inst.Static,
		})
	}
	return out, nil
}

// Beat checks executor health for FAILOVER routing.
func (p *Plugin) Beat(ctx context.Context, target string) error {
	return p.client.Beat(ctx, target)
}

// Dispatch invokes the XXL-JOB executor /run (or configured TriggerPath) endpoint.
func (p *Plugin) Dispatch(ctx context.Context, req plugin.DispatchRequest) (plugin.DispatchResult, error) {
	code, msg, err := p.client.Run(ctx, req.Target, xxl.TriggerParam{
		JobID:                 req.JobID,
		ExecutorHandler:       req.Handler,
		ExecutorParams:        req.Params,
		ExecutorBlockStrategy: req.BlockStrategy,
		ExecutorTimeout:       req.TimeoutSeconds,
		LogID:                 req.LogID,
		LogDateTime:           req.TriggerTimeMs,
		GlueType:              req.GlueType,
		GlueSource:            "",
		GlueUpdatetime:        req.GlueUpdateMs,
		BroadcastIndex:        0,
		BroadcastTotal:        1,
	})
	return plugin.DispatchResult{Code: code, Message: msg}, err
}

// Kill forwards /kill to the executor instance.
func (p *Plugin) Kill(ctx context.Context, req plugin.KillRequest) (plugin.KillResult, error) {
	code, msg, err := p.client.Kill(ctx, req.Target, req.JobID)
	return plugin.KillResult{Code: code, Message: msg}, err
}

// FetchLog retrieves rolling logs from the executor instance.
func (p *Plugin) FetchLog(ctx context.Context, req plugin.LogRequest) (plugin.LogChunk, error) {
	res, err := p.client.FetchLog(ctx, req.Target, xxl.LogParam{
		LogDateTim:  req.TriggerTimeMs,
		LogID:       req.LogID,
		FromLineNum: req.FromLineNum,
	})
	if err != nil {
		return plugin.LogChunk{}, err
	}
	return plugin.LogChunk{
		FromLineNum: res.FromLineNum,
		ToLineNum:   res.ToLineNum,
		LogContent:  res.LogContent,
		IsEnd:       res.IsEnd,
	}, nil
}

// UIManifest declares the "Executor jobs" top-level console menu group.
func (p *Plugin) UIManifest() plugin.UIManifest {
	return plugin.UIManifest{
		PluginID:    PluginID,
		Name:        p.Name(),
		Version:     p.Version(),
		Description: p.Description(),
		Menus: []plugin.UIMenuItem{
			{Key: "apps", Label: "执行器", LabelEn: "Executors", Icon: "ClusterOutlined", Path: "/apps", Group: "执行器任务", Order: 10, RequiredPerm: "job:read"},
			{Key: "jobs", Label: "任务", LabelEn: "Jobs", Icon: "ScheduleOutlined", Path: "/jobs", Group: "执行器任务", Order: 20, RequiredPerm: "job:read"},
			{Key: "logs", Label: "调度日志", LabelEn: "Dispatch logs", Icon: "FileTextOutlined", Path: "/logs", Group: "执行器任务", Order: 30, RequiredPerm: "job:read"},
		},
	}
}

type callbackAdapter struct {
	svc plugin.CoreServices
}

func (a *callbackAdapter) OnCallback(ctx context.Context, items []xxl.HandleCallback) error {
	var missing []string
	now := time.Now().UTC()
	for _, it := range items {
		err := a.svc.ReportExecutionResult(ctx, plugin.ExecutionResult{
			LogID:      it.LogID,
			HandleCode: it.HandleCode,
			HandleMsg:  it.HandleMsg,
			FinishedAt: now,
		})
		if errors.Is(err, store.ErrNotFound) {
			missing = append(missing, fmt.Sprintf("%d", it.LogID))
			continue
		}
		if err != nil {
			return err
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("log item not found: %s", strings.Join(missing, ","))
	}
	return nil
}
