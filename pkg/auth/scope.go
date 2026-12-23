package auth

// ResourceScope identifies the target resource evaluated by authorization checks.
// Handler strictly matches executor_handler (and optionally JobID), never mutable
// descriptive fields such as job_desc.
type ResourceScope struct {
	PluginID string `json:"pluginId"`
	AppName  string `json:"appName"`
	Handler  string `json:"handler"`
	JobID    int64  `json:"jobId,omitempty"`
}

// NumericBound restricts a numeric parameter's inclusive range.
type NumericBound struct {
	Min *float64 `json:"min,omitempty"`
	Max *float64 `json:"max,omitempty"`
}

// ParamBounds describes resource-level parameter constraints attached to a grant.
type ParamBounds struct {
	AllowedValues       map[string][]string     `json:"allowedValues,omitempty"`
	NumericLimits       map[string]NumericBound `json:"numericLimits,omitempty"`
	MaxTimeWindowDays   int                     `json:"maxTimeWindowDays,omitempty"`
	BoolConstraints     map[string]bool         `json:"boolConstraints,omitempty"`
	RequireExplicitKeys []string                `json:"requireExplicitKeys,omitempty"`
	ForbidExtraKeys     bool                    `json:"forbidExtraKeys,omitempty"`
	Impossible          bool                    `json:"-"` // Set internally when intersected constraints conflict.
}
