package plugin_test

import (
	"context"
	"testing"

	"github.com/roundjob/roundjob/pkg/plugin"
)

type stubPlugin struct {
	id string
}

func (s stubPlugin) ID() string          { return s.id }
func (s stubPlugin) Name() string        { return s.id }
func (s stubPlugin) Version() string     { return "0.1.0" }
func (s stubPlugin) Description() string { return "stub" }

type stubExec struct {
	typ string
}

func (e stubExec) ExecutorType() string { return e.typ }
func (e stubExec) ResolveTargets(context.Context, plugin.TargetRequest) ([]plugin.TargetInstance, error) {
	return nil, nil
}
func (e stubExec) Beat(context.Context, string) error { return nil }
func (e stubExec) Dispatch(context.Context, plugin.DispatchRequest) (plugin.DispatchResult, error) {
	return plugin.DispatchResult{Code: 200}, nil
}
func (e stubExec) Kill(context.Context, plugin.KillRequest) (plugin.KillResult, error) {
	return plugin.KillResult{Code: 200}, nil
}
func (e stubExec) FetchLog(context.Context, plugin.LogRequest) (plugin.LogChunk, error) {
	return plugin.LogChunk{IsEnd: true}, nil
}

func TestRegistryAndRuntimeLookup(t *testing.T) {
	if err := plugin.ValidateID("BadID"); err == nil {
		t.Fatal("expected uppercase id rejection")
	}
	if err := plugin.ValidateID("ws-agent_1"); err != nil {
		t.Fatalf("unexpected id error: %v", err)
	}

	reg := plugin.NewRegistry()
	if err := reg.Add(stubPlugin{id: "beta"}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Add(stubPlugin{id: "alpha"}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Add(stubPlugin{id: "alpha"}); err == nil {
		t.Fatal("expected duplicate plugin error")
	}
	if err := reg.Set(stubPlugin{id: "alpha"}); err != nil {
		t.Fatalf("Set should allow override: %v", err)
	}

	all := reg.All()
	if len(all) != 2 || all[0].ID() != "alpha" || all[1].ID() != "beta" {
		t.Fatalf("unexpected ordering: %+v", all)
	}

	rt := (plugin.Runtime{}).AttachRegistry(reg)
	rt.ProvideService("demo.svc", "hello")

	if got, ok := plugin.LookupPlugin[stubPlugin](rt, "alpha"); !ok || got.ID() != "alpha" {
		t.Fatalf("LookupPlugin failed: %+v %v", got, ok)
	}
	if svc, ok := plugin.LookupService[string](rt, "demo.svc"); !ok || svc != "hello" {
		t.Fatalf("LookupService failed: %q %v", svc, ok)
	}

	execReg := plugin.NewExecutorRegistry()
	if err := execReg.Register("alpha", stubExec{typ: "custom"}); err != nil {
		t.Fatal(err)
	}
	if err := execReg.Register("beta", stubExec{typ: "custom"}); err == nil {
		t.Fatal("expected duplicate executor error")
	}
	if ep, ok := execReg.Get("custom"); !ok || ep.ExecutorType() != "custom" {
		t.Fatalf("Get failed: %v", ok)
	}
	info := execReg.List()
	if len(info) != 1 || info[0].PluginID != "alpha" || info[0].SupportsLogStream {
		t.Fatalf("unexpected ExecutorInfo: %+v", info)
	}
}

type depPlugin struct {
	stubPlugin
	deps []string
}

func (d depPlugin) DependsOn() []string { return d.deps }

func TestRegistryOrderedTopology(t *testing.T) {
	reg := plugin.NewRegistry()
	_ = reg.Add(depPlugin{stubPlugin: stubPlugin{id: "alpha"}, deps: []string{"zeta"}})
	_ = reg.Add(stubPlugin{id: "beta"})
	_ = reg.Add(stubPlugin{id: "zeta"})

	ordered, err := reg.Ordered()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ordered) != 3 || ordered[0].ID() != "beta" || ordered[1].ID() != "zeta" || ordered[2].ID() != "alpha" {
		t.Fatalf("unexpected topological order: %v, %v, %v", ordered[0].ID(), ordered[1].ID(), ordered[2].ID())
	}

	missingReg := plugin.NewRegistry()
	_ = missingReg.Add(depPlugin{stubPlugin: stubPlugin{id: "alpha"}, deps: []string{"missing"}})
	if _, err := missingReg.Ordered(); err == nil {
		t.Fatal("expected error on missing dependency")
	}

	cycleReg := plugin.NewRegistry()
	_ = cycleReg.Add(depPlugin{stubPlugin: stubPlugin{id: "a"}, deps: []string{"b"}})
	_ = cycleReg.Add(depPlugin{stubPlugin: stubPlugin{id: "b"}, deps: []string{"a"}})
	if _, err := cycleReg.Ordered(); err == nil {
		t.Fatal("expected error on dependency cycle")
	}
}
