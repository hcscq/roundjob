package cronjob

import (
	"strings"
	"time"
)

// NextTimes returns up to n fire times strictly after from.
//
// schedule and timeZone use the same rules as Update. ValidateSchedule
// rejects Quartz (a seconds field or '?') and any TZ= / CRON_TZ= text in the
// schedule. A non-empty timeZone is checked with validateTimeZone, so Local
// is rejected, then applied the way kube-controller formats a schedule: a
// TZ= prefix is handed only to robfig/cron ParseStandard.
//
// An empty timeZone matches Update, which clears spec.timeZone. With no zone
// on the object, kube-controller interprets the schedule in its own local
// zone. This process is not that controller, so an empty timeZone is
// evaluated in from's location. The HTTP preview passes time.Now(), which is
// the RoundJob process local zone.
func NextTimes(schedule, timeZone string, from time.Time, n int) ([]time.Time, error) {
	if err := ValidateSchedule(schedule); err != nil {
		return nil, err
	}
	spec := strings.TrimSpace(schedule)
	tz := strings.TrimSpace(timeZone)
	if from.IsZero() {
		from = time.Now()
	}
	loc := from.Location()
	if tz != "" {
		if err := validateTimeZone(tz); err != nil {
			return nil, err
		}
		loaded, err := time.LoadLocation(tz)
		if err != nil {
			return nil, invalidf("invalid timeZone %q", tz)
		}
		loc = loaded
		spec = "TZ=" + tz + " " + spec
	}
	sched, err := standardSchedule(spec)
	if err != nil {
		return nil, invalidf("kubernetes CronJob schedule is 5 fields or a standard macro, not Quartz: %s", err.Error())
	}
	if n < 1 {
		n = 1
	}
	if n > 8 {
		n = 8
	}
	out := make([]time.Time, 0, n)
	cursor := from
	for len(out) < n {
		next := sched.Next(cursor)
		if next.IsZero() || !next.After(cursor) {
			if len(out) == 0 {
				return nil, invalidf("kubernetes CronJob schedule has no upcoming fire time")
			}
			break
		}
		out = append(out, next.In(loc))
		cursor = next
	}
	return out, nil
}
