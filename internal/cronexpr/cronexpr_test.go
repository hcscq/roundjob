package cronexpr

import (
	"testing"
	"time"
)

func mustParse(t *testing.T, expr string) *Expression {
	t.Helper()
	e, err := Parse(expr)
	if err != nil {
		t.Fatalf("parse %s: %v", expr, err)
	}
	return e
}

func at(y int, m time.Month, d, hh, mm, ss int) time.Time {
	return time.Date(y, m, d, hh, mm, ss, 0, time.UTC)
}

func TestCommonQuartzExpressions(t *testing.T) {
	// 2024-01-01 was a Monday. 2023-12-31 was a Sunday.
	everyMinute := mustParse(t, "0 0/1 * * * ?")
	if !everyMinute.Match(at(2024, 1, 1, 0, 0, 0)) || !everyMinute.Match(at(2024, 1, 1, 3, 5, 0)) {
		t.Fatal("expected every minute at second 0")
	}
	if everyMinute.Match(at(2024, 1, 1, 0, 0, 1)) {
		t.Fatal("second 1 should not match 0 0/1")
	}

	noon := mustParse(t, "0 0 12 * * ?")
	if !noon.Match(at(2024, 1, 2, 12, 0, 0)) || noon.Match(at(2024, 1, 2, 11, 0, 0)) {
		t.Fatal("noon expression")
	}

	weekdays := mustParse(t, "0 15 10 ? * MON-FRI")
	if !weekdays.Match(at(2024, 1, 1, 10, 15, 0)) { // Monday
		t.Fatal("Monday should match MON-FRI")
	}
	if weekdays.Match(at(2023, 12, 31, 10, 15, 0)) { // Sunday
		t.Fatal("Sunday should not match MON-FRI")
	}
	if !mustParse(t, "0 15 10 ? * 2").Match(at(2024, 1, 1, 10, 15, 0)) {
		t.Fatal("quartz dow 2 is Monday")
	}
	if !mustParse(t, "0 0 0 ? * 1").Match(at(2023, 12, 31, 0, 0, 0)) {
		t.Fatal("quartz dow 1 is Sunday")
	}
	if !mustParse(t, "0 0 0 ? * 0").Match(at(2023, 12, 31, 0, 0, 0)) {
		t.Fatal("0 should be accepted as Sunday")
	}

	first := mustParse(t, "0 0 0 1 * ?")
	if !first.Match(at(2024, 2, 1, 0, 0, 0)) || first.Match(at(2024, 2, 2, 0, 0, 0)) {
		t.Fatal("first day of month")
	}

	step := mustParse(t, "*/10 * * * * ?")
	if !step.Match(at(2024, 1, 1, 0, 0, 0)) || !step.Match(at(2024, 1, 1, 0, 0, 20)) || step.Match(at(2024, 1, 1, 0, 0, 5)) {
		t.Fatal("every 10 seconds")
	}

	last := mustParse(t, "0 0 0 L * ?")
	if !last.Match(at(2024, 2, 29, 0, 0, 0)) || !last.Match(at(2024, 1, 31, 0, 0, 0)) || last.Match(at(2024, 1, 30, 0, 0, 0)) {
		t.Fatal("last day of month")
	}

	year := mustParse(t, "0 0 12 * * ? 2030")
	if year.Match(at(2024, 1, 1, 12, 0, 0)) || !year.Match(at(2030, 6, 1, 12, 0, 0)) {
		t.Fatal("year field")
	}
}

func TestStarDayOfMonthORsWithWeekday(t *testing.T) {
	// Both fields are specified. '*' matches every day, so the OR is always true.
	e := mustParse(t, "0 0 12 * * MON")
	if !e.Match(at(2024, 1, 2, 12, 0, 0)) { // Tuesday
		t.Fatal("quartz OR with '*' day-of-month matches every day; use '?' to restrict weekday")
	}
	restricted := mustParse(t, "0 0 12 ? * MON")
	if restricted.Match(at(2024, 1, 2, 12, 0, 0)) || !restricted.Match(at(2024, 1, 1, 12, 0, 0)) {
		t.Fatal("question mark should restrict to Monday")
	}
}

func TestRejectUnsupported(t *testing.T) {
	for _, expr := range []string{"0 0 12 * *", "0 0 0 * * ? * *", "0 0 0 ? * ?", "0 0 0 15W * ?", "0 0 0 ? * 6#3"} {
		if _, err := Parse(expr); err == nil {
			t.Fatalf("expected error for %s", expr)
		}
	}
}

func TestNextAgreesWithMatch(t *testing.T) {
	e := mustParse(t, "0 */5 * * * ?")
	start := at(2024, 5, 1, 10, 0, 30)
	next := e.Next(start, 5)
	if len(next) != 5 {
		t.Fatalf("got %d fires", len(next))
	}
	want := []time.Time{
		at(2024, 5, 1, 10, 5, 0),
		at(2024, 5, 1, 10, 10, 0),
		at(2024, 5, 1, 10, 15, 0),
		at(2024, 5, 1, 10, 20, 0),
		at(2024, 5, 1, 10, 25, 0),
	}
	for i := range want {
		if !next[i].Equal(want[i]) {
			t.Fatalf("fire %d: got %s want %s", i, next[i], want[i])
		}
		if !e.Match(next[i]) {
			t.Fatalf("next fire does not match: %s", next[i])
		}
	}

	// Property: over three hours, Match and Next describe the same seconds.
	windowStart := at(2024, 5, 1, 0, 0, 0)
	windowEnd := windowStart.Add(3 * time.Hour)
	var matched []time.Time
	for ts := windowStart; ts.Before(windowEnd); ts = ts.Add(time.Second) {
		if e.Match(ts) {
			matched = append(matched, ts)
		}
	}
	got := e.Next(windowStart.Add(-time.Second), len(matched))
	if len(got) != len(matched) {
		t.Fatalf("next count %d match count %d", len(got), len(matched))
	}
	for i := range matched {
		if !got[i].Equal(matched[i]) {
			t.Fatalf("at %d got %s want %s", i, got[i], matched[i])
		}
	}
}
