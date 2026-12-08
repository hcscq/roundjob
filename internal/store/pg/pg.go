// Package pg stores RoundJob state in PostgreSQL.
package pg

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/roundjob/roundjob/internal/store"
)

//go:embed sql/*.sql
var migrationFS embed.FS

const advisoryLockKey int64 = 7483746001

// Store is a connection pool plus the schema migrator.
type Store struct {
	pool *pgxpool.Pool
}

// Open connects and applies a modest pool size for the admin API plus the scheduler.
func Open(ctx context.Context, databaseURL string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	if cfg.MaxConns < 8 {
		cfg.MaxConns = 16
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect postgres: %w", err)
	}
	return &Store{pool: pool}, nil
}

// Close releases the pool.
func (s *Store) Close() { s.pool.Close() }

// Ping checks the database.
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// Migrate applies embedded SQL files in order. Two replicas can boot together;
// a session advisory lock serializes them. Files are idempotent.
func (s *Store) Migrate(ctx context.Context) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, advisoryLockKey); err != nil {
		return fmt.Errorf("migration lock: %w", err)
	}
	defer func() {
		_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, advisoryLockKey)
	}()
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version TEXT PRIMARY KEY,
		applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
	)`); err != nil {
		return err
	}
	entries, err := migrationFS.ReadDir("sql")
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		if err := s.applyMigration(ctx, conn.Conn(), name); err != nil {
			return err
		}
	}
	return nil
}

// applyMigration runs one SQL file and the schema_migrations insert in a
// single transaction. A failed statement rolls both back, so a later boot retries.
func (s *Store) applyMigration(ctx context.Context, conn *pgx.Conn, name string) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var one int
	err = tx.QueryRow(ctx, `SELECT 1 FROM schema_migrations WHERE version=$1`, name).Scan(&one)
	if err == nil {
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	body, err := migrationFS.ReadFile("sql/" + name)
	if err != nil {
		return err
	}
	for _, stmt := range splitSQL(string(body)) {
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("migration %s: %w", name, err)
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations(version) VALUES ($1)`, name); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// purgeLogsQuery deletes the oldest logs first so a later sweep continues
// from the next trigger_time instead of an arbitrary id order.
const purgeLogsQuery = `DELETE FROM job_logs WHERE id IN (
	SELECT id FROM job_logs WHERE trigger_time < $1 ORDER BY trigger_time ASC, id ASC LIMIT $2
)`

func splitSQL(sql string) []string {
	parts := strings.Split(sql, ";")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			out = append(out, p)
		}
	}
	return out
}

// fkOp is the statement that produced a 23503.
// PostgreSQL sets TableName from errtableconstraint to the table that owns
// the foreign key. For jobs_app_name_fkey that table is jobs both when an
// insert points at a missing app and when DELETE FROM apps is still
// referenced by jobs. lc_messages text cannot tell those apart.
type fkOp int

const (
	// fkRestrict is a parent delete (or any statement that is not a job write).
	// 23503 stays ErrInUse.
	fkRestrict fkOp = iota
	// fkChildWrite is INSERT or UPDATE of jobs. TableName jobs is a missing app.
	fkChildWrite
)

func mapErr(err error) error {
	return mapErrOp(err, fkRestrict)
}

func mapErrOp(err error, op fkOp) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return store.ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return store.ErrConflict
		case "23503":
			if op == fkChildWrite && foreignKeyMissingParent(pgErr) {
				return store.ErrInvalidReference
			}
			return store.ErrInUse
		}
	}
	return err
}

// foreignKeyMissingParent reports a 23503 whose constraint lives on jobs.
// TableName comes from errtableconstraint and does not depend on lc_messages.
// Callers must also pass fkChildWrite: a delete of apps reports the same
// table name, and that case is ErrInUse.
func foreignKeyMissingParent(pgErr *pgconn.PgError) bool {
	if pgErr == nil {
		return false
	}
	return pgErr.TableName == "jobs"
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

func (s *Store) CreateUser(ctx context.Context, username, passwordHash, role string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO users(username, password_hash, role) VALUES ($1,$2,$3)`, username, passwordHash, role)
	return mapErr(err)
}

func (s *Store) GetUser(ctx context.Context, username string) (store.User, error) {
	var u store.User
	err := s.pool.QueryRow(ctx, `SELECT id, username, password_hash, role, created_at, updated_at FROM users WHERE username=$1`, username).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &u.CreatedAt, &u.UpdatedAt)
	return u, mapErr(err)
}

func scanUser(row pgx.Row) (store.User, error) {
	var u store.User
	err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &u.CreatedAt, &u.UpdatedAt)
	return u, err
}

func (s *Store) GetUserByID(ctx context.Context, id int64) (store.User, error) {
	u, err := scanUser(s.pool.QueryRow(ctx, `SELECT id, username, password_hash, role, created_at, updated_at FROM users WHERE id=$1`, id))
	return u, mapErr(err)
}

func (s *Store) ListUsers(ctx context.Context) ([]store.User, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, username, password_hash, role, created_at, updated_at FROM users ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) UpdateUser(ctx context.Context, id int64, passwordHash, role string) (store.User, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return store.User{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	cur, err := scanUser(tx.QueryRow(ctx, `SELECT id, username, password_hash, role, created_at, updated_at FROM users WHERE id=$1 FOR UPDATE`, id))
	if err != nil {
		return store.User{}, mapErr(err)
	}
	if cur.Role == "ADMIN" && role != "ADMIN" {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE role='ADMIN'`).Scan(&n); err != nil {
			return store.User{}, err
		}
		if n <= 1 {
			return store.User{}, store.ErrLastAdmin
		}
	}
	hash := passwordHash
	if hash == "" {
		hash = cur.PasswordHash
	}
	u, err := scanUser(tx.QueryRow(ctx, `UPDATE users SET password_hash=$2, role=$3, updated_at=now() WHERE id=$1
		RETURNING id, username, password_hash, role, created_at, updated_at`, id, hash, role))
	if err != nil {
		return store.User{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return store.User{}, err
	}
	return u, nil
}

func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var role string
	err = tx.QueryRow(ctx, `SELECT role FROM users WHERE id=$1 FOR UPDATE`, id).Scan(&role)
	if err != nil {
		return mapErr(err)
	}
	if role == "ADMIN" {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE role='ADMIN'`).Scan(&n); err != nil {
			return err
		}
		if n <= 1 {
			return store.ErrLastAdmin
		}
	}
	tag, err := tx.Exec(ctx, `DELETE FROM users WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return store.ErrNotFound
	}
	return tx.Commit(ctx)
}

func (s *Store) HasPermission(ctx context.Context, role, permission string) (bool, error) {
	var one int
	err := s.pool.QueryRow(ctx, `SELECT 1 FROM role_permissions WHERE role=$1 AND (permission=$2 OR permission='*') LIMIT 1`, role, permission).Scan(&one)
	if errors.Is(mapErr(err), store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) CreateApp(ctx context.Context, a store.App) (store.App, error) {
	err := s.pool.QueryRow(ctx, `INSERT INTO apps(app_name, title, address_type, address_list, sort_order, trigger_path)
		VALUES ($1,$2,$3,$4,$5,$6)
		RETURNING id, created_at, updated_at`, a.AppName, a.Title, a.AddressType, a.AddressList, a.SortOrder, a.TriggerPath).
		Scan(&a.ID, &a.CreatedAt, &a.UpdatedAt)
	return a, mapErr(err)
}

func (s *Store) UpdateApp(ctx context.Context, a store.App) (store.App, error) {
	err := s.pool.QueryRow(ctx, `UPDATE apps SET title=$2, address_type=$3, address_list=$4, sort_order=$5, trigger_path=$6, updated_at=now()
		WHERE app_name=$1 RETURNING id, created_at, updated_at`, a.AppName, a.Title, a.AddressType, a.AddressList, a.SortOrder, a.TriggerPath).
		Scan(&a.ID, &a.CreatedAt, &a.UpdatedAt)
	return a, mapErr(err)
}

func (s *Store) DeleteApp(ctx context.Context, name string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM apps WHERE app_name=$1`, name)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (s *Store) GetApp(ctx context.Context, name string) (store.App, error) {
	var a store.App
	err := s.pool.QueryRow(ctx, `SELECT id, app_name, title, address_type, address_list, sort_order, trigger_path, created_at, updated_at FROM apps WHERE app_name=$1`, name).
		Scan(&a.ID, &a.AppName, &a.Title, &a.AddressType, &a.AddressList, &a.SortOrder, &a.TriggerPath, &a.CreatedAt, &a.UpdatedAt)
	return a, mapErr(err)
}

func (s *Store) ListApps(ctx context.Context) ([]store.App, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, app_name, title, address_type, address_list, sort_order, trigger_path, created_at, updated_at FROM apps ORDER BY sort_order, app_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.App
	for rows.Next() {
		var a store.App
		if err := rows.Scan(&a.ID, &a.AppName, &a.Title, &a.AddressType, &a.AddressList, &a.SortOrder, &a.TriggerPath, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

const jobCols = `id, app_name, job_desc, cron, route_strategy, block_strategy, executor_handler, executor_param, executor_timeout, fail_retry_count, glue_type, misfire_strategy, enabled, author, alarm_email, created_at, updated_at`

func scanJob(row pgx.Row) (store.Job, error) {
	var j store.Job
	err := row.Scan(&j.ID, &j.AppName, &j.JobDesc, &j.Cron, &j.RouteStrategy, &j.BlockStrategy, &j.ExecutorHandler, &j.ExecutorParam, &j.ExecutorTimeout, &j.FailRetryCount, &j.GlueType, &j.MisfireStrategy, &j.Enabled, &j.Author, &j.AlarmEmail, &j.CreatedAt, &j.UpdatedAt)
	return j, err
}

func (s *Store) CreateJob(ctx context.Context, j store.Job) (store.Job, error) {
	row := s.pool.QueryRow(ctx, `INSERT INTO jobs(app_name, job_desc, cron, route_strategy, block_strategy, executor_handler, executor_param, executor_timeout, fail_retry_count, glue_type, misfire_strategy, enabled, author, alarm_email)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		RETURNING `+jobCols,
		j.AppName, j.JobDesc, j.Cron, j.RouteStrategy, j.BlockStrategy, j.ExecutorHandler, j.ExecutorParam, j.ExecutorTimeout, j.FailRetryCount, j.GlueType, j.MisfireStrategy, j.Enabled, j.Author, j.AlarmEmail)
	out, err := scanJob(row)
	return out, mapErrOp(err, fkChildWrite)
}

func (s *Store) UpdateJob(ctx context.Context, j store.Job) (store.Job, error) {
	row := s.pool.QueryRow(ctx, `UPDATE jobs SET app_name=$2, job_desc=$3, cron=$4, route_strategy=$5, block_strategy=$6, executor_handler=$7, executor_param=$8, executor_timeout=$9, fail_retry_count=$10, glue_type=$11, misfire_strategy=$12, enabled=$13, author=$14, alarm_email=$15, updated_at=now()
		WHERE id=$1 RETURNING `+jobCols,
		j.ID, j.AppName, j.JobDesc, j.Cron, j.RouteStrategy, j.BlockStrategy, j.ExecutorHandler, j.ExecutorParam, j.ExecutorTimeout, j.FailRetryCount, j.GlueType, j.MisfireStrategy, j.Enabled, j.Author, j.AlarmEmail)
	out, err := scanJob(row)
	return out, mapErrOp(err, fkChildWrite)
}

func (s *Store) DeleteJob(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM jobs WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (s *Store) GetJob(ctx context.Context, id int64) (store.Job, error) {
	out, err := scanJob(s.pool.QueryRow(ctx, `SELECT `+jobCols+` FROM jobs WHERE id=$1`, id))
	return out, mapErr(err)
}

func (s *Store) ListJobs(ctx context.Context, appName string, page, pageSize int) ([]store.Job, int, error) {
	page, pageSize = normPage(page, pageSize)
	var total int
	var err error
	if appName == "" {
		err = s.pool.QueryRow(ctx, `SELECT count(*) FROM jobs`).Scan(&total)
	} else {
		err = s.pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE app_name=$1`, appName).Scan(&total)
	}
	if err != nil {
		return nil, 0, err
	}
	var rows pgx.Rows
	if appName == "" {
		rows, err = s.pool.Query(ctx, `SELECT `+jobCols+` FROM jobs ORDER BY id DESC LIMIT $1 OFFSET $2`, pageSize, (page-1)*pageSize)
	} else {
		rows, err = s.pool.Query(ctx, `SELECT `+jobCols+` FROM jobs WHERE app_name=$1 ORDER BY id DESC LIMIT $2 OFFSET $3`, appName, pageSize, (page-1)*pageSize)
	}
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []store.Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, j)
	}
	if out == nil {
		out = []store.Job{}
	}
	return out, total, rows.Err()
}

func (s *Store) ListEnabledJobs(ctx context.Context) ([]store.Job, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+jobCols+` FROM jobs WHERE enabled ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *Store) SetJobEnabled(ctx context.Context, id int64, enabled bool) error {
	tag, err := s.pool.Exec(ctx, `UPDATE jobs SET enabled=$2, updated_at=now() WHERE id=$1`, id, enabled)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return store.ErrNotFound
	}
	return nil
}

const logCols = `id, job_id, app_name, executor_address, executor_handler, executor_param, executor_timeout, trigger_time, trigger_time_ms, trigger_code, trigger_msg, handle_time, handle_code, handle_msg, route_strategy, attempt, created_at`

func scanLog(row pgx.Row) (store.JobLog, error) {
	var l store.JobLog
	err := row.Scan(&l.ID, &l.JobID, &l.AppName, &l.ExecutorAddress, &l.ExecutorHandler, &l.ExecutorParam, &l.ExecutorTimeout, &l.TriggerTime, &l.TriggerTimeMs, &l.TriggerCode, &l.TriggerMsg, &l.HandleTime, &l.HandleCode, &l.HandleMsg, &l.RouteStrategy, &l.Attempt, &l.CreatedAt)
	return l, err
}

func (s *Store) InsertLog(ctx context.Context, l store.JobLog) (store.JobLog, error) {
	if l.Attempt == 0 {
		l.Attempt = 1
	}
	row := s.pool.QueryRow(ctx, `INSERT INTO job_logs(job_id, app_name, executor_address, executor_handler, executor_param, executor_timeout, trigger_time, trigger_time_ms, trigger_code, trigger_msg, handle_code, handle_msg, route_strategy, attempt)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		RETURNING `+logCols,
		l.JobID, l.AppName, l.ExecutorAddress, l.ExecutorHandler, l.ExecutorParam, l.ExecutorTimeout, l.TriggerTime, l.TriggerTimeMs, l.TriggerCode, l.TriggerMsg, l.HandleCode, l.HandleMsg, l.RouteStrategy, l.Attempt)
	out, err := scanLog(row)
	return out, mapErr(err)
}

func (s *Store) UpdateTriggerResult(ctx context.Context, id int64, address string, code int, msg string, attempt int) error {
	if attempt < 1 {
		attempt = 1
	}
	tag, err := s.pool.Exec(ctx, `UPDATE job_logs SET executor_address=$2, trigger_code=$3, trigger_msg=$4, attempt=$5 WHERE id=$1`, id, address, code, msg, attempt)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (s *Store) UpdateHandleResult(ctx context.Context, id int64, code int, msg string, when time.Time) error {
	tag, err := s.pool.Exec(ctx, `UPDATE job_logs SET handle_code=$2, handle_msg=$3, handle_time=$4 WHERE id=$1 AND handle_code=0`, id, code, msg, when)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	var current int
	err = s.pool.QueryRow(ctx, `SELECT handle_code FROM job_logs WHERE id=$1`, id).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.ErrNotFound
	}
	if err != nil {
		return err
	}
	if current != 0 {
		return store.ErrTerminal
	}
	return fmt.Errorf("handle result for log %d was not stored", id)
}

func (s *Store) GetLog(ctx context.Context, id int64) (store.JobLog, error) {
	out, err := scanLog(s.pool.QueryRow(ctx, `SELECT `+logCols+` FROM job_logs WHERE id=$1`, id))
	return out, mapErr(err)
}

func (s *Store) ListLogs(ctx context.Context, f store.LogFilter) ([]store.JobLog, int, error) {
	f.Page, f.PageSize = normPage(f.Page, f.PageSize)
	where := []string{"TRUE"}
	args := []any{}
	add := func(expr string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(expr, len(args)))
	}
	if f.JobID > 0 {
		add("job_id=$%d", f.JobID)
	}
	if f.AppName != "" {
		add("app_name=$%d", f.AppName)
	}
	if f.TriggerCode != nil {
		add("trigger_code=$%d", *f.TriggerCode)
	}
	if f.HandleCode != nil {
		add("handle_code=$%d", *f.HandleCode)
	}
	clause := strings.Join(where, " AND ")
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM job_logs WHERE `+clause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, f.PageSize, (f.Page-1)*f.PageSize)
	limit := fmt.Sprintf(" ORDER BY id DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	rows, err := s.pool.Query(ctx, `SELECT `+logCols+` FROM job_logs WHERE `+clause+limit, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []store.JobLog{}
	for rows.Next() {
		l, err := scanLog(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, l)
	}
	return out, total, rows.Err()
}

func (s *Store) MarkTimeouts(ctx context.Context, now, staleBefore time.Time) ([]store.JobLog, []store.JobLog, error) {
	timedOut, err := s.collectLogs(ctx, `UPDATE job_logs
		SET handle_code=502, handle_msg='execution timeout', handle_time=$1
		WHERE handle_code=0 AND trigger_code=200 AND executor_timeout>0
		  AND trigger_time < $1
		  AND trigger_time + (executor_timeout * interval '1 second') < $1
		RETURNING `+logCols, now)
	if err != nil {
		return nil, nil, err
	}
	stale, err := s.collectLogs(ctx, `UPDATE job_logs
		SET trigger_code=500, trigger_msg=CASE WHEN trigger_msg='' THEN 'trigger interrupted' ELSE trigger_msg END
		WHERE trigger_code=0 AND handle_code=0 AND trigger_time < $1
		RETURNING `+logCols, staleBefore)
	if err != nil {
		return timedOut, nil, err
	}
	return timedOut, stale, nil
}

func (s *Store) collectLogs(ctx context.Context, query string, arg time.Time) ([]store.JobLog, error) {
	rows, err := s.pool.Query(ctx, query, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.JobLog{}
	for rows.Next() {
		l, err := scanLog(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// PurgeLogs deletes a bounded batch of logs older than before.
// Five batches of 1000 keep one sweep from holding a long row lock.
// A later sweep continues with the next ids.
func (s *Store) PurgeLogs(ctx context.Context, before time.Time) (int, error) {
	const batch = 1000
	const maxBatches = 5
	total := 0
	for i := 0; i < maxBatches; i++ {
		tag, err := s.pool.Exec(ctx, purgeLogsQuery, before, batch)
		if err != nil {
			return total, err
		}
		n := int(tag.RowsAffected())
		total += n
		if n < batch {
			break
		}
	}
	return total, nil
}

func (s *Store) Stats(ctx context.Context, since time.Time) (store.Stats, error) {
	var st store.Stats
	err := s.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM apps),
		(SELECT count(*) FROM jobs),
		(SELECT count(*) FROM jobs WHERE enabled),
		(SELECT count(*) FROM job_logs WHERE trigger_time >= $1),
		(SELECT count(*) FROM job_logs WHERE trigger_time >= $1 AND (trigger_code >= 500 OR handle_code >= 500))`, since).
		Scan(&st.Apps, &st.Jobs, &st.EnabledJobs, &st.Triggers24h, &st.Failures24h)
	return st, err
}

func (s *Store) CreateCluster(ctx context.Context, c store.Cluster) (store.Cluster, error) {
	err := s.pool.QueryRow(ctx, `INSERT INTO k8s_clusters(name, api_server, kubeconfig_path, in_cluster, namespace_allowlist)
		VALUES ($1,$2,$3,$4,$5) RETURNING id, created_at, updated_at`,
		c.Name, c.APIServer, c.KubeconfigPath, c.InCluster, c.NamespaceAllowlist).Scan(&c.ID, &c.CreatedAt, &c.UpdatedAt)
	return c, mapErr(err)
}

func (s *Store) UpdateCluster(ctx context.Context, c store.Cluster) (store.Cluster, error) {
	err := s.pool.QueryRow(ctx, `UPDATE k8s_clusters SET name=$2, api_server=$3, kubeconfig_path=$4, in_cluster=$5, namespace_allowlist=$6, updated_at=now()
		WHERE id=$1 RETURNING created_at, updated_at`,
		c.ID, c.Name, c.APIServer, c.KubeconfigPath, c.InCluster, c.NamespaceAllowlist).Scan(&c.CreatedAt, &c.UpdatedAt)
	return c, mapErr(err)
}

func (s *Store) DeleteCluster(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM k8s_clusters WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return store.ErrNotFound
	}
	return nil
}

func scanCluster(row pgx.Row) (store.Cluster, error) {
	var c store.Cluster
	err := row.Scan(&c.ID, &c.Name, &c.APIServer, &c.KubeconfigPath, &c.InCluster, &c.NamespaceAllowlist, &c.CreatedAt, &c.UpdatedAt)
	return c, err
}

func (s *Store) GetCluster(ctx context.Context, id int64) (store.Cluster, error) {
	c, err := scanCluster(s.pool.QueryRow(ctx, `SELECT id, name, api_server, kubeconfig_path, in_cluster, namespace_allowlist, created_at, updated_at FROM k8s_clusters WHERE id=$1`, id))
	return c, mapErr(err)
}

func (s *Store) GetClusterByName(ctx context.Context, name string) (store.Cluster, error) {
	c, err := scanCluster(s.pool.QueryRow(ctx, `SELECT id, name, api_server, kubeconfig_path, in_cluster, namespace_allowlist, created_at, updated_at FROM k8s_clusters WHERE name=$1`, name))
	return c, mapErr(err)
}

func (s *Store) ListClusters(ctx context.Context) ([]store.Cluster, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, api_server, kubeconfig_path, in_cluster, namespace_allowlist, created_at, updated_at FROM k8s_clusters ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.Cluster{}
	for rows.Next() {
		c, err := scanCluster(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// UpsertClusterByName inserts the row when name is new.
// ON CONFLICT DO NOTHING keeps a console edit across restarts. A conflict
// returns no row from this statement; the following read sees the committed
// winner. Doing that in a second statement matters under READ COMMITTED: a
// SELECT in the same snapshot as the insert can miss the other replica's row.
func (s *Store) UpsertClusterByName(ctx context.Context, c store.Cluster) (store.Cluster, error) {
	out, err := scanCluster(s.pool.QueryRow(ctx, `INSERT INTO k8s_clusters(name, api_server, kubeconfig_path, in_cluster, namespace_allowlist)
		VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (name) DO NOTHING
		RETURNING id, name, api_server, kubeconfig_path, in_cluster, namespace_allowlist, created_at, updated_at`,
		c.Name, c.APIServer, c.KubeconfigPath, c.InCluster, c.NamespaceAllowlist))
	if err == nil {
		return out, nil
	}
	mapped := mapErr(err)
	if !errors.Is(mapped, store.ErrNotFound) {
		return store.Cluster{}, mapped
	}
	return s.GetClusterByName(ctx, c.Name)
}

func normPage(page, pageSize int) (int, int) {
	return store.NormalizePage(page, pageSize)
}
