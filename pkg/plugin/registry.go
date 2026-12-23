package plugin

import (
	"fmt"
	"sort"
	"sync"
)

var (
	factoryMu sync.RWMutex
	factories = map[string]func() Plugin{}
)

// Register registers a compile-time plugin factory by ID.
// It panics on invalid IDs or duplicate registrations.
func Register(id string, factory func() Plugin) {
	if err := ValidateID(id); err != nil {
		panic(fmt.Sprintf("plugin: %v", err))
	}
	if factory == nil {
		panic(fmt.Sprintf("plugin: nil factory for %q", id))
	}
	factoryMu.Lock()
	defer factoryMu.Unlock()
	if _, exists := factories[id]; exists {
		panic(fmt.Sprintf("plugin: duplicate registration %q", id))
	}
	factories[id] = factory
}

// Registered returns the sorted list of compile-time registered plugin IDs.
func Registered() []string {
	factoryMu.RLock()
	defer factoryMu.RUnlock()
	ids := make([]string, 0, len(factories))
	for id := range factories {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// InstantiateRegistered creates fresh instances of all compile-time registered plugins
// in deterministic ID order.
func InstantiateRegistered() []Plugin {
	factoryMu.RLock()
	ids := make([]string, 0, len(factories))
	for id := range factories {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]Plugin, 0, len(ids))
	for _, id := range ids {
		out = append(out, factories[id]())
	}
	factoryMu.RUnlock()
	return out
}

// Registry holds the active plugins and shared typed services for a single App instance.
type Registry struct {
	mu       sync.RWMutex
	plugins  map[string]Plugin
	services map[string]any
}

// NewRegistry creates an empty per-App plugin registry.
func NewRegistry() *Registry {
	return &Registry{
		plugins:  map[string]Plugin{},
		services: map[string]any{},
	}
}

// Add registers a plugin and returns an error if its ID is invalid or already present.
func (r *Registry) Add(p Plugin) error {
	if p == nil {
		return fmt.Errorf("plugin cannot be nil")
	}
	id := p.ID()
	if err := ValidateID(id); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.plugins[id]; exists {
		return fmt.Errorf("duplicate plugin id %q", id)
	}
	r.plugins[id] = p
	return nil
}

// Set registers or replaces a plugin by ID.
func (r *Registry) Set(p Plugin) error {
	if p == nil {
		return fmt.Errorf("plugin cannot be nil")
	}
	id := p.ID()
	if err := ValidateID(id); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.plugins[id] = p
	return nil
}

// Get returns a registered plugin by ID.
func (r *Registry) Get(id string) (Plugin, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.plugins[id]
	return p, ok
}

// All returns all registered plugins sorted by ID.
func (r *Registry) All() []Plugin {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]string, 0, len(r.plugins))
	for id := range r.plugins {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]Plugin, 0, len(ids))
	for _, id := range ids {
		out = append(out, r.plugins[id])
	}
	return out
}

// Ordered returns all registered plugins in deterministic topological dependency order
// using Kahn's algorithm. Independent plugins are ordered alphabetically by ID.
func (r *Registry) Ordered() ([]Plugin, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	ids := make([]string, 0, len(r.plugins))
	for id := range r.plugins {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	inDegree := make(map[string]int, len(ids))
	dependents := make(map[string][]string, len(ids))
	for _, id := range ids {
		inDegree[id] = 0
	}
	for _, id := range ids {
		dp, ok := r.plugins[id].(DependencyProvider)
		if !ok {
			continue
		}
		seen := map[string]struct{}{}
		for _, dep := range dp.DependsOn() {
			if dep == id {
				return nil, fmt.Errorf("plugin dependency cycle detected: %s -> %s", id, dep)
			}
			if _, exists := r.plugins[dep]; !exists {
				return nil, fmt.Errorf("plugin %q depends on missing plugin %q", id, dep)
			}
			if _, dup := seen[dep]; dup {
				continue
			}
			seen[dep] = struct{}{}
			inDegree[id]++
			dependents[dep] = append(dependents[dep], id)
		}
	}

	var ready []string
	for _, id := range ids {
		if inDegree[id] == 0 {
			ready = append(ready, id)
		}
	}
	sort.Strings(ready)

	ordered := make([]Plugin, 0, len(ids))
	for len(ready) > 0 {
		cur := ready[0]
		ready = ready[1:]
		ordered = append(ordered, r.plugins[cur])
		for _, next := range dependents[cur] {
			inDegree[next]--
			if inDegree[next] == 0 {
				ready = append(ready, next)
			}
		}
		if len(dependents[cur]) > 0 {
			sort.Strings(ready)
		}
	}

	if len(ordered) != len(ids) {
		var stuck []string
		for _, id := range ids {
			if inDegree[id] > 0 {
				stuck = append(stuck, id)
			}
		}
		return nil, fmt.Errorf("plugin dependency cycle detected involving: %v", stuck)
	}
	return ordered, nil
}

// ProvideService registers a shared service under key.
func (r *Registry) ProvideService(key string, svc any) {
	if key == "" || svc == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.services[key] = svc
}

// Service retrieves a shared service by key.
func (r *Registry) Service(key string) (any, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.services[key]
	return v, ok
}
