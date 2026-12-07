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
	if err := s.DeleteApp(ctx, name); !errors.Is(err, store.ErrInUse) {
		t.Fatalf("fk: %v", err)
	}
}
