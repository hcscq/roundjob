package schema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// JobPolicy holds runtime execution policies enforced by the scheduler and executor plugins.
// Only documented scheduling/routing fields are accepted; unknown top-level keys are rejected.
type JobPolicy struct {
	MaxConcurrency   int            `json:"maxConcurrency,omitempty"`
	PinnedNodeID     string         `json:"pinnedNodeId,omitempty"`
	RequiredNodeTags []string       `json:"requiredNodeTags,omitempty"`
	PluginPolicy     map[string]any `json:"pluginPolicy,omitempty"`
}

// ParseJobPolicy parses and validates a job's policy_json payload.
// Unknown fields are rejected so callers never rely on unenforced policy knobs.
func ParseJobPolicy(raw []byte) (JobPolicy, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		return JobPolicy{}, nil
	}
	var p JobPolicy
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return JobPolicy{}, fmt.Errorf("invalid policyJson: %w", err)
	}
	p.PinnedNodeID = strings.TrimSpace(p.PinnedNodeID)
	if p.MaxConcurrency < 0 {
		return JobPolicy{}, fmt.Errorf("policyJson.maxConcurrency must be >= 0")
	}
	return p, nil
}
