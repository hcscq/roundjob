package auth

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// DisjointEmptySentinel marks an intersected AllowedValues list whose grants have no overlap,
// ensuring the result fails closed rather than becoming unrestricted.
const DisjointEmptySentinel = "__roundjob_disjoint_empty__"

// ParseParamBounds parses a JSON ParamBounds object, returning nil if empty or null.
func ParseParamBounds(raw []byte) (*ParamBounds, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		return nil, nil
	}
	var b ParamBounds
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return nil, fmt.Errorf("invalid paramBoundsJson: %w", err)
	}
	if b.MaxTimeWindowDays < 0 {
		return nil, fmt.Errorf("maxTimeWindowDays must be >= 0")
	}
	for k, nl := range b.NumericLimits {
		if nl.Min != nil && nl.Max != nil && *nl.Min > *nl.Max {
			return nil, fmt.Errorf("numericLimits[%q]: min cannot exceed max", k)
		}
	}
	if b.IsEmpty() {
		return nil, nil
	}
	return &b, nil
}

// IsEmpty reports whether b enforces any constraints.
func (b *ParamBounds) IsEmpty() bool {
	if b == nil {
		return true
	}
	return len(b.AllowedValues) == 0 &&
		len(b.NumericLimits) == 0 &&
		b.MaxTimeWindowDays <= 0 &&
		len(b.BoolConstraints) == 0 &&
		len(b.RequireExplicitKeys) == 0 &&
		!b.ForbidExtraKeys &&
		!b.Impossible
}

// Clone returns a deep copy of b.
func (b *ParamBounds) Clone() *ParamBounds {
	if b == nil {
		return nil
	}
	out := &ParamBounds{
		MaxTimeWindowDays: b.MaxTimeWindowDays,
		ForbidExtraKeys:   b.ForbidExtraKeys,
		Impossible:        b.Impossible,
	}
	if len(b.AllowedValues) > 0 {
		out.AllowedValues = make(map[string][]string, len(b.AllowedValues))
		for k, v := range b.AllowedValues {
			out.AllowedValues[k] = append([]string(nil), v...)
		}
	}
	if len(b.NumericLimits) > 0 {
		out.NumericLimits = make(map[string]NumericBound, len(b.NumericLimits))
		for k, nl := range b.NumericLimits {
			var cp NumericBound
			if nl.Min != nil {
				v := *nl.Min
				cp.Min = &v
			}
			if nl.Max != nil {
				v := *nl.Max
				cp.Max = &v
			}
			out.NumericLimits[k] = cp
		}
	}
	if len(b.BoolConstraints) > 0 {
		out.BoolConstraints = make(map[string]bool, len(b.BoolConstraints))
		for k, v := range b.BoolConstraints {
			out.BoolConstraints[k] = v
		}
	}
	if len(b.RequireExplicitKeys) > 0 {
		out.RequireExplicitKeys = append([]string(nil), b.RequireExplicitKeys...)
	}
	return out
}

// IntersectBounds combines overlapping ParamBounds with strictest-wins semantics.
func IntersectBounds(a, b *ParamBounds) *ParamBounds {
	if a == nil {
		return b.Clone()
	}
	if b == nil {
		return a.Clone()
	}
	if a.Impossible || b.Impossible {
		return &ParamBounds{Impossible: true}
	}

	out := &ParamBounds{
		ForbidExtraKeys: a.ForbidExtraKeys || b.ForbidExtraKeys,
	}

	switch {
	case a.MaxTimeWindowDays > 0 && b.MaxTimeWindowDays > 0:
		out.MaxTimeWindowDays = min(a.MaxTimeWindowDays, b.MaxTimeWindowDays)
	case a.MaxTimeWindowDays > 0:
		out.MaxTimeWindowDays = a.MaxTimeWindowDays
	case b.MaxTimeWindowDays > 0:
		out.MaxTimeWindowDays = b.MaxTimeWindowDays
	}

	// Intersect AllowedValues per key.
	if len(a.AllowedValues) > 0 || len(b.AllowedValues) > 0 {
		out.AllowedValues = map[string][]string{}
		for k, av := range a.AllowedValues {
			bv, inB := b.AllowedValues[k]
			if !inB {
				out.AllowedValues[k] = append([]string(nil), av...)
				continue
			}
			inter := intersectStringSlices(av, bv)
			if len(inter) == 0 {
				out.Impossible = true
				inter = []string{DisjointEmptySentinel}
			}
			out.AllowedValues[k] = inter
		}
		for k, bv := range b.AllowedValues {
			if _, inA := a.AllowedValues[k]; !inA {
				out.AllowedValues[k] = append([]string(nil), bv...)
			}
		}
	}

	// Intersect NumericLimits per key.
	if len(a.NumericLimits) > 0 || len(b.NumericLimits) > 0 {
		out.NumericLimits = map[string]NumericBound{}
		allKeys := map[string]struct{}{}
		for k := range a.NumericLimits {
			allKeys[k] = struct{}{}
		}
		for k := range b.NumericLimits {
			allKeys[k] = struct{}{}
		}
		for k := range allKeys {
			al, inA := a.NumericLimits[k]
			bl, inB := b.NumericLimits[k]
			switch {
			case inA && !inB:
				out.NumericLimits[k] = cloneNumericBound(al)
			case !inA && inB:
				out.NumericLimits[k] = cloneNumericBound(bl)
			default:
				merged := NumericBound{}
				if al.Min != nil && bl.Min != nil {
					v := max(*al.Min, *bl.Min)
					merged.Min = &v
				} else if al.Min != nil {
					v := *al.Min
					merged.Min = &v
				} else if bl.Min != nil {
					v := *bl.Min
					merged.Min = &v
				}
				if al.Max != nil && bl.Max != nil {
					v := min(*al.Max, *bl.Max)
					merged.Max = &v
				} else if al.Max != nil {
					v := *al.Max
					merged.Max = &v
				} else if bl.Max != nil {
					v := *bl.Max
					merged.Max = &v
				}
				if merged.Min != nil && merged.Max != nil && *merged.Min > *merged.Max {
					out.Impossible = true
				}
				out.NumericLimits[k] = merged
			}
		}
	}

	// Intersect BoolConstraints: conflicting true vs false fails closed.
	if len(a.BoolConstraints) > 0 || len(b.BoolConstraints) > 0 {
		out.BoolConstraints = map[string]bool{}
		for k, v := range a.BoolConstraints {
			out.BoolConstraints[k] = v
		}
		for k, bv := range b.BoolConstraints {
			if av, exists := out.BoolConstraints[k]; exists && av != bv {
				out.Impossible = true
			} else {
				out.BoolConstraints[k] = bv
			}
		}
	}

	// Union RequireExplicitKeys (both sets of required keys must be present).
	out.RequireExplicitKeys = unionStringSlices(a.RequireExplicitKeys, b.RequireExplicitKeys)

	if out.IsEmpty() {
		return nil
	}
	return out
}

// UnionBounds combines additive dynamic grants (when base role does not allow the action).
// If either grant is unbounded (nil) on the whole or on a given dimension, that dimension becomes unbounded.
func UnionBounds(a, b *ParamBounds) *ParamBounds {
	if a == nil || b == nil {
		return nil
	}
	if a.Impossible {
		return b.Clone()
	}
	if b.Impossible {
		return a.Clone()
	}

	out := &ParamBounds{
		ForbidExtraKeys: a.ForbidExtraKeys && b.ForbidExtraKeys,
	}

	if a.MaxTimeWindowDays > 0 && b.MaxTimeWindowDays > 0 {
		out.MaxTimeWindowDays = max(a.MaxTimeWindowDays, b.MaxTimeWindowDays)
	}

	// AllowedValues: only keys constrained in BOTH grants stay constrained (union of allowed sets).
	if len(a.AllowedValues) > 0 && len(b.AllowedValues) > 0 {
		av := map[string][]string{}
		for k, valsA := range a.AllowedValues {
			valsB, ok := b.AllowedValues[k]
			if !ok {
				continue
			}
			av[k] = unionStringSlices(valsA, valsB)
		}
		if len(av) > 0 {
			out.AllowedValues = av
		}
	}

	// NumericLimits: only keys constrained in BOTH grants stay constrained (wider bounds).
	if len(a.NumericLimits) > 0 && len(b.NumericLimits) > 0 {
		nl := map[string]NumericBound{}
		for k, al := range a.NumericLimits {
			bl, ok := b.NumericLimits[k]
			if !ok {
				continue
			}
			var merged NumericBound
			if al.Min != nil && bl.Min != nil {
				v := min(*al.Min, *bl.Min)
				merged.Min = &v
			}
			if al.Max != nil && bl.Max != nil {
				v := max(*al.Max, *bl.Max)
				merged.Max = &v
			}
			if merged.Min != nil || merged.Max != nil {
				nl[k] = merged
			}
		}
		if len(nl) > 0 {
			out.NumericLimits = nl
		}
	}

	// BoolConstraints: retain only identical boolean constraints present in both grants.
	if len(a.BoolConstraints) > 0 && len(b.BoolConstraints) > 0 {
		bc := map[string]bool{}
		for k, av := range a.BoolConstraints {
			if bv, ok := b.BoolConstraints[k]; ok && av == bv {
				bc[k] = av
			}
		}
		if len(bc) > 0 {
			out.BoolConstraints = bc
		}
	}

	// RequireExplicitKeys: only keys required by both grants stay mandatory.
	if len(a.RequireExplicitKeys) > 0 && len(b.RequireExplicitKeys) > 0 {
		out.RequireExplicitKeys = intersectStringSlices(a.RequireExplicitKeys, b.RequireExplicitKeys)
	}

	if out.IsEmpty() {
		return nil
	}
	return out
}

func cloneNumericBound(n NumericBound) NumericBound {
	var cp NumericBound
	if n.Min != nil {
		v := *n.Min
		cp.Min = &v
	}
	if n.Max != nil {
		v := *n.Max
		cp.Max = &v
	}
	return cp
}

func intersectStringSlices(a, b []string) []string {
	bSet := make(map[string]struct{}, len(b))
	for _, s := range b {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			bSet[trimmed] = struct{}{}
		}
	}
	var out []string
	seen := map[string]struct{}{}
	for _, s := range a {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		if _, ok := bSet[trimmed]; ok {
			if _, dup := seen[trimmed]; !dup {
				seen[trimmed] = struct{}{}
				out = append(out, trimmed)
			}
		}
	}
	return out
}

func unionStringSlices(a, b []string) []string {
	var out []string
	seen := map[string]struct{}{}
	add := func(list []string) {
		for _, s := range list {
			trimmed := strings.TrimSpace(s)
			if trimmed == "" || trimmed == DisjointEmptySentinel {
				continue
			}
			if _, dup := seen[trimmed]; !dup {
				seen[trimmed] = struct{}{}
				out = append(out, trimmed)
			}
		}
	}
	add(a)
	add(b)
	return out
}
