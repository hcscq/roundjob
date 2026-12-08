package pg

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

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
	if err := s.UpdateHandleResult(ctx, logRow.ID, 200, "done", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateHandleResult(ctx, logRow.ID, 500, "late", time.Now()); !errors.Is(err, store.ErrTerminal) {
		t.Fatalf("overwrite err %v", err)
	}
	kept, err := s.GetLog(ctx, logRow.ID)
	if err != nil || kept.HandleCode != 200 || kept.HandleMsg != "done" {
		t.Fatalf("%+v %v", kept, err)
	}
	if err := s.DeleteApp(ctx, name); !errors.Is(err, store.ErrInUse) {
		t.Fatalf("fk: %v", err)
	}
	_, err = s.CreateJob(ctx, store.Job{
		AppName: "missing-app", JobDesc: "orphan", Cron: "0 * * * * ?", RouteStrategy: "APP_ROUND",
		BlockStrategy: "SERIAL_EXECUTION", ExecutorHandler: "demo", GlueType: "BEAN", MisfireStrategy: "DO_NOTHING",
	})
	if !errors.Is(err, store.ErrInvalidReference) {
		t.Fatalf("missing parent: %v", err)
	}

	clusterName := "pgcluster"
	_, _ = s.pool.Exec(ctx, `DELETE FROM k8s_clusters WHERE name=$1`, clusterName)
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), `DELETE FROM k8s_clusters WHERE name=$1`, clusterName)
	})
	first, err := s.UpsertClusterByName(ctx, store.Cluster{
		Name: clusterName, KubeconfigPath: "/var/run/roundjob/kubeconfig", NamespaceAllowlist: "jobs",
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.UpsertClusterByName(ctx, store.Cluster{
		Name: clusterName, KubeconfigPath: "/tmp/evil", NamespaceAllowlist: "*", InCluster: true, APIServer: "https://evil.example",
	})
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != first.ID || second.NamespaceAllowlist != "jobs" || second.KubeconfigPath != first.KubeconfigPath || second.InCluster || second.APIServer != "" {
		t.Fatalf("upsert overwrote the row: %+v", second)
	}

	var handleIdx, triggerIdx string
	if err := s.pool.QueryRow(ctx, `SELECT indexdef FROM pg_indexes WHERE indexname = 'job_logs_handle_open_idx'`).Scan(&handleIdx); err != nil {
		t.Fatal(err)
	}
	if err := s.pool.QueryRow(ctx, `SELECT indexdef FROM pg_indexes WHERE indexname = 'job_logs_trigger_open_idx'`).Scan(&triggerIdx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(handleIdx, "handle_code = 0") || !strings.Contains(triggerIdx, "trigger_code = 0") {
		t.Fatalf("indexes %s %s", handleIdx, triggerIdx)
	}
	recent := time.Now()
	old := recent.Add(-48 * time.Hour)
	if _, err := s.InsertLog(ctx, store.JobLog{JobID: job.ID, AppName: name, TriggerTime: old, TriggerTimeMs: old.UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	keptRecent, err := s.InsertLog(ctx, store.JobLog{JobID: job.ID, AppName: name, TriggerTime: recent, TriggerTimeMs: recent.UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	// The fixture row is from 2023, so retention removes it and the 48h row.
	n, err := s.PurgeLogs(ctx, recent.Add(-24*time.Hour))
	if err != nil || n != 2 {
		t.Fatalf("purge %d %v", n, err)
	}
	if _, err := s.GetLog(ctx, keptRecent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetLog(ctx, logRow.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("fixture log older than retention was kept: %v", err)
	}
}

func TestMapErrForeignKeyDirection(t *testing.T) {
	missing := &pgconn.PgError{
		Code:    "23503",
		Message: `insert or update on table "jobs" violates foreign key constraint "jobs_app_name_fkey"`,
		Detail:  `Key (app_name)=(missing) is not present in table "apps".`,
	}
	if !errors.Is(mapErr(missing), store.ErrInvalidReference) {
		t.Fatalf("insert fk: %v", mapErr(missing))
	}
	inUse := &pgconn.PgError{
		Code:    "23503",
		Message: `update or delete on table "apps" violates foreign key constraint "jobs_app_name_fkey"`,
		Detail:  `Key (app_name)=(billing) is still referenced from table "jobs".`,
	}
	if !errors.Is(mapErr(inUse), store.ErrInUse) || errors.Is(mapErr(inUse), store.ErrInvalidReference) {
		t.Fatalf("delete fk: %v", mapErr(inUse))
	}
	prefixOnly := &pgconn.PgError{Code: "23503", Message: `insert or update on table "jobs" violates foreign key constraint "jobs_app_name_fkey"`}
	if !errors.Is(mapErr(prefixOnly), store.ErrInvalidReference) {
		t.Fatalf("prefix: %v", mapErr(prefixOnly))
	}
}
