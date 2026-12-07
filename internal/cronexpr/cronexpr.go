// Package cronexpr matches Quartz-style cron expressions used by XXL-JOB.
//
// Fields: second minute hour day-of-month month day-of-week [year]
// Day-of-week numbers follow Quartz: 1=Sunday ... 7=Saturday. 0 is accepted
// as Sunday. '?' is allowed only on day-of-month or day-of-week.
//
// When both day-of-month and day-of-week are specified (neither is '?'), a
// time matches if either field matches. That is why a restricted weekday must
// be written with '?' in the day-of-month field, for example "0 15 10 ? * MON".
// '*' on day-of-month ORs with the weekday and therefore matches every day.
//
// Supported tokens: '*', '?', lists, ranges, steps, month and weekday names,
// and 'L' as the entire day-of-month field (last day of the month).
// The tokens 'W' and '#' are rejected so they cannot silently mis-fire.
package cronexpr

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Expression is a parsed Quartz cron.
type Expression struct {
	raw                       string
	second, minute, hour, mon field
	dom, dow                  field
	domLast                   bool
	year                      field
	yearSet                   bool
}

type field struct {
	all      bool
	question bool
	values   map[int]bool
}

func (f field) has(n int) bool {
	if f.all || f.question {
		return true
	}
	return f.values[n]
}

var dowNames = map[string]int{
	"SUN": 1, "MON": 2, "TUE": 3, "WED": 4, "THU": 5, "FRI": 6, "SAT": 7,
}

var monthNames = map[string]int{
	"JAN": 1, "FEB": 2, "MAR": 3, "APR": 4, "MAY": 5, "JUN": 6,
	"JUL": 7, "AUG": 8, "SEP": 9, "OCT": 10, "NOV": 11, "DEC": 12,
}

// Parse compiles a Quartz cron expression.
func Parse(expr string) (*Expression, error) {
	parts := strings.Fields(strings.TrimSpace(expr))
	if len(parts) != 6 && len(parts) != 7 {
		return nil, fmt.Errorf("quartz cron must have 6 or 7 fields (sec min hour dom month dow [year]), got %d", len(parts))
	}
	var e Expression
	e.raw = strings.TrimSpace(expr)
	var err error
	if e.second, _, err = parseField(parts[0], 0, 59, nil, false, false); err != nil {
		return nil, fmt.Errorf("second: %w", err)
	}
	if e.minute, _, err = parseField(parts[1], 0, 59, nil, false, false); err != nil {
		return nil, fmt.Errorf("minute: %w", err)
	}
	if e.hour, _, err = parseField(parts[2], 0, 23, nil, false, false); err != nil {
		return nil, fmt.Errorf("hour: %w", err)
	}
	if e.dom, e.domLast, err = parseField(parts[3], 1, 31, nil, true, true); err != nil {
		return nil, fmt.Errorf("day-of-month: %w", err)
	}
	if e.mon, _, err = parseField(parts[4], 1, 12, monthNames, false, false); err != nil {
		return nil, fmt.Errorf("month: %w", err)
	}
	if e.dow, _, err = parseField(parts[5], 0, 7, dowNames, true, false); err != nil {
		return nil, fmt.Errorf("day-of-week: %w", err)
	}
	normalizeDOW(&e.dow)
	if e.dom.question && e.dow.question {
		return nil, fmt.Errorf("day-of-month and day-of-week cannot both be '?'")
	}
	if len(parts) == 7 {
		if e.year, _, err = parseField(parts[6], 1970, 2199, nil, false, false); err != nil {
			return nil, fmt.Errorf("year: %w", err)
		}
		e.yearSet = true
	}
	return &e, nil
}

// Raw returns the expression text.
func (e *Expression) Raw() string { return e.raw }

// Match reports whether t's wall-clock fields satisfy the expression.
// The caller chooses the location; fields are read from t as-is.
func (e *Expression) Match(t time.Time) bool {
	if e.yearSet && !e.year.has(t.Year()) {
		return false
	}
	if !e.mon.has(int(t.Month())) || !e.hour.has(t.Hour()) || !e.minute.has(t.Minute()) || !e.second.has(t.Second()) {
		return false
	}
	return e.matchDay(t)
}

// Next returns up to n fire times strictly after from.
func (e *Expression) Next(from time.Time, n int) []time.Time {
	if n <= 0 {
		return nil
	}
	if n > 512 {
		n = 512
	}
	out := make([]time.Time, 0, n)
	cursor := from
	for len(out) < n {
		nxt, ok := e.nextAfter(cursor)
		if !ok {
			break
		}
		out = append(out, nxt)
		cursor = nxt
	}
	return out
}

func (e *Expression) matchDay(t time.Time) bool {
	domSpec := !e.dom.question
	dowSpec := !e.dow.question
	domOK := e.matchDOM(t)
	dowOK := e.matchDOW(t)
	switch {
	case domSpec && !dowSpec:
		return domOK
	case dowSpec && !domSpec:
		return dowOK
	default:
		return domOK || dowOK
	}
}

func (e *Expression) matchDOM(t time.Time) bool {
	if e.dom.question || e.dom.all {
		return true
	}
	if e.domLast {
		return t.Day() == daysInMonth(t)
	}
	return e.dom.values[t.Day()]
}

func (e *Expression) matchDOW(t time.Time) bool {
	if e.dow.question || e.dow.all {
		return true
	}
	return e.dow.values[int(t.Weekday())+1]
}

func (e *Expression) nextAfter(from time.Time) (time.Time, bool) {
	t := from.Truncate(time.Second).Add(time.Second)
	deadline := t.AddDate(5, 0, 0)
	for t.Before(deadline) {
		prev := t
		switch {
		case e.yearSet && !e.year.has(t.Year()):
			t = time.Date(t.Year()+1, 1, 1, 0, 0, 0, 0, t.Location())
		case !e.mon.has(int(t.Month())):
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, t.Location())
		case !e.matchDay(t):
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
		case !e.hour.has(t.Hour()):
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, t.Location())
		case !e.minute.has(t.Minute()):
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute()+1, 0, 0, t.Location())
		case !e.second.has(t.Second()):
			t = t.Add(time.Second)
		default:
			return t, true
		}
		if !t.After(prev) {
			t = prev.Add(time.Second)
		}
	}
	return time.Time{}, false
}

func daysInMonth(t time.Time) int {
	return time.Date(t.Year(), t.Month()+1, 0, 0, 0, 0, 0, t.Location()).Day()
}

func normalizeDOW(f *field) {
	if f.values == nil {
		return
	}
	if f.values[0] {
		f.values[1] = true
		delete(f.values, 0)
	}
}

func parseField(spec string, min, max int, names map[string]int, allowQuestion, allowLast bool) (field, bool, error) {
	spec = strings.TrimSpace(spec)
	if strings.ContainsAny(spec, "W#") {
		return field{}, false, fmt.Errorf("token %q is not supported", spec)
	}
	if spec == "?" {
		if !allowQuestion {
			return field{}, false, fmt.Errorf("'?' is only valid for day-of-month or day-of-week")
		}
		return field{question: true}, false, nil
	}
	if spec == "*" {
		return field{all: true}, false, nil
	}
	if spec == "L" {
		if !allowLast {
			return field{}, false, fmt.Errorf("'L' is only supported as the entire day-of-month field")
		}
		return field{}, true, nil
	}
	if strings.Contains(spec, "L") {
		return field{}, false, fmt.Errorf("'L' is only supported as the entire day-of-month field")
	}
	f := field{values: map[int]bool{}}
	for _, part := range strings.Split(spec, ",") {
		if err := addPart(&f, strings.TrimSpace(part), min, max, names); err != nil {
			return field{}, false, err
		}
	}
	if len(f.values) == 0 {
		return field{}, false, fmt.Errorf("empty field %q", spec)
	}
	return f, false, nil
}

func addPart(f *field, part string, min, max int, names map[string]int) error {
	if part == "" {
		return fmt.Errorf("empty list entry")
	}
	step := 1
	ranged := false
	if i := strings.IndexByte(part, '/'); i >= 0 {
		n, err := strconv.Atoi(part[i+1:])
		if err != nil || n <= 0 {
			return fmt.Errorf("invalid step in %q", part)
		}
		step = n
		part = part[:i]
		ranged = true
	}
	start, end := min, max
	switch {
	case part == "*" || part == "":
		start, end = min, max
	case strings.Contains(part, "-"):
		a, b, err := splitRange(part, names)
		if err != nil {
			return err
		}
		if a < min || b > max || a > b {
			return fmt.Errorf("range %d-%d outside %d-%d", a, b, min, max)
		}
		start, end = a, b
	default:
		n, err := parseToken(part, names)
		if err != nil {
			return err
		}
		if !ranged {
			if n < min || n > max {
				return fmt.Errorf("value %d outside %d-%d", n, min, max)
			}
			f.values[n] = true
			return nil
		}
		if n < min || n > max {
			return fmt.Errorf("value %d outside %d-%d", n, min, max)
		}
		start, end = n, max
	}
	for v := start; v <= end; v += step {
		f.values[v] = true
	}
	return nil
}

func splitRange(part string, names map[string]int) (int, int, error) {
	bits := strings.Split(part, "-")
	if len(bits) != 2 {
		return 0, 0, fmt.Errorf("invalid range %q", part)
	}
	a, err := parseToken(bits[0], names)
	if err != nil {
		return 0, 0, err
	}
	b, err := parseToken(bits[1], names)
	if err != nil {
		return 0, 0, err
	}
	return a, b, nil
}

func parseToken(tok string, names map[string]int) (int, error) {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return 0, fmt.Errorf("empty token")
	}
	if names != nil {
		if n, ok := names[strings.ToUpper(tok)]; ok {
			return n, nil
		}
	}
	n, err := strconv.Atoi(tok)
	if err != nil {
		return 0, fmt.Errorf("invalid token %q", tok)
	}
	return n, nil
}
