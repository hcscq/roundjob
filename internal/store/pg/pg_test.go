package pg

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/roundjob/roundjob/internal/store"
)

func TestRepositoryAgainstPostgres(t *testing.T) {
	dsn := os.Getenv("ROUNDJOB_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set ROUNDJOB_TEST_DATABASE_URL to run the postgres repository test")
	}
	ctx := context.Background()
	s, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	name := "pgapp"
	_, _ = s.pool.Exec(ctx, `DELETE FROM audit_logs WHERE app_name=$1`, name)
	_, _ = s.pool.Exec(ctx, `DELETE FROM job_logs WHERE app_name=$1`, name)
	_, _ = s.pool.Exec(ctx, `DELETE FROM jobs WHERE app_name=$1`, name)
	_, _ = s.pool.Exec(ctx, `DELETE FROM apps WHERE app_name=$1`, name)

	app, err := s.CreateApp(ctx, store.App{AppName: name, Title: "PG", AddressType: 0})
	if err != nil {
		t.Fatal(err)
	}
	job, err := s.CreateJob(ctx, store.Job{
		AppName: app.AppName, JobDesc: "tick", Cron: "0 * * * * ?", RouteStrategy: "APP_ROUND",
		BlockStrategy: "SERIAL_EXECUTION", ExecutorHandler: "demo", GlueType: "BEAN", MisfireStrategy: "DO_NOTHING", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	fire := time.UnixMilli(1_700_000_000_000).UTC()
	logRow, err := s.InsertLog(ctx, store.JobLog{JobID: job.ID, AppName: name, TriggerTime: fire, TriggerTimeMs: fire.UnixMilli(), RouteStrategy: "APP_ROUND"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.InsertLog(ctx, store.JobLog{JobID: job.ID, AppName: name, TriggerTime: fire, TriggerTimeMs: fire.UnixMilli()})
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("unique index: %v", err)
	}
	if err := s.UpdateTriggerResult(ctx, logRow.ID, "http://10.0.0.1:9999/", 200, "ok"); err != nil {
		t.Fatal(err)
	}

	// Verify ListLogs/ListAuditLogs time range filters and JobTrend with Asia/Shanghai timezone & percentiles.
	shLoc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	d1 := time.Date(2026, 12, 21, 1, 0, 0, 0, shLoc)
	d2 := time.Date(2026, 12, 22, 9, 0, 0, 0, shLoc)

	l1, err := s.InsertLog(ctx, store.JobLog{JobID: job.ID, AppName: name, TriggerTime: d1, TriggerTimeMs: d1.UnixMilli(), RouteStrategy: "APP_ROUND"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateTriggerResult(ctx, l1.ID, "http://10.0.0.1:9999/", 200, "ok"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateHandleResult(ctx, l1.ID, 200, "ok", d1.Add(1000*time.Millisecond)); err != nil {
		t.Fatal(err)
	}

	l2, err := s.InsertLog(ctx, store.JobLog{JobID: job.ID, AppName: name, TriggerTime: d1.Add(10 * time.Minute), TriggerTimeMs: d1.Add(10 * time.Minute).UnixMilli(), RouteStrategy: "APP_ROUND"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateTriggerResult(ctx, l2.ID, "http://10.0.0.1:9999/", 200, "ok"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateHandleResult(ctx, l2.ID, 200, "ok", d1.Add(10*time.Minute+3000*time.Millisecond)); err != nil {
		t.Fatal(err)
	}

	l3, err := s.InsertLog(ctx, store.JobLog{JobID: job.ID, AppName: name, TriggerTime: d2, TriggerTimeMs: d2.UnixMilli(), RouteStrategy: "APP_ROUND"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateTriggerResult(ctx, l3.ID, "http://10.0.0.1:9999/", 200, "ok"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateHandleResult(ctx, l3.ID, 500, "err", d2.Add(5000*time.Millisecond)); err != nil {
		t.Fatal(err)
	}

	l4, err := s.InsertLog(ctx, store.JobLog{JobID: job.ID, AppName: name, TriggerTime: d2.Add(time.Minute), TriggerTimeMs: d2.Add(time.Minute).UnixMilli(), RouteStrategy: "APP_ROUND"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateTriggerResult(ctx, l4.ID, "http://10.0.0.1:9999/", 200, "running"); err != nil {
		t.Fatal(err)
	}

	if _, err := s.InsertAuditLog(ctx, store.AuditLog{
		OccurredAt: d1, ActorSubject: "local:admin", ActorRole: "ADMIN",
		Action: "job.trigger", ResourceType: "job", ResourceID: "1", AppName: name, Outcome: "SUCCESS",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertAuditLog(ctx, store.AuditLog{
		OccurredAt: d2, ActorSubject: "local:admin", ActorRole: "ADMIN",
		Action: "job.trigger", ResourceType: "job", ResourceID: "1", AppName: name, Outcome: "SUCCESS",
	}); err != nil {
		t.Fatal(err)
	}

	rangeStart := time.Date(2026, 12, 21, 0, 0, 0, 0, shLoc)
	rangeEnd := time.Date(2026, 12, 23, 0, 0, 0, 0, shLoc)
	logRangeEnd := d1.Add(15 * time.Minute)
	filteredLogs, logTotal, err := s.ListLogs(ctx, store.LogFilter{
		JobID: job.ID, StartTime: &rangeStart, EndTime: &logRangeEnd, Page: 1, PageSize: 20,
	})
	if err != nil || logTotal != 2 || len(filteredLogs) != 2 {
		t.Fatalf("ListLogs time range mismatch: total=%d len=%d err=%v", logTotal, len(filteredLogs), err)
	}

	filteredAudits, auditTotal, err := s.ListAuditLogs(ctx, store.AuditFilter{
		AppName: name, StartTime: &d2, EndTime: &rangeEnd, Page: 1, PageSize: 20,
	})
	if err != nil || auditTotal != 1 || len(filteredAudits) != 1 {
		t.Fatalf("ListAuditLogs time range mismatch: total=%d len=%d err=%v", auditTotal, len(filteredAudits), err)
	}

	trend, err := s.JobTrend(ctx, store.JobTrendQuery{
		JobID: job.ID, From: rangeStart.UTC(), To: rangeEnd.UTC(), Granularity: "day", Timezone: "Asia/Shanghai", Location: shLoc,
	})
	if err != nil {
		t.Fatalf("JobTrend failed: %v", err)
	}
	if len(trend.Buckets) != 2 {
		t.Fatalf("expected 2 daily buckets, got %d", len(trend.Buckets))
	}
	if trend.Buckets[0].Label != "12-21" || trend.Buckets[0].TotalCount != 2 || trend.Buckets[0].SuccessCount != 2 {
		t.Fatalf("unexpected PG bucket[0]: %+v", trend.Buckets[0])
	}
	if trend.Buckets[1].Label != "12-22" || trend.Buckets[1].TotalCount != 2 || trend.Buckets[1].FailedCount != 1 || trend.Buckets[1].RunningCount != 1 {
		t.Fatalf("unexpected PG bucket[1]: %+v", trend.Buckets[1])
	}
	sumBucketTotals := trend.Buckets[0].TotalCount + trend.Buckets[1].TotalCount
	if trend.Summary.TotalCount != 4 || sumBucketTotals != trend.Summary.TotalCount ||
		trend.Summary.SuccessCount != 2 || trend.Summary.FailedCount != 1 || trend.Summary.RunningCount != 1 || trend.Summary.CompletedCount != 3 {
		t.Fatalf("unexpected PG trend summary: %+v", trend.Summary)
	}
	// Durations: [1000, 3000, 5000] -> avg=3000, p50=3000, p95=4800, min=1000, max=5000
	if trend.Summary.AvgDurationMs == nil || *trend.Summary.AvgDurationMs != 3000 ||
		trend.Summary.P50DurationMs == nil || *trend.Summary.P50DurationMs != 3000 ||
		trend.Summary.P95DurationMs == nil || *trend.Summary.P95DurationMs != 4800 ||
		trend.Summary.MinDurationMs == nil || *trend.Summary.MinDurationMs != 1000 ||
		trend.Summary.MaxDurationMs == nil || *trend.Summary.MaxDurationMs != 5000 {
		t.Fatalf("unexpected PG duration metrics: %+v", trend.Summary)
	}

	if err := s.DeleteApp(ctx, name); !errors.Is(err, store.ErrInUse) {
		t.Fatalf("fk: %v", err)
	}
}
