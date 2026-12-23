package schema

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// JobPolicy holds runtime execution policies enforced by the scheduler.
// Only policies actively enforced in execution paths are defined here.
type JobPolicy struct {
	MaxConcurrency int `json:"maxConcurrency,omitempty"`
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
	if p.MaxConcurrency < 0 {
		return JobPolicy{}, fmt.Errorf("policyJson.maxConcurrency must be >= 0")
	}
	return p, nil
}
