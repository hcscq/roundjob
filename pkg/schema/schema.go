// Package schema defines declarative task parameter schemas and JSON Schema
// export for RoundJob plugins and consoles.
package schema

// FieldType defines the supported parameter field types.
type FieldType string

const (
	FieldString     FieldType = "string"
	FieldInt        FieldType = "int"
	FieldNumber     FieldType = "number"
	FieldBool       FieldType = "bool"
	FieldDate       FieldType = "date"
	FieldDateTime   FieldType = "datetime"
	FieldMonth      FieldType = "month"
	FieldDateList   FieldType = "date_list"
	FieldDateRange  FieldType = "date_range"
	FieldEnum       FieldType = "enum"
	FieldStringList FieldType = "string_list"
	FieldEnumList   FieldType = "enum_list"
	FieldJSON       FieldType = "json"
)

// FieldSchema describes one configurable task parameter.
type FieldSchema struct {
	Key            string    `json:"key"`
	Aliases        []string  `json:"aliases,omitempty"`
	Label          string    `json:"label"`
	LabelEn        string    `json:"labelEn,omitempty"`
	Type           FieldType `json:"type"`
	Format         string    `json:"format,omitempty"`
	Required       bool      `json:"required,omitempty"`
	Min            *float64  `json:"min,omitempty"`
	Max            *float64  `json:"max,omitempty"`
	Pattern        string    `json:"pattern,omitempty"`
	Enum           []string  `json:"enum,omitempty"`
	Default        any       `json:"default,omitempty"`
	Description     string    `json:"description,omitempty"`
	Sensitive       bool      `json:"sensitive,omitempty"`
	TimeWindowRole  string    `json:"timeWindowRole,omitempty"` // "start" | "end" | "lookback_days"
	OptionsEndpoint string    `json:"optionsEndpoint,omitempty"`
	AllowCustom     bool      `json:"allowCustom,omitempty"`
}

// ParamSchema is the single source of truth for task parameter rendering and validation.
type ParamSchema struct {
	Version           string        `json:"version,omitempty"`
	AdditionalAllowed bool          `json:"additionalAllowed,omitempty"`
	Fields            []FieldSchema `json:"fields"`
}

// ToJSONSchema converts ParamSchema into a JSON Schema Draft 2020-12 object.
func (s ParamSchema) ToJSONSchema() map[string]any {
	props := make(map[string]any, len(s.Fields))
	var required []string
	for _, f := range s.Fields {
		if f.Key == "" {
			continue
		}
		props[f.Key] = fieldToJSONSchema(f)
		if f.Required {
			required = append(required, f.Key)
		}
	}
	out := map[string]any{
		"$schema":              "https://json-schema.org/draft/2020-12/schema",
		"type":                 "object",
		"properties":           props,
		"additionalProperties": s.AdditionalAllowed,
	}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

func fieldToJSONSchema(f FieldSchema) map[string]any {
	prop := map[string]any{}
	if f.Label != "" {
		prop["title"] = f.Label
	}
	if f.Description != "" {
		prop["description"] = f.Description
	}
	if f.Default != nil {
		prop["default"] = f.Default
	}
	if f.Sensitive {
		prop["writeOnly"] = true
	}
	if f.OptionsEndpoint != "" {
		prop["x-options-endpoint"] = f.OptionsEndpoint
	}
	switch f.Type {
	case FieldInt:
		prop["type"] = "integer"
		if f.Min != nil {
			prop["minimum"] = *f.Min
		}
		if f.Max != nil {
			prop["maximum"] = *f.Max
		}
	case FieldNumber:
		prop["type"] = "number"
		if f.Min != nil {
			prop["minimum"] = *f.Min
		}
		if f.Max != nil {
			prop["maximum"] = *f.Max
		}
	case FieldBool:
		prop["type"] = "boolean"
	case FieldDate:
		prop["type"] = "string"
		prop["format"] = "date"
		if f.Format != "" {
			prop["x-date-format"] = f.Format
		}
		if f.Pattern != "" {
			prop["pattern"] = f.Pattern
		}
	case FieldDateTime:
		prop["type"] = "string"
		prop["format"] = "date-time"
		if f.Format != "" {
			prop["x-date-format"] = f.Format
		}
		if f.Pattern != "" {
			prop["pattern"] = f.Pattern
		}
	case FieldMonth:
		prop["type"] = "string"
		prop["format"] = "month"
		if f.Format != "" {
			prop["x-date-format"] = f.Format
		}
		if f.Pattern != "" {
			prop["pattern"] = f.Pattern
		}
	case FieldDateList:
		prop["type"] = "array"
		items := map[string]any{"type": "string", "format": "date"}
		if f.Format != "" {
			prop["x-date-format"] = f.Format
		}
		prop["items"] = items
	case FieldDateRange:
		prop["type"] = "string"
		prop["format"] = "date-range"
		if f.Format != "" {
			prop["x-date-format"] = f.Format
		}
		if f.Pattern != "" {
			prop["pattern"] = f.Pattern
		}
	case FieldEnum:
		prop["type"] = "string"
		if len(f.Enum) > 0 {
			prop["enum"] = append([]string(nil), f.Enum...)
		}
	case FieldStringList:
		prop["type"] = "array"
		prop["items"] = map[string]any{"type": "string"}
	case FieldEnumList:
		prop["type"] = "array"
		items := map[string]any{"type": "string"}
		if len(f.Enum) > 0 {
			items["enum"] = append([]string(nil), f.Enum...)
		}
		prop["items"] = items
	case FieldJSON:
		prop["type"] = "object"
	default:
		prop["type"] = "string"
		if f.Pattern != "" {
			prop["pattern"] = f.Pattern
		}
	}
	return prop
}
