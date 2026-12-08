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
	if err := s.UpdateTriggerResult(ctx, logRow.ID, "http://10.0.0.1:9999/", 200, "ok", 3); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateHandleResult(ctx, logRow.ID, 200, "done", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateHandleResult(ctx, logRow.ID, 500, "late", time.Now()); !errors.Is(err, store.ErrTerminal) {
		t.Fatalf("overwrite err %v", err)
	}
	kept, err := s.GetLog(ctx, logRow.ID)
	if err != nil || kept.HandleCode != 200 || kept.HandleMsg != "done" || kept.Attempt != 3 {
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
	if !strings.Contains(handleIdx, "handle_code = 0") || !strings.Contains(triggerIdx, "trigger_code = 0") || !strings.Contains(triggerIdx, "handle_code = 0") {
		t.Fatalf("indexes %s %s", handleIdx, triggerIdx)
	}
	var appIdx string
	if err := s.pool.QueryRow(ctx, `SELECT indexdef FROM pg_indexes WHERE indexname = 'job_logs_app_id_idx'`).Scan(&appIdx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(appIdx, "app_name") {
		t.Fatalf("app index %s", appIdx)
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

func TestPurgeSQLOrdersByTriggerTime(t *testing.T) {
	if !strings.Contains(purgeLogsQuery, "ORDER BY trigger_time ASC") {
		t.Fatal(purgeLogsQuery)
	}
}

func TestSQLFilesAreRegular(t *testing.T) {
	for _, dir := range []string{"sql", "../../../migrations"} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) == 0 {
			t.Fatalf("no sql in %s", dir)
		}
		for _, e := range entries {
			info, err := os.Lstat(dir + "/" + e.Name())
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				t.Fatalf("%s/%s is a symlink", dir, e.Name())
			}
		}
	}
}

func TestMapErrForeignKeyDirection(t *testing.T) {
	// PostgreSQL 16 sets TableName to the FK table (jobs) for both a missing
	// parent and a delete that is still referenced. The sentences below are
	// the zh_CN lc_messages text. Direction uses TableName plus the statement,
	// never the message.
	missing := &pgconn.PgError{
		Code:           "23503",
		TableName:      "jobs",
		ConstraintName: "jobs_app_name_fkey",
		Message:        `对表 "jobs" 的插入或更新违反外键约束 "jobs_app_name_fkey"`,
		Detail:         `键值对 (app_name)=(missing) 没有在表 "apps" 中出现`,
	}
	if !errors.Is(mapErrOp(missing, fkChildWrite), store.ErrInvalidReference) {
		t.Fatalf("insert fk: %v", mapErrOp(missing, fkChildWrite))
	}
	inUse := &pgconn.PgError{
		Code:           "23503",
		TableName:      "jobs",
		ConstraintName: "jobs_app_name_fkey",
		Message:        `对表 "apps" 的更新或删除违反外键约束 "jobs_app_name_fkey"`,
		Detail:         `键值 (app_name)=(billing) 仍然被表 "jobs" 引用`,
	}
	if got := mapErr(inUse); !errors.Is(got, store.ErrInUse) || errors.Is(got, store.ErrInvalidReference) {
		t.Fatalf("delete fk: %v", got)
	}
	// The same TableName on a job write is a missing parent even when the
	// sentence describes a delete. Message text is not the signal.
	if !errors.Is(mapErrOp(inUse, fkChildWrite), store.ErrInvalidReference) {
		t.Fatalf("child write ignored TableName: %v", mapErrOp(inUse, fkChildWrite))
	}
	englishOnly := &pgconn.PgError{Code: "23503", Message: `insert or update on table "jobs" violates foreign key constraint "jobs_app_name_fkey"`}
	if errors.Is(mapErrOp(englishOnly, fkChildWrite), store.ErrInvalidReference) {
		t.Fatal("english message text was treated as a missing parent")
	}
	chineseOnly := &pgconn.PgError{Code: "23503", Message: `对表 "jobs" 的插入或更新违反外键约束 "jobs_app_name_fkey"`, Detail: `键值对 (app_name)=(missing) 没有在表 "apps" 中出现`}
	if errors.Is(mapErrOp(chineseOnly, fkChildWrite), store.ErrInvalidReference) {
		t.Fatal("non-english message text was treated as a missing parent")
	}
	if errors.Is(mapErr(chineseOnly), store.ErrInvalidReference) {
		t.Fatal("delete context treated message text as a missing parent")
	}
}
