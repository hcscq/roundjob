package store

import (
	"math"
	"sort"
	"time"
)

// NormalizeTrendLocation normalizes a location and returns a valid IANA timezone name
// suitable for PostgreSQL AT TIME ZONE queries.
func NormalizeTrendLocation(tz string, loc *time.Location) (string, *time.Location) {
	if loc == nil {
		return "UTC", time.UTC
	}
	name := loc.String()
	if name == "" || name == "Local" {
		if tz != "" && tz != "Local" {
			return tz, loc
		}
		return "UTC", time.UTC
	}
	return name, loc
}

// TruncateToBucket truncates t into the bucket start in loc for "hour" or "day".
func TruncateToBucket(t time.Time, granularity string, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.UTC
	}
	lt := t.In(loc)
	if granularity == "hour" {
		return time.Date(lt.Year(), lt.Month(), lt.Day(), lt.Hour(), 0, 0, 0, loc)
	}
	return time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc)
}

// BuildEmptyTrendBuckets returns contiguous zero-filled buckets covering [from, to).
func BuildEmptyTrendBuckets(from, to time.Time, granularity string, loc *time.Location) []JobTrendBucket {
	if loc == nil {
		loc = time.UTC
	}
	fromLoc := from.In(loc)
	toLoc := to.In(loc)
	if !fromLoc.Before(toLoc) {
		return []JobTrendBucket{}
	}

	cur := TruncateToBucket(fromLoc, granularity, loc)
	crossDay := fromLoc.Format("2006-01-02") != toLoc.Add(-time.Nanosecond).Format("2006-01-02")
	crossYear := fromLoc.Year() != toLoc.Add(-time.Nanosecond).Year()

	var buckets []JobTrendBucket
	for cur.Before(toLoc) {
		var next time.Time
		var label string
		if granularity == "hour" {
			next = cur.Add(time.Hour)
			if crossDay {
				label = cur.Format("01-02 15:00")
			} else {
				label = cur.Format("15:00")
			}
		} else {
			next = cur.AddDate(0, 0, 1)
			if crossYear {
				label = cur.Format("2006-01-02")
			} else {
				label = cur.Format("01-02")
			}
		}
		buckets = append(buckets, JobTrendBucket{
			BucketStart: cur,
			BucketEnd:   next,
			Label:       label,
		})
		cur = next
	}
	return buckets
}

// ComputeSuccessRate returns success percentage over finished runs (success + failed),
// rounded to 2 decimals, or nil when no terminal runs exist.
func ComputeSuccessRate(success, failed int) *float64 {
	total := success + failed
	if total <= 0 {
		return nil
	}
	v := math.Round(float64(success)*10000.0/float64(total)) / 100.0
	return &v
}

// RoundDurationPtr rounds a non-nil millisecond value to 1 decimal place.
func RoundDurationPtr(v *float64) *float64 {
	if v == nil {
		return nil
	}
	r := math.Round(*v*10.0) / 10.0
	return &r
}

// ComputePercentile computes continuous linear interpolation percentile matching
// PostgreSQL PERCENTILE_CONT(p) over sorted values.
func ComputePercentile(sorted []float64, p float64) *float64 {
	n := len(sorted)
	if n == 0 {
		return nil
	}
	if n == 1 {
		v := math.Round(sorted[0]*10.0) / 10.0
		return &v
	}
	pos := p * float64(n-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	var val float64
	if lo == hi {
		val = sorted[lo]
	} else {
		frac := pos - float64(lo)
		val = sorted[lo] + frac*(sorted[hi]-sorted[lo])
	}
	r := math.Round(val*10.0) / 10.0
	return &r
}

// SummarizeDurations computes avg, p50, p95, min, max from a raw list of millisecond durations.
func SummarizeDurations(durations []float64) (avg, p50, p95, minV, maxV *float64) {
	if len(durations) == 0 {
		return nil, nil, nil, nil, nil
	}
	cp := append([]float64(nil), durations...)
	sort.Float64s(cp)
	var sum float64
	for _, d := range cp {
		sum += d
	}
	mean := sum / float64(len(cp))
	minVal := cp[0]
	maxVal := cp[len(cp)-1]
	return RoundDurationPtr(&mean), ComputePercentile(cp, 0.50), ComputePercentile(cp, 0.95), RoundDurationPtr(&minVal), RoundDurationPtr(&maxVal)
}
