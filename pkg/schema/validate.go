package schema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/roundjob/roundjob/pkg/auth"
)

var dateRegexp = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// ValidationOptions conveys target task capabilities and scope-filtering keys.
type ValidationOptions struct {
	SupportsParams    bool
	SupportsDryRun    bool
	ScopeParamKey     string
	ScopeParamAliases []string
	ScopeSingleValue  bool
}

// ParseParamSchema parses and validates a ParamSchema JSON document.
func ParseParamSchema(raw []byte) (ParamSchema, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		return ParamSchema{}, nil
	}
	var s ParamSchema
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return ParamSchema{}, fmt.Errorf("invalid paramsSchema: %w", err)
	}
	seen := map[string]struct{}{}
	for _, f := range s.Fields {
		if strings.TrimSpace(f.Key) == "" {
			return ParamSchema{}, fmt.Errorf("paramsSchema field key cannot be empty")
		}
		if _, dup := seen[f.Key]; dup {
			return ParamSchema{}, fmt.Errorf("duplicate paramsSchema field key %q", f.Key)
		}
		seen[f.Key] = struct{}{}
		if f.Min != nil && f.Max != nil && *f.Min > *f.Max {
			return ParamSchema{}, fmt.Errorf("field %q: min cannot exceed max", f.Key)
		}
		if f.Pattern != "" {
			if _, err := regexp.Compile(f.Pattern); err != nil {
				return ParamSchema{}, fmt.Errorf("field %q invalid pattern: %w", f.Key, err)
			}
		}
		if f.OptionsEndpoint != "" {
			if err := validateOptionsEndpoint(f.OptionsEndpoint); err != nil {
				return ParamSchema{}, fmt.Errorf("field %q invalid optionsEndpoint: %w", f.Key, err)
			}
		}
	}
	return s, nil
}

func validateOptionsEndpoint(ep string) error {
	if ep == "" {
		return nil
	}
	if strings.TrimSpace(ep) != ep {
		return fmt.Errorf("cannot contain leading or trailing whitespace")
	}
	for _, r := range ep {
		if r < 0x20 || r == 0x7f || r == ' ' || r == '\t' {
			return fmt.Errorf("cannot contain whitespace or control characters")
		}
	}
	if !strings.HasPrefix(ep, "/api/") {
		return fmt.Errorf("must be a same-origin /api/ path")
	}
	if strings.HasPrefix(ep, "//") {
		return fmt.Errorf("protocol-relative path is forbidden")
	}
	if strings.Contains(ep, "://") || strings.Contains(ep, "..") || strings.Contains(ep, `\`) {
		return fmt.Errorf("contains disallowed URL scheme or path traversal sequence")
	}
	return nil
}

// ValidateParams enforces task capabilities, declarative ParamSchema types,
// and ParamBounds anti-bypass guards across default and trigger-override parameters.
func ValidateParams(
	schemaRaw []byte,
	opts ValidationOptions,
	defaultRaw string,
	overrideRaw *string,
	bounds *auth.ParamBounds,
) (string, map[string]any, error) {
	if bounds != nil && bounds.Impossible {
		return "", nil, fmt.Errorf("conflicting authorization bounds deny execution")
	}

	ps, err := ParseParamSchema(schemaRaw)
	if err != nil {
		return "", nil, err
	}

	// Capability pre-checks (fail closed before merging/evaluating params).
	if !opts.SupportsDryRun && bounds != nil {
		if wantDry, ok := bounds.BoolConstraints["dry_run"]; ok && wantDry {
			return "", nil, fmt.Errorf("target task does not support dry_run mode required by your permission bounds")
		}
	}
	if !opts.SupportsParams && bounds != nil && len(bounds.AllowedValues) > 0 {
		return "", nil, fmt.Errorf("target task does not support parameter filtering required by your permission bounds")
	}

	// Backward-compatible passthrough for classic freeform XXL parameters when neither
	// a schema nor bounds nor parameter restrictions apply.
	if len(ps.Fields) == 0 && bounds == nil && opts.SupportsParams {
		eff := defaultRaw
		if overrideRaw != nil {
			eff = *overrideRaw
		}
		if !opts.SupportsDryRun {
			if m, ok := tryParseObject(eff); ok {
				if dry, isBool := m["dry_run"].(bool); isBool && dry {
					return "", nil, fmt.Errorf("target task does not support dry_run=true")
				}
			}
		}
		return eff, nil, nil
	}

	merged, err := parseAndMergeObjects(defaultRaw, overrideRaw)
	if err != nil {
		return "", nil, err
	}

	if !opts.SupportsParams {
		for k, v := range merged {
			if (k == "dry_run" && opts.SupportsDryRun) || isEmptyVal(v) {
				continue
			}
			return "", nil, fmt.Errorf("target task does not accept custom parameter %q", k)
		}
	}

	// Build alias -> canonical key map and reverse canonical -> all aliases map.
	aliasToCanon, canonToAliases := buildAliasMaps(ps, opts)

	// Scan nested objects & JSON-encoded string fields BEFORE canonicalization to catch
	// smuggled restricted keys (e.g. extra_json / nested objects).
	if bounds != nil && len(bounds.AllowedValues) > 0 {
		if err := checkNestedAllowlists(merged, bounds.AllowedValues, aliasToCanon, opts); err != nil {
			return "", nil, err
		}
	}

	// Canonicalize top-level aliases and reject conflicting alias/canonical values.
	if err := canonicalizeAliases(merged, aliasToCanon); err != nil {
		return "", nil, err
	}

	if !opts.SupportsDryRun {
		if dry, ok := merged["dry_run"].(bool); ok && dry {
			return "", nil, fmt.Errorf("target task does not support dry_run=true")
		}
	}

	// Validate declared schema fields.
	fieldByKey := make(map[string]FieldSchema, len(ps.Fields))
	for _, f := range ps.Fields {
		fieldByKey[f.Key] = f
		rawVal, exists := merged[f.Key]
		if !exists || isEmptyVal(rawVal) {
			if f.Default != nil && !exists {
				merged[f.Key] = f.Default
				continue
			}
			if f.Required {
				return "", nil, fmt.Errorf("missing required parameter %q", f.Key)
			}
			continue
		}
		norm, err := normalizeField(f, rawVal)
		if err != nil {
			return "", nil, fmt.Errorf("parameter %q: %w", f.Key, err)
		}
		merged[f.Key] = norm
	}

	// Reject undeclared extra keys when additional properties are disallowed.
	forbidExtra := (len(ps.Fields) > 0 && !ps.AdditionalAllowed) || (bounds != nil && bounds.ForbidExtraKeys)
	if forbidExtra {
		for k := range merged {
			if k == "dry_run" && opts.SupportsDryRun {
				continue
			}
			if _, ok := fieldByKey[k]; !ok {
				return "", nil, fmt.Errorf("undeclared parameter %q is not allowed", k)
			}
		}
	}

	// Enforce ParamBounds guardrails.
	if bounds != nil {
		if err := enforceBounds(merged, ps, opts, bounds, canonToAliases); err != nil {
			return "", nil, err
		}
	}

	// Validate date range coherence when start/end date fields exist even without bounds.
	if err := validateTimeWindow(merged, ps, bounds); err != nil {
		return "", nil, err
	}

	if len(merged) == 0 {
		return "{}", merged, nil
	}
	b, err := json.Marshal(merged)
	if err != nil {
		return "", nil, err
	}
	return string(b), merged, nil
}

// MaskSensitiveParams redacts values of Sensitive schema fields before audit logging.
func MaskSensitiveParams(schemaRaw []byte, rawParams string) string {
	trimmed := strings.TrimSpace(rawParams)
	if trimmed == "" {
		return ""
	}
	ps, err := ParseParamSchema(schemaRaw)
	if err != nil || len(ps.Fields) == 0 {
		return rawParams
	}
	m, ok := tryParseObject(trimmed)
	if !ok {
		return rawParams
	}
	changed := false
	for _, f := range ps.Fields {
		if !f.Sensitive {
			continue
		}
		if _, exists := m[f.Key]; exists {
			m[f.Key] = "***"
			changed = true
		}
		for _, al := range f.Aliases {
			if _, exists := m[al]; exists {
				m[al] = "***"
				changed = true
			}
		}
	}
	if !changed {
		return rawParams
	}
	b, err := json.Marshal(m)
	if err != nil {
		return rawParams
	}
	return string(b)
}

func parseAndMergeObjects(defaultRaw string, overrideRaw *string) (map[string]any, error) {
	out := map[string]any{}
	if strings.TrimSpace(defaultRaw) != "" {
		defMap, err := parseStrictObject(defaultRaw, "default params")
		if err != nil {
			return nil, err
		}
		for k, v := range defMap {
			out[k] = v
		}
	}
	if overrideRaw != nil && strings.TrimSpace(*overrideRaw) != "" {
		ovMap, err := parseStrictObject(*overrideRaw, "override params")
		if err != nil {
			return nil, err
		}
		for k, v := range ovMap {
			out[k] = v
		}
	}
	return out, nil
}

func parseStrictObject(raw, label string) (map[string]any, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return map[string]any{}, nil
	}
	var m map[string]any
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil || m == nil {
		return nil, fmt.Errorf("%s must be a JSON object", label)
	}
	return m, nil
}

func tryParseObject(raw string) (map[string]any, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !strings.HasPrefix(trimmed, "{") {
		return nil, false
	}
	var m map[string]any
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil || m == nil {
		return nil, false
	}
	return m, true
}

func tryParseArray(raw string) ([]any, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !strings.HasPrefix(trimmed, "[") {
		return nil, false
	}
	var arr []any
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&arr); err != nil {
		return nil, false
	}
	return arr, true
}

func buildAliasMaps(ps ParamSchema, opts ValidationOptions) (map[string]string, map[string][]string) {
	aliasToCanon := map[string]string{}
	canonToAliases := map[string][]string{}
	add := func(canon, alias string) {
		alias = strings.TrimSpace(alias)
		if alias == "" || alias == canon {
			return
		}
		aliasToCanon[alias] = canon
		if !slices.Contains(canonToAliases[canon], alias) {
			canonToAliases[canon] = append(canonToAliases[canon], alias)
		}
	}
	for _, f := range ps.Fields {
		for _, al := range f.Aliases {
			add(f.Key, al)
		}
	}
	if opts.ScopeParamKey != "" {
		for _, al := range opts.ScopeParamAliases {
			add(opts.ScopeParamKey, al)
		}
	}
	return aliasToCanon, canonToAliases
}

func canonicalizeAliases(m map[string]any, aliasToCanon map[string]string) error {
	for alias, canon := range aliasToCanon {
		alVal, hasAlias := m[alias]
		if !hasAlias {
			continue
		}
		canonVal, hasCanon := m[canon]
		if hasCanon && !isEmptyVal(canonVal) && !isEmptyVal(alVal) {
			aList, errA := toStringList(alVal)
			cList, errC := toStringList(canonVal)
			if errA == nil && errC == nil {
				if !slices.Equal(aList, cList) {
					return fmt.Errorf("conflicting values provided for %q and alias %q", canon, alias)
				}
			} else if fmt.Sprint(alVal) != fmt.Sprint(canonVal) {
				return fmt.Errorf("conflicting values provided for %q and alias %q", canon, alias)
			}
		} else if !isEmptyVal(alVal) {
			m[canon] = alVal
		}
		delete(m, alias)
	}
	return nil
}

func checkNestedAllowlists(
	m map[string]any,
	allowed map[string][]string,
	aliasToCanon map[string]string,
	opts ValidationOptions,
) error {
	var scan func(obj map[string]any, depth int) error
	var scanValue func(val any, depth int) error

	scanValue = func(val any, depth int) error {
		if depth > 8 {
			return fmt.Errorf("parameter nesting exceeds depth limit")
		}
		switch sub := val.(type) {
		case map[string]any:
			return scan(sub, depth)
		case string:
			if subObj, ok := tryParseObject(sub); ok {
				return scan(subObj, depth)
			}
			if subArr, ok := tryParseArray(sub); ok {
				return scanValue(subArr, depth+1)
			}
		case []any:
			for _, elem := range sub {
				if err := scanValue(elem, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}

	scan = func(obj map[string]any, depth int) error {
		if depth > 8 {
			return fmt.Errorf("parameter nesting exceeds depth limit")
		}
		for k, v := range obj {
			if depth > 0 {
				canon := k
				if c, ok := aliasToCanon[k]; ok {
					canon = c
				}
				if allowList, bounded := allowed[canon]; bounded {
					if isEmptyVal(v) {
						return fmt.Errorf("nested key %q cannot be empty when restricted by allowlist", k)
					}
					vals, err := toStringList(v)
					if err != nil || len(vals) == 0 {
						return fmt.Errorf("nested key %q must contain authorized values", k)
					}
					if opts.ScopeSingleValue && canon == opts.ScopeParamKey && len(vals) > 1 {
						return fmt.Errorf("parameter %q only allows a single value", canon)
					}
					for _, item := range vals {
						if item == auth.DisjointEmptySentinel || !slices.Contains(allowList, item) {
							return fmt.Errorf("value %q for %q is outside authorized scope", item, k)
						}
					}
				}
			}
			if err := scanValue(v, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return scan(m, 0)
}

func enforceBounds(
	m map[string]any,
	_ ParamSchema,
	opts ValidationOptions,
	bounds *auth.ParamBounds,
	_ map[string][]string,
) error {
	for k, want := range bounds.BoolConstraints {
		raw, exists := m[k]
		if !exists {
			if want {
				return fmt.Errorf("permission bounds require %s=true", k)
			}
			continue
		}
		got, ok := raw.(bool)
		if !ok || got != want {
			return fmt.Errorf("permission bounds require %s=%v", k, want)
		}
	}

	for _, reqKey := range bounds.RequireExplicitKeys {
		raw, exists := m[reqKey]
		if !exists || isEmptyVal(raw) {
			return fmt.Errorf("permission bounds require explicit non-empty parameter %q", reqKey)
		}
	}

	for k, allowed := range bounds.AllowedValues {
		if len(allowed) == 0 {
			continue
		}
		raw, exists := m[k]
		if !exists || isEmptyVal(raw) {
			return fmt.Errorf("parameter %q must be explicitly specified within authorized scope (empty/omitted forbidden)", k)
		}
		vals, err := toStringList(raw)
		if err != nil || len(vals) == 0 {
			return fmt.Errorf("parameter %q must be a non-empty list of authorized values", k)
		}
		if opts.ScopeSingleValue && k == opts.ScopeParamKey && len(vals) > 1 {
			return fmt.Errorf("parameter %q only accepts a single value", k)
		}
		for _, item := range vals {
			if item == auth.DisjointEmptySentinel || !slices.Contains(allowed, item) {
				return fmt.Errorf("value %q for %q is outside authorized scope", item, k)
			}
		}
	}

	for k, limit := range bounds.NumericLimits {
		raw, exists := m[k]
		if !exists || isEmptyVal(raw) {
			continue
		}
		val, err := toFloat64(raw)
		if err != nil {
			return fmt.Errorf("parameter %q: %w", k, err)
		}
		if limit.Min != nil && val < *limit.Min {
			return fmt.Errorf("parameter %q (%v) is below authorized minimum %v", k, val, *limit.Min)
		}
		if limit.Max != nil && val > *limit.Max {
			return fmt.Errorf("parameter %q (%v) exceeds authorized maximum %v", k, val, *limit.Max)
		}
	}
	return nil
}

func validateTimeWindow(m map[string]any, ps ParamSchema, bounds *auth.ParamBounds) error {
	maxDays := 0
	if bounds != nil && bounds.MaxTimeWindowDays > 0 {
		maxDays = bounds.MaxTimeWindowDays
	}

	lookbackKeys := []string{"days", "lookback_days", "lookbackDays"}
	var startKey, endKey string
	for _, f := range ps.Fields {
		switch f.TimeWindowRole {
		case "lookback_days":
			if !slices.Contains(lookbackKeys, f.Key) {
				lookbackKeys = append(lookbackKeys, f.Key)
			}
		case "start":
			startKey = f.Key
		case "end":
			endKey = f.Key
		}
	}

	if maxDays > 0 {
		for _, lk := range lookbackKeys {
			if raw, exists := m[lk]; exists && !isEmptyVal(raw) {
				d, err := toInt(raw)
				if err != nil || d < 1 || d > maxDays {
					return fmt.Errorf("parameter %q exceeds authorized lookback window (%d days)", lk, maxDays)
				}
			}
		}
	}

	pairs := [][2]string{}
	if startKey != "" && endKey != "" {
		pairs = append(pairs, [2]string{startKey, endKey})
	}
	pairs = append(pairs, [2]string{"start_date", "end_date"}, [2]string{"startDate", "endDate"})

	for _, pair := range pairs {
		sdRaw, hasS := m[pair[0]]
		edRaw, hasE := m[pair[1]]
		if (!hasS || isEmptyVal(sdRaw)) && (!hasE || isEmptyVal(edRaw)) {
			continue
		}
		if !hasS || isEmptyVal(sdRaw) || !hasE || isEmptyVal(edRaw) {
			return fmt.Errorf("%s and %s must both be provided", pair[0], pair[1])
		}
		sd, ok1 := sdRaw.(string)
		ed, ok2 := edRaw.(string)
		if !ok1 || !ok2 {
			return fmt.Errorf("%s and %s must be YYYY-MM-DD strings", pair[0], pair[1])
		}
		startT, err1 := time.Parse("2006-01-02", strings.TrimSpace(sd))
		endT, err2 := time.Parse("2006-01-02", strings.TrimSpace(ed))
		if err1 != nil || err2 != nil {
			return fmt.Errorf("%s and %s must be valid YYYY-MM-DD dates", pair[0], pair[1])
		}
		if startT.After(endT) {
			return fmt.Errorf("%s cannot be later than %s", pair[0], pair[1])
		}
		if maxDays > 0 {
			spanDays := int(endT.Sub(startT).Hours()/24) + 1
			if spanDays > maxDays {
				return fmt.Errorf("date range span (%d days) exceeds authorized limit (%d days)", spanDays, maxDays)
			}
		}
	}
	return nil
}

func normalizeField(f FieldSchema, raw any) (any, error) {
	switch f.Type {
	case FieldDate:
		s, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("must be a YYYY-MM-DD string")
		}
		s = strings.TrimSpace(s)
		if !dateRegexp.MatchString(s) {
			return nil, fmt.Errorf("must match YYYY-MM-DD")
		}
		if _, err := time.Parse("2006-01-02", s); err != nil {
			return nil, fmt.Errorf("invalid calendar date")
		}
		return s, nil

	case FieldDateTime:
		s, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("must be an RFC3339 string")
		}
		s = strings.TrimSpace(s)
		if _, err := time.Parse(time.RFC3339, s); err != nil {
			return nil, fmt.Errorf("invalid RFC3339 timestamp")
		}
		return s, nil

	case FieldInt:
		n, err := toInt(raw)
		if err != nil {
			return nil, err
		}
		if f.Min != nil && float64(n) < *f.Min {
			return nil, fmt.Errorf("must be >= %v", *f.Min)
		}
		if f.Max != nil && float64(n) > *f.Max {
			return nil, fmt.Errorf("must be <= %v", *f.Max)
		}
		return n, nil

	case FieldNumber:
		v, err := toFloat64(raw)
		if err != nil {
			return nil, err
		}
		if f.Min != nil && v < *f.Min {
			return nil, fmt.Errorf("must be >= %v", *f.Min)
		}
		if f.Max != nil && v > *f.Max {
			return nil, fmt.Errorf("must be <= %v", *f.Max)
		}
		return v, nil

	case FieldBool:
		b, ok := raw.(bool)
		if !ok {
			return nil, fmt.Errorf("must be a boolean")
		}
		return b, nil

	case FieldString:
		s, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("must be a string")
		}
		s = strings.TrimSpace(s)
		if f.Pattern != "" {
			re, err := regexp.Compile(f.Pattern)
			if err != nil || !re.MatchString(s) {
				return nil, fmt.Errorf("does not match pattern %s", f.Pattern)
			}
		}
		return s, nil

	case FieldStringList:
		return toStringList(raw)

	case FieldEnum:
		s, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("must be a string")
		}
		s = strings.TrimSpace(s)
		if len(f.Enum) > 0 && !slices.Contains(f.Enum, s) {
			return nil, fmt.Errorf("value %q not in allowed options %v", s, f.Enum)
		}
		return s, nil

	case FieldEnumList:
		list, err := toStringList(raw)
		if err != nil {
			return nil, err
		}
		for _, item := range list {
			if len(f.Enum) > 0 && !slices.Contains(f.Enum, item) {
				return nil, fmt.Errorf("value %q not in allowed options %v", item, f.Enum)
			}
		}
		return list, nil

	case FieldJSON:
		switch t := raw.(type) {
		case map[string]any:
			return t, nil
		case string:
			obj, ok := tryParseObject(t)
			if !ok {
				return nil, fmt.Errorf("must be a JSON object")
			}
			return obj, nil
		default:
			return nil, fmt.Errorf("must be a JSON object")
		}

	default:
		return raw, nil
	}
}

func isEmptyVal(v any) bool {
	if v == nil {
		return true
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t) == ""
	case []string:
		return len(t) == 0
	case []any:
		return len(t) == 0
	case map[string]any:
		return len(t) == 0
	}
	return false
}

func toInt(raw any) (int, error) {
	switch t := raw.(type) {
	case int:
		return t, nil
	case int64:
		return int(t), nil
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) || t != float64(int(t)) {
			return 0, fmt.Errorf("must be an integer")
		}
		return int(t), nil
	case json.Number:
		s := strings.TrimSpace(t.String())
		if strings.ContainsAny(s, ".eE") {
			return 0, fmt.Errorf("must be an integer")
		}
		n, err := strconv.Atoi(s)
		if err != nil {
			return 0, fmt.Errorf("must be an integer")
		}
		return n, nil
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(t))
		if err != nil {
			return 0, fmt.Errorf("must be an integer")
		}
		return n, nil
	default:
		return 0, fmt.Errorf("must be an integer")
	}
}

func toFloat64(raw any) (float64, error) {
	switch t := raw.(type) {
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) {
			return 0, fmt.Errorf("must be a finite number")
		}
		return t, nil
	case int:
		return float64(t), nil
	case int64:
		return float64(t), nil
	case json.Number:
		v, err := t.Float64()
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, fmt.Errorf("must be a finite number")
		}
		return v, nil
	case string:
		v, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, fmt.Errorf("must be a finite number")
		}
		return v, nil
	default:
		return 0, fmt.Errorf("must be a number")
	}
}

func toStringList(raw any) ([]string, error) {
	switch t := raw.(type) {
	case []string:
		var out []string
		for _, s := range t {
			if v := strings.TrimSpace(s); v != "" {
				out = append(out, v)
			}
		}
		return out, nil
	case []any:
		var out []string
		for _, item := range t {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("list items must be strings")
			}
			if v := strings.TrimSpace(s); v != "" {
				out = append(out, v)
			}
		}
		return out, nil
	case string:
		parts := strings.FieldsFunc(t, func(r rune) bool {
			return r == ',' || r == '，' || r == '\n' || r == '\r' || r == ';'
		})
		var out []string
		for _, p := range parts {
			if v := strings.TrimSpace(p); v != "" {
				out = append(out, v)
			}
		}
		return out, nil
	default:
		return nil, fmt.Errorf("must be a list of strings")
	}
}
