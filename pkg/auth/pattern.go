package auth

import (
	"fmt"
	"strings"
)

type patternToken struct {
	val     string
	isDelim bool
}

func isPatternDelim(r rune) bool {
	switch r {
	case ':', '/', '.', '-', '_':
		return true
	default:
		return false
	}
}

func tokenizePattern(s string) ([]patternToken, error) {
	if s == "" {
		return nil, fmt.Errorf("pattern cannot be empty")
	}
	var tokens []patternToken
	var seg strings.Builder
	expectSeg := true

	flushSeg := func() error {
		v := seg.String()
		if v == "" {
			return fmt.Errorf("empty segment in %q", s)
		}
		tokens = append(tokens, patternToken{val: v})
		seg.Reset()
		expectSeg = false
		return nil
	}

	for _, r := range s {
		if isPatternDelim(r) {
			if expectSeg {
				return nil, fmt.Errorf("leading or consecutive separator in %q", s)
			}
			if err := flushSeg(); err != nil {
				return nil, err
			}
			tokens = append(tokens, patternToken{val: string(r), isDelim: true})
			expectSeg = true
			continue
		}
		seg.WriteRune(r)
		expectSeg = false
	}
	if expectSeg {
		return nil, fmt.Errorf("trailing separator in %q", s)
	}
	if err := flushSeg(); err != nil {
		return nil, err
	}
	return tokens, nil
}

// ValidatePattern validates a segment-aware resource wildcard pattern.
// Allowed wildcards: standalone "*" or "**", single-segment "*", or trailing "**"
// after a structural delimiter (:, /, ., -, _). Intra-segment wildcards like
// "pay*" are rejected to prevent prefix privilege escalation (e.g. matching "payroll").
func ValidatePattern(pattern string) error {
	p := strings.ToLower(strings.TrimSpace(pattern))
	if p == "" {
		return fmt.Errorf("pattern cannot be empty")
	}
	if p == "*" || p == "**" {
		return nil
	}
	toks, err := tokenizePattern(p)
	if err != nil {
		return err
	}
	for i, tok := range toks {
		if tok.isDelim {
			continue
		}
		if strings.Contains(tok.val, "*") {
			switch tok.val {
			case "*":
			case "**":
				if i != len(toks)-1 {
					return fmt.Errorf("multi-segment wildcard ** must appear at the end of %q", pattern)
				}
			default:
				return fmt.Errorf("partial-segment wildcard %q is not allowed in %q", tok.val, pattern)
			}
		}
	}
	return nil
}

// MatchSegmentPattern performs strict segment-aware matching of pattern against target.
// - Empty or invalid pattern fails closed (false).
// - Global wildcards "*" and "**" match any target.
// - Narrow patterns never match empty ("") or wildcard ("*", "**") targets.
func MatchSegmentPattern(pattern, target string) bool {
	p := strings.ToLower(strings.TrimSpace(pattern))
	t := strings.ToLower(strings.TrimSpace(target))
	if p == "" {
		return false
	}
	if p == "*" || p == "**" {
		return true
	}
	if t == "" || t == "*" || t == "**" {
		return false
	}
	if err := ValidatePattern(p); err != nil {
		return false
	}
	pToks, err := tokenizePattern(p)
	if err != nil {
		return false
	}
	tToks, err := tokenizePattern(t)
	if err != nil {
		return false
	}

	hasDoubleStar := len(pToks) > 0 && !pToks[len(pToks)-1].isDelim && pToks[len(pToks)-1].val == "**"
	if hasDoubleStar {
		prefixLen := len(pToks) - 1
		if len(tToks) <= prefixLen {
			return false
		}
		for i := 0; i < prefixLen; i++ {
			if !matchToken(pToks[i], tToks[i]) {
				return false
			}
		}
		// Remaining target must start with a non-delimiter segment.
		return !tToks[prefixLen].isDelim
	}

	if len(pToks) != len(tToks) {
		return false
	}
	for i := range pToks {
		if !matchToken(pToks[i], tToks[i]) {
			return false
		}
	}
	return true
}

func matchToken(p, t patternToken) bool {
	if p.isDelim != t.isDelim {
		return false
	}
	if p.isDelim {
		return p.val == t.val
	}
	if p.val == "*" {
		return true
	}
	return p.val == t.val
}
