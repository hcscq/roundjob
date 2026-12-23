package plugin

import (
	"context"

	"github.com/roundjob/roundjob/pkg/schema"
)

// TaskCapabilities declares behavioral flags and parameter-filtering keys
// used by the scheduler, schema validator, and frontend form renderer.
type TaskCapabilities struct {
	SupportsParams     bool     `json:"supportsParams"`
	SupportsDryRun     bool     `json:"supportsDryRun"`
	SupportsKill       bool     `json:"supportsKill"`
	SupportsLogStream  bool     `json:"supportsLogStream"`
	DefaultTimeoutSec  int      `json:"defaultTimeoutSec,omitempty"`
	DefaultConcurrency int      `json:"defaultConcurrency,omitempty"`
	ScopeParamKey      string   `json:"scopeParamKey,omitempty"`
	ScopeParamAliases  []string `json:"scopeParamAliases,omitempty"`
	ScopeSingleValue   bool     `json:"scopeSingleValue,omitempty"`
}

// TaskDescriptor describes a handler and its declarative parameter schema.
type TaskDescriptor struct {
	PluginID     string              `json:"pluginId"`
	ExecutorType string              `json:"executorType"`
	Handler      string              `json:"handler"`
	DisplayName  string              `json:"displayName"`
	Description  string              `json:"description,omitempty"`
	Capabilities TaskCapabilities    `json:"capabilities"`
	ParamsSchema *schema.ParamSchema `json:"paramsSchema,omitempty"`
}

// TaskCatalogProvider exposes supported task handlers and schemas as a SSOT.
type TaskCatalogProvider interface {
	TaskCatalog(ctx context.Context) ([]TaskDescriptor, error)
}
