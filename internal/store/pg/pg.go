// Package pg stores RoundJob state in PostgreSQL.
package pg

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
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

// NewFromPool wraps an existing pgxpool.Pool.
func NewFromPool(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// Close releases the pool.
func (s *Store) Close() { s.pool.Close() }

// Pool returns the underlying pgx connection pool.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// Ping checks the database.
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// Migrate applies embedded SQL files in order. Two replicas can boot together;
// a session advisory lock serializes them. Files are idempotent.
func (s *Store) Migrate(ctx context.Context) error {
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
	var scripts []migrationScript
	for _, name := range names {
		body, err := migrationFS.ReadFile("sql/" + name)
		if err != nil {
			return err
		}
		scripts = append(scripts, migrationScript{version: name, sql: string(body)})
	}
	return s.applyMigrations(ctx, scripts)
}

// MigratePlugins applies plugin-owned migrations under the same advisory lock,
// recording each applied entry in schema_migrations as "plugin:{id}:{version}".
func (s *Store) MigratePlugins(ctx context.Context, migrations []store.PluginMigration) error {
	if len(migrations) == 0 {
		return nil
	}
	sorted := append([]store.PluginMigration(nil), migrations...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].PluginID == sorted[j].PluginID {
			return sorted[i].Version < sorted[j].Version
		}
		return sorted[i].PluginID < sorted[j].PluginID
	})
	scripts := make([]migrationScript, 0, len(sorted))
	for _, m := range sorted {
		if strings.TrimSpace(m.PluginID) == "" || strings.TrimSpace(m.Version) == "" {
			return fmt.Errorf("plugin migration requires non-empty pluginId and version")
		}
		scripts = append(scripts, migrationScript{
			version: fmt.Sprintf("plugin:%s:%s", m.PluginID, m.Version),
			sql:     m.SQL,
		})
	}
	return s.applyMigrations(ctx, scripts)
}

type migrationScript struct {
	version string
	sql     string
}

func (s *Store) applyMigrations(ctx context.Context, scripts []migrationScript) error {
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
	for _, sc := range scripts {
		var one int
		err := conn.QueryRow(ctx, `SELECT 1 FROM schema_migrations WHERE version=$1`, sc.version).Scan(&one)
		if err == nil {
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return fmt.Errorf("migration %s begin: %w", sc.version, err)
		}
		for _, stmt := range splitSQL(sc.sql) {
			if _, err := tx.Exec(ctx, stmt); err != nil {
				_ = tx.Rollback(ctx)
				return fmt.Errorf("migration %s: %w", sc.version, err)
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations(version) VALUES ($1)`, sc.version); err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("migration %s commit: %w", sc.version, err)
		}
	}
	return nil
}

// splitSQL splits SQL scripts on top-level semicolons, ignoring semicolons inside
// single-quoted string literals, -- line comments, /* */ block comments, and $tag$ dollar-quoted blocks.
func splitSQL(sql string) []string {
	var out []string
	var buf strings.Builder
	inSingle := false
	inLineComment := false
	inBlockComment := false
	dollarTag := ""

	flush := func() {
		s := strings.TrimSpace(buf.String())
		if s != "" {
			out = append(out, s)
		}
		buf.Reset()
	}

	for i := 0; i < len(sql); i++ {
		ch := sql[i]
		if inLineComment {
			buf.WriteByte(ch)
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			buf.WriteByte(ch)
			if ch == '*' && i+1 < len(sql) && sql[i+1] == '/' {
				buf.WriteByte('/')
				i++
				inBlockComment = false
			}
			continue
		}
		if dollarTag != "" {
			if strings.HasPrefix(sql[i:], dollarTag) {
				buf.WriteString(dollarTag)
				i += len(dollarTag) - 1
				dollarTag = ""
				continue
			}
			buf.WriteByte(ch)
			continue
		}
		if inSingle {
			buf.WriteByte(ch)
			if ch == '\'' {
				if i+1 < len(sql) && sql[i+1] == '\'' {
					buf.WriteByte('\'')
					i++
				} else {
					inSingle = false
				}
			}
			continue
		}
		if ch == '-' && i+1 < len(sql) && sql[i+1] == '-' {
			inLineComment = true
			buf.WriteString("--")
			i++
			continue
		}
		if ch == '/' && i+1 < len(sql) && sql[i+1] == '*' {
			inBlockComment = true
			buf.WriteString("/*")
			i++
			continue
		}
		if ch == '\'' {
			inSingle = true
			buf.WriteByte(ch)
			continue
		}
		if ch == '$' {
			if tag, ok := matchDollarTag(sql[i:]); ok {
				dollarTag = tag
				buf.WriteString(tag)
				i += len(tag) - 1
				continue
			}
		}
		if ch == ';' {
			flush()
			continue
		}
		buf.WriteByte(ch)
	}
	flush()
	return out
}

func matchDollarTag(s string) (string, bool) {
	if len(s) < 2 || s[0] != '$' {
		return "", false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c == '$' {
			return s[:i+1], true
		}
		if i == 1 && (c >= '0' && c <= '9') {
			return "", false
		}
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_') {
			return "", false
		}
	}
	return "", false
}

func mapErr(err error) error {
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
			return store.ErrInUse
		}
	}
	return err
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

const userCols = `id, username, password_hash, role, provider, COALESCE(external_subject, ''), display_name, is_active, created_at, updated_at`

func scanUser(row pgx.Row) (store.User, error) {
	var u store.User
	err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &u.Provider, &u.ExternalSubject, &u.DisplayName, &u.IsActive, &u.CreatedAt, &u.UpdatedAt)
	return u, err
}

func (s *Store) CreateUser(ctx context.Context, username, passwordHash, role string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO users(username, password_hash, role, provider, is_active) VALUES ($1,$2,$3,'local',TRUE)`, username, passwordHash, role)
	return mapErr(err)
}

func (s *Store) GetUser(ctx context.Context, username string) (store.User, error) {
	u, err := scanUser(s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE username=$1`, username))
	return u, mapErr(err)
}

func (s *Store) GetUserByID(ctx context.Context, id int64) (store.User, error) {
	u, err := scanUser(s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id=$1`, id))
	return u, mapErr(err)
}

func (s *Store) GetUserByIdentity(ctx context.Context, provider, subject string) (store.User, error) {
	p := strings.TrimSpace(provider)
	if p == "" {
		p = "local"
	}
	sub := strings.TrimSpace(subject)
	if p == "local" {
		u, err := scanUser(s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE provider='local' AND username=$1`, sub))
		return u, mapErr(err)
	}
	u, err := scanUser(s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE provider=$1 AND external_subject=$2`, p, sub))
	return u, mapErr(err)
}

func (s *Store) ListUsers(ctx context.Context) ([]store.User, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+userCols+` FROM users ORDER BY id`)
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

func (s *Store) UpdateUserRoleAndStatus(ctx context.Context, id int64, role string, isActive bool) (store.User, error) {
	u, err := scanUser(s.pool.QueryRow(ctx,
		`UPDATE users SET role=$2, is_active=$3, updated_at=now() WHERE id=$1 RETURNING `+userCols,
		id, strings.ToUpper(strings.TrimSpace(role)), isActive))
	return u, mapErr(err)
}

func (s *Store) UpsertExternalUser(ctx context.Context, provider, externalSub, username, displayName, defaultRole string) (store.User, error) {
	p := strings.TrimSpace(provider)
	sub := strings.TrimSpace(externalSub)
	if p == "" || sub == "" {
		return store.User{}, fmt.Errorf("provider and externalSub are required")
	}
	u, err := scanUser(s.pool.QueryRow(ctx,
		`UPDATE users SET display_name=$3, updated_at=now() WHERE provider=$1 AND external_subject=$2 RETURNING `+userCols,
		p, sub, displayName))
	if err == nil {
		return u, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return store.User{}, mapErr(err)
	}

	role := strings.ToUpper(strings.TrimSpace(defaultRole))
	if role == "" {
		role = "PENDING"
	}
	cand := strings.TrimSpace(username)
	if cand == "" {
		cand = p + ":" + sub
	}
	var one int
	if err := s.pool.QueryRow(ctx, `SELECT 1 FROM users WHERE username=$1`, cand).Scan(&one); err == nil {
		sum := sha256.Sum256([]byte(p + ":" + sub))
		cand = cand + "_" + hex.EncodeToString(sum[:4])
	}
	u, err = scanUser(s.pool.QueryRow(ctx, `INSERT INTO users(username, password_hash, role, provider, external_subject, display_name, is_active)
		VALUES ($1,'',$2,$3,$4,$5,TRUE)
		ON CONFLICT (provider, external_subject) WHERE external_subject IS NOT NULL AND external_subject <> ''
		DO UPDATE SET display_name=EXCLUDED.display_name, updated_at=now()
		RETURNING `+userCols,
		cand, role, p, sub, displayName))
	return u, mapErr(err)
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

const appCols = `id, app_name, title, executor_type, address_type, address_list, sort_order, created_at, updated_at`

func scanApp(row pgx.Row) (store.App, error) {
	var a store.App
	err := row.Scan(&a.ID, &a.AppName, &a.Title, &a.ExecutorType, &a.AddressType, &a.AddressList, &a.SortOrder, &a.CreatedAt, &a.UpdatedAt)
	return a, err
}

func (s *Store) CreateApp(ctx context.Context, a store.App) (store.App, error) {
	a.ExecutorType = store.EffectiveExecutorType(a.ExecutorType)
	out, err := scanApp(s.pool.QueryRow(ctx, `INSERT INTO apps(app_name, title, executor_type, address_type, address_list, sort_order)
		VALUES ($1,$2,$3,$4,$5,$6)
		RETURNING `+appCols, a.AppName, a.Title, a.ExecutorType, a.AddressType, a.AddressList, a.SortOrder))
	return out, mapErr(err)
}

func (s *Store) UpdateApp(ctx context.Context, a store.App) (store.App, error) {
	a.ExecutorType = store.EffectiveExecutorType(a.ExecutorType)
	out, err := scanApp(s.pool.QueryRow(ctx, `UPDATE apps SET title=$2, executor_type=$3, address_type=$4, address_list=$5, sort_order=$6, updated_at=now()
		WHERE app_name=$1 RETURNING `+appCols, a.AppName, a.Title, a.ExecutorType, a.AddressType, a.AddressList, a.SortOrder))
	return out, mapErr(err)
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
	out, err := scanApp(s.pool.QueryRow(ctx, `SELECT `+appCols+` FROM apps WHERE app_name=$1`, name))
	return out, mapErr(err)
}

func (s *Store) ListApps(ctx context.Context) ([]store.App, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+appCols+` FROM apps ORDER BY sort_order, app_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.App
	for rows.Next() {
		a, err := scanApp(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

const jobCols = `id, app_name, executor_type, job_desc, cron, route_strategy, block_strategy, executor_handler, executor_param, executor_timeout, fail_retry_count, glue_type, misfire_strategy, params_schema, policy_json, enabled, author, alarm_email, created_at, updated_at`

func scanJob(row pgx.Row) (store.Job, error) {
	var j store.Job
	var ps, pj []byte
	err := row.Scan(&j.ID, &j.AppName, &j.ExecutorType, &j.JobDesc, &j.Cron, &j.RouteStrategy, &j.BlockStrategy, &j.ExecutorHandler, &j.ExecutorParam, &j.ExecutorTimeout, &j.FailRetryCount, &j.GlueType, &j.MisfireStrategy, &ps, &pj, &j.Enabled, &j.Author, &j.AlarmEmail, &j.CreatedAt, &j.UpdatedAt)
	j.ParamsSchema = ps
	j.PolicyJSON = pj
	return j, err
}

func (s *Store) resolveJobExecutorType(ctx context.Context, appName, execType string) (string, error) {
	et := strings.TrimSpace(execType)
	if et != "" {
		return et, nil
	}
	app, err := s.GetApp(ctx, appName)
	if err != nil {
		return "", err
	}
	return store.EffectiveExecutorType(app.ExecutorType), nil
}

func (s *Store) CreateJob(ctx context.Context, j store.Job) (store.Job, error) {
	et, err := s.resolveJobExecutorType(ctx, j.AppName, j.ExecutorType)
	if err != nil {
		return store.Job{}, err
	}
	row := s.pool.QueryRow(ctx, `INSERT INTO jobs(app_name, executor_type, job_desc, cron, route_strategy, block_strategy, executor_handler, executor_param, executor_timeout, fail_retry_count, glue_type, misfire_strategy, params_schema, policy_json, enabled, author, alarm_email)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13::jsonb,$14::jsonb,$15,$16,$17)
		RETURNING `+jobCols,
		j.AppName, et, j.JobDesc, j.Cron, j.RouteStrategy, j.BlockStrategy, j.ExecutorHandler, j.ExecutorParam, j.ExecutorTimeout, j.FailRetryCount, j.GlueType, j.MisfireStrategy, nonEmptyJSON(j.ParamsSchema, "{}"), nonEmptyJSON(j.PolicyJSON, "{}"), j.Enabled, j.Author, j.AlarmEmail)
	out, err := scanJob(row)
	return out, mapErr(err)
}

func (s *Store) UpdateJob(ctx context.Context, j store.Job) (store.Job, error) {
	et, err := s.resolveJobExecutorType(ctx, j.AppName, j.ExecutorType)
	if err != nil {
		return store.Job{}, err
	}
	row := s.pool.QueryRow(ctx, `UPDATE jobs SET app_name=$2, executor_type=$3, job_desc=$4, cron=$5, route_strategy=$6, block_strategy=$7, executor_handler=$8, executor_param=$9, executor_timeout=$10, fail_retry_count=$11, glue_type=$12, misfire_strategy=$13, params_schema=$14::jsonb, policy_json=$15::jsonb, enabled=$16, author=$17, alarm_email=$18, updated_at=now()
		WHERE id=$1 RETURNING `+jobCols,
		j.ID, j.AppName, et, j.JobDesc, j.Cron, j.RouteStrategy, j.BlockStrategy, j.ExecutorHandler, j.ExecutorParam, j.ExecutorTimeout, j.FailRetryCount, j.GlueType, j.MisfireStrategy, nonEmptyJSON(j.ParamsSchema, "{}"), nonEmptyJSON(j.PolicyJSON, "{}"), j.Enabled, j.Author, j.AlarmEmail)
	out, err := scanJob(row)
	return out, mapErr(err)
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

const logCols = `id, job_id, app_name, executor_type, triggered_by, executor_address, executor_handler, executor_param, executor_timeout, trigger_time, trigger_time_ms, trigger_code, trigger_msg, handle_time, handle_code, handle_msg, route_strategy, attempt, created_at`

func scanLog(row pgx.Row) (store.JobLog, error) {
	var l store.JobLog
	err := row.Scan(&l.ID, &l.JobID, &l.AppName, &l.ExecutorType, &l.TriggeredBy, &l.ExecutorAddress, &l.ExecutorHandler, &l.ExecutorParam, &l.ExecutorTimeout, &l.TriggerTime, &l.TriggerTimeMs, &l.TriggerCode, &l.TriggerMsg, &l.HandleTime, &l.HandleCode, &l.HandleMsg, &l.RouteStrategy, &l.Attempt, &l.CreatedAt)
	return l, err
}

func (s *Store) InsertLog(ctx context.Context, l store.JobLog) (store.JobLog, error) {
	if l.Attempt == 0 {
		l.Attempt = 1
	}
	l.ExecutorType = store.EffectiveExecutorType(l.ExecutorType)
	if strings.TrimSpace(l.TriggeredBy) == "" {
		l.TriggeredBy = "scheduler"
	}
	row := s.pool.QueryRow(ctx, `INSERT INTO job_logs(job_id, app_name, executor_type, triggered_by, executor_address, executor_handler, executor_param, executor_timeout, trigger_time, trigger_time_ms, trigger_code, trigger_msg, handle_code, handle_msg, route_strategy, attempt)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
		RETURNING `+logCols,
		l.JobID, l.AppName, l.ExecutorType, l.TriggeredBy, l.ExecutorAddress, l.ExecutorHandler, l.ExecutorParam, l.ExecutorTimeout, l.TriggerTime.UTC(), l.TriggerTimeMs, l.TriggerCode, l.TriggerMsg, l.HandleCode, l.HandleMsg, l.RouteStrategy, l.Attempt)
	out, err := scanLog(row)
	return out, mapErr(err)
}

func (s *Store) UpdateTriggerResult(ctx context.Context, id int64, address string, code int, msg string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE job_logs SET executor_address=$2, trigger_code=$3, trigger_msg=$4 WHERE id=$1`, id, address, code, msg)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (s *Store) UpdateHandleResult(ctx context.Context, id int64, code int, msg string, when time.Time) error {
	tag, err := s.pool.Exec(ctx, `UPDATE job_logs SET handle_code=$2, handle_msg=$3, handle_time=$4 WHERE id=$1`, id, code, msg, when)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return store.ErrNotFound
	}
	return nil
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
	if f.StartTime != nil {
		add("trigger_time >= $%d", f.StartTime.UTC())
	}
	if f.EndTime != nil {
		add("trigger_time <= $%d", f.EndTime.UTC())
	}
	switch f.Status {
	case "failed":
		where = append(where, "(trigger_code NOT IN (0, 200) OR handle_code NOT IN (0, 200))")
	case "success":
		where = append(where, "(trigger_code = 200 AND handle_code = 200)")
	case "running":
		where = append(where, "(trigger_code IN (0, 200) AND handle_code = 0)")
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

func (s *Store) MarkTimeouts(ctx context.Context, now, staleBefore time.Time) (int, int, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE job_logs
		SET handle_code=502, handle_msg='execution timeout', handle_time=$1
		WHERE handle_code=0 AND trigger_code=200 AND executor_timeout>0
		  AND trigger_time + (executor_timeout * interval '1 second') < $1`, now)
	if err != nil {
		return 0, 0, err
	}
	stale, err := s.pool.Exec(ctx, `UPDATE job_logs
		SET trigger_code=500, trigger_msg=CASE WHEN trigger_msg='' THEN 'trigger interrupted' ELSE trigger_msg END
		WHERE trigger_code=0 AND trigger_time < $1`, staleBefore)
	if err != nil {
		return int(tag.RowsAffected()), 0, err
	}
	return int(tag.RowsAffected()), int(stale.RowsAffected()), nil
}

func (s *Store) CountActiveJobLogs(ctx context.Context, jobID int64) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM job_logs WHERE job_id=$1 AND handle_code=0 AND trigger_code IN (0, 200)`, jobID).Scan(&n)
	return n, err
}

func (s *Store) ListActiveLogsByExecutorType(ctx context.Context, executorType string) ([]store.JobLog, error) {
	et := store.EffectiveExecutorType(executorType)
	rows, err := s.pool.Query(ctx, `SELECT `+logCols+` FROM job_logs WHERE executor_type=$1 AND trigger_code=200 AND handle_code=0 ORDER BY id ASC LIMIT 1000`, et)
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

const grantCols = `id, provider, subject, plugin_id, app_pattern, job_pattern, actions, param_bounds_json, enabled, expires_at, note, created_by, created_at, updated_at`

func scanGrant(row pgx.Row) (store.UserGrant, error) {
	var g store.UserGrant
	var actions, bounds []byte
	err := row.Scan(&g.ID, &g.Provider, &g.Subject, &g.PluginID, &g.AppPattern, &g.JobPattern, &actions, &bounds, &g.Enabled, &g.ExpiresAt, &g.Note, &g.CreatedBy, &g.CreatedAt, &g.UpdatedAt)
	g.Actions = actions
	g.ParamBoundsJSON = bounds
	return g, err
}

func (s *Store) CreateGrant(ctx context.Context, g store.UserGrant) (store.UserGrant, error) {
	prov := strings.TrimSpace(g.Provider)
	if prov == "" {
		prov = "local"
	}
	out, err := scanGrant(s.pool.QueryRow(ctx, `INSERT INTO user_grants(provider, subject, plugin_id, app_pattern, job_pattern, actions, param_bounds_json, enabled, expires_at, note, created_by)
		VALUES ($1,$2,$3,$4,$5,$6::jsonb,$7::jsonb,$8,$9,$10,$11)
		RETURNING `+grantCols,
		prov, strings.TrimSpace(g.Subject), nonEmptyStr(g.PluginID, "*"), nonEmptyStr(g.AppPattern, "*"), nonEmptyStr(g.JobPattern, "*"),
		nonEmptyJSON(g.Actions, "[]"), nonEmptyJSON(g.ParamBoundsJSON, "{}"), g.Enabled, g.ExpiresAt, g.Note, g.CreatedBy))
	return out, mapErr(err)
}

func (s *Store) UpdateGrant(ctx context.Context, g store.UserGrant) (store.UserGrant, error) {
	prov := strings.TrimSpace(g.Provider)
	if prov == "" {
		prov = "local"
	}
	out, err := scanGrant(s.pool.QueryRow(ctx, `UPDATE user_grants
		SET provider=$2, subject=$3, plugin_id=$4, app_pattern=$5, job_pattern=$6, actions=$7::jsonb, param_bounds_json=$8::jsonb, enabled=$9, expires_at=$10, note=$11, updated_at=now()
		WHERE id=$1 RETURNING `+grantCols,
		g.ID, prov, strings.TrimSpace(g.Subject), nonEmptyStr(g.PluginID, "*"), nonEmptyStr(g.AppPattern, "*"), nonEmptyStr(g.JobPattern, "*"),
		nonEmptyJSON(g.Actions, "[]"), nonEmptyJSON(g.ParamBoundsJSON, "{}"), g.Enabled, g.ExpiresAt, g.Note))
	return out, mapErr(err)
}

func (s *Store) DeleteGrant(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM user_grants WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (s *Store) GetGrant(ctx context.Context, id int64) (store.UserGrant, error) {
	out, err := scanGrant(s.pool.QueryRow(ctx, `SELECT `+grantCols+` FROM user_grants WHERE id=$1`, id))
	return out, mapErr(err)
}

func (s *Store) ListGrants(ctx context.Context, provider, subject string) ([]store.UserGrant, error) {
	where := []string{"TRUE"}
	var args []any
	add := func(expr string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(expr, len(args)))
	}
	if p := strings.TrimSpace(provider); p != "" {
		add("provider=$%d", p)
	}
	if sub := strings.TrimSpace(subject); sub != "" {
		add("subject=$%d", sub)
	}
	rows, err := s.pool.Query(ctx, `SELECT `+grantCols+` FROM user_grants WHERE `+strings.Join(where, " AND ")+` ORDER BY id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.UserGrant{}
	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) ListActiveGrantsForPrincipal(ctx context.Context, provider, subject string, nowUTC time.Time) ([]store.UserGrant, error) {
	p := strings.TrimSpace(provider)
	if p == "" {
		p = "local"
	}
	rows, err := s.pool.Query(ctx, `SELECT `+grantCols+` FROM user_grants
		WHERE provider=$1 AND subject=$2 AND enabled=TRUE AND (expires_at IS NULL OR expires_at > $3)
		ORDER BY id`, p, strings.TrimSpace(subject), nowUTC.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.UserGrant{}
	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

const auditCols = `id, occurred_at, actor_subject, actor_role, action, resource_type, resource_id, plugin_id, app_name, outcome, before_json, after_json, detail, client_ip, request_id, instance_id`

func scanAudit(row pgx.Row) (store.AuditLog, error) {
	var a store.AuditLog
	var before, after []byte
	err := row.Scan(&a.ID, &a.OccurredAt, &a.ActorSubject, &a.ActorRole, &a.Action, &a.ResourceType, &a.ResourceID, &a.PluginID, &a.AppName, &a.Outcome, &before, &after, &a.Detail, &a.ClientIP, &a.RequestID, &a.InstanceID)
	a.BeforeJSON = before
	a.AfterJSON = after
	return a, err
}

func (s *Store) InsertAuditLog(ctx context.Context, a store.AuditLog) (store.AuditLog, error) {
	if a.OccurredAt.IsZero() {
		a.OccurredAt = time.Now().UTC()
	} else {
		a.OccurredAt = a.OccurredAt.UTC()
	}
	if a.Outcome == "" {
		a.Outcome = "SUCCESS"
	}
	out, err := scanAudit(s.pool.QueryRow(ctx, `INSERT INTO audit_logs(occurred_at, actor_subject, actor_role, action, resource_type, resource_id, plugin_id, app_name, outcome, before_json, after_json, detail, client_ip, request_id, instance_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::jsonb,$11::jsonb,$12,$13,$14,$15)
		RETURNING `+auditCols,
		a.OccurredAt, a.ActorSubject, a.ActorRole, a.Action, a.ResourceType, a.ResourceID, a.PluginID, a.AppName, a.Outcome,
		nullableJSON(a.BeforeJSON), nullableJSON(a.AfterJSON), a.Detail, a.ClientIP, a.RequestID, a.InstanceID))
	return out, mapErr(err)
}

func (s *Store) ListAuditLogs(ctx context.Context, f store.AuditFilter) ([]store.AuditLog, int, error) {
	f.Page, f.PageSize = normPage(f.Page, f.PageSize)
	where := []string{"TRUE"}
	var args []any
	add := func(expr string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(expr, len(args)))
	}
	if f.ActorSubject != "" {
		add("actor_subject=$%d", f.ActorSubject)
	}
	if f.Action != "" {
		add("action=$%d", f.Action)
	}
	if f.ResourceType != "" {
		add("resource_type=$%d", f.ResourceType)
	}
	if f.AppName != "" {
		add("app_name=$%d", f.AppName)
	}
	if f.Outcome != "" {
		add("outcome=$%d", f.Outcome)
	}
	if f.StartTime != nil {
		add("occurred_at >= $%d", f.StartTime.UTC())
	}
	if f.EndTime != nil {
		add("occurred_at <= $%d", f.EndTime.UTC())
	}
	clause := strings.Join(where, " AND ")
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE `+clause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, f.PageSize, (f.Page-1)*f.PageSize)
	limit := fmt.Sprintf(" ORDER BY occurred_at DESC, id DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	rows, err := s.pool.Query(ctx, `SELECT `+auditCols+` FROM audit_logs WHERE `+clause+limit, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []store.AuditLog{}
	for rows.Next() {
		a, err := scanAudit(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}

func nonEmptyJSON(raw json.RawMessage, fallback string) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return fallback
	}
	return string(trimmed)
}

func nullableJSON(raw json.RawMessage) any {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	return string(trimmed)
}

func nonEmptyStr(s, fallback string) string {
	t := strings.TrimSpace(s)
	if t == "" {
		return fallback
	}
	return t
}

func (s *Store) JobTrend(ctx context.Context, q store.JobTrendQuery) (store.JobTrendResult, error) {
	gran := q.Granularity
	if gran != "hour" && gran != "day" {
		return store.JobTrendResult{}, fmt.Errorf("invalid trend granularity %q", q.Granularity)
	}
	tzName, loc := store.NormalizeTrendLocation(q.Timezone, q.Location)
	fromUTC := q.From.UTC()
	toUTC := q.To.UTC()

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return store.JobTrendResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var summary store.JobTrendSummary
	var avgMs, p50Ms, p95Ms, maxMs, minMs *float64
	err = tx.QueryRow(ctx, `SELECT
		COUNT(*),
		COUNT(*) FILTER (WHERE trigger_code = 200 AND handle_code = 200),
		COUNT(*) FILTER (WHERE trigger_code NOT IN (0, 200) OR handle_code NOT IN (0, 200)),
		COUNT(*) FILTER (WHERE trigger_code IN (0, 200) AND handle_code = 0),
		COUNT(*) FILTER (WHERE trigger_code = 200 AND handle_code = 502),
		COUNT(*) FILTER (WHERE trigger_code NOT IN (0, 200)),
		COUNT(*) FILTER (WHERE trigger_code IN (0, 200) AND handle_code NOT IN (0, 200, 502)),
		COUNT(*) FILTER (WHERE handle_time IS NOT NULL AND handle_time >= trigger_time),
		AVG(EXTRACT(EPOCH FROM (handle_time - trigger_time))::double precision * 1000.0) FILTER (WHERE handle_time IS NOT NULL AND handle_time >= trigger_time),
		PERCENTILE_CONT(0.50) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM (handle_time - trigger_time))::double precision * 1000.0) FILTER (WHERE handle_time IS NOT NULL AND handle_time >= trigger_time),
		PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM (handle_time - trigger_time))::double precision * 1000.0) FILTER (WHERE handle_time IS NOT NULL AND handle_time >= trigger_time),
		MAX(EXTRACT(EPOCH FROM (handle_time - trigger_time))::double precision * 1000.0) FILTER (WHERE handle_time IS NOT NULL AND handle_time >= trigger_time),
		MIN(EXTRACT(EPOCH FROM (handle_time - trigger_time))::double precision * 1000.0) FILTER (WHERE handle_time IS NOT NULL AND handle_time >= trigger_time)
		FROM job_logs
		WHERE job_id = $1 AND trigger_time >= $2 AND trigger_time < $3`,
		q.JobID, fromUTC, toUTC).Scan(
		&summary.TotalCount,
		&summary.SuccessCount,
		&summary.FailedCount,
		&summary.RunningCount,
		&summary.TimeoutCount,
		&summary.TriggerFailedCount,
		&summary.HandleFailedCount,
		&summary.CompletedCount,
		&avgMs,
		&p50Ms,
		&p95Ms,
		&maxMs,
		&minMs,
	)
	if err != nil {
		return store.JobTrendResult{}, err
	}
	summary.SuccessRate = store.ComputeSuccessRate(summary.SuccessCount, summary.FailedCount)
	summary.AvgDurationMs = store.RoundDurationPtr(avgMs)
	summary.P50DurationMs = store.RoundDurationPtr(p50Ms)
	summary.P95DurationMs = store.RoundDurationPtr(p95Ms)
	summary.MaxDurationMs = store.RoundDurationPtr(maxMs)
	summary.MinDurationMs = store.RoundDurationPtr(minMs)

	buckets := store.BuildEmptyTrendBuckets(fromUTC, toUTC, gran, loc)
	byStartUnix := make(map[int64]int, len(buckets))
	for i := range buckets {
		byStartUnix[buckets[i].BucketStart.Unix()] = i
	}

	rows, err := tx.Query(ctx, `SELECT
		date_trunc($4, trigger_time AT TIME ZONE $5) AT TIME ZONE $5 AS bucket_start,
		COUNT(*),
		COUNT(*) FILTER (WHERE trigger_code = 200 AND handle_code = 200),
		COUNT(*) FILTER (WHERE trigger_code NOT IN (0, 200) OR handle_code NOT IN (0, 200)),
		COUNT(*) FILTER (WHERE trigger_code IN (0, 200) AND handle_code = 0),
		COUNT(*) FILTER (WHERE trigger_code = 200 AND handle_code = 502),
		COUNT(*) FILTER (WHERE trigger_code NOT IN (0, 200)),
		COUNT(*) FILTER (WHERE trigger_code IN (0, 200) AND handle_code NOT IN (0, 200, 502)),
		COUNT(*) FILTER (WHERE handle_time IS NOT NULL AND handle_time >= trigger_time),
		AVG(EXTRACT(EPOCH FROM (handle_time - trigger_time))::double precision * 1000.0) FILTER (WHERE handle_time IS NOT NULL AND handle_time >= trigger_time),
		PERCENTILE_CONT(0.50) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM (handle_time - trigger_time))::double precision * 1000.0) FILTER (WHERE handle_time IS NOT NULL AND handle_time >= trigger_time),
		PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM (handle_time - trigger_time))::double precision * 1000.0) FILTER (WHERE handle_time IS NOT NULL AND handle_time >= trigger_time),
		MAX(EXTRACT(EPOCH FROM (handle_time - trigger_time))::double precision * 1000.0) FILTER (WHERE handle_time IS NOT NULL AND handle_time >= trigger_time),
		MIN(EXTRACT(EPOCH FROM (handle_time - trigger_time))::double precision * 1000.0) FILTER (WHERE handle_time IS NOT NULL AND handle_time >= trigger_time)
		FROM job_logs
		WHERE job_id = $1 AND trigger_time >= $2 AND trigger_time < $3
		GROUP BY 1
		ORDER BY 1 ASC`,
		q.JobID, fromUTC, toUTC, gran, tzName)
	if err != nil {
		return store.JobTrendResult{}, err
	}

	for rows.Next() {
		var (
			bStart                                    time.Time
			tot, suc, fail, run, toCnt, trFail, hFail int
			comp                                      int
			bAvg, bP50, bP95, bMax, bMin              *float64
		)
		if err := rows.Scan(
			&bStart, &tot, &suc, &fail, &run, &toCnt, &trFail, &hFail, &comp,
			&bAvg, &bP50, &bP95, &bMax, &bMin,
		); err != nil {
			rows.Close()
			return store.JobTrendResult{}, err
		}
		key := store.TruncateToBucket(bStart, gran, loc).Unix()
		idx, ok := byStartUnix[key]
		if !ok {
			continue
		}
		buckets[idx].TotalCount = tot
		buckets[idx].SuccessCount = suc
		buckets[idx].FailedCount = fail
		buckets[idx].RunningCount = run
		buckets[idx].TimeoutCount = toCnt
		buckets[idx].TriggerFailedCount = trFail
		buckets[idx].HandleFailedCount = hFail
		buckets[idx].CompletedCount = comp
		buckets[idx].AvgDurationMs = store.RoundDurationPtr(bAvg)
		buckets[idx].P50DurationMs = store.RoundDurationPtr(bP50)
		buckets[idx].P95DurationMs = store.RoundDurationPtr(bP95)
		buckets[idx].MaxDurationMs = store.RoundDurationPtr(bMax)
		buckets[idx].MinDurationMs = store.RoundDurationPtr(bMin)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return store.JobTrendResult{}, err
	}
	rows.Close()
	if err := tx.Commit(ctx); err != nil {
		return store.JobTrendResult{}, err
	}
	return store.JobTrendResult{Summary: summary, Buckets: buckets}, nil
}

func (s *Store) Stats(ctx context.Context, since time.Time) (store.Stats, error) {
	var st store.Stats
	err := s.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM apps),
		(SELECT count(*) FROM jobs),
		(SELECT count(*) FROM jobs WHERE enabled),
		(SELECT count(*) FROM job_logs WHERE trigger_time >= $1),
		(SELECT count(*) FROM job_logs WHERE trigger_time >= $1 AND (trigger_code NOT IN (0, 200) OR handle_code NOT IN (0, 200)))`, since).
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

func (s *Store) UpsertClusterByName(ctx context.Context, c store.Cluster) (store.Cluster, error) {
	cur, err := s.GetClusterByName(ctx, c.Name)
	if errors.Is(err, store.ErrNotFound) {
		return s.CreateCluster(ctx, c)
	}
	if err != nil {
		return store.Cluster{}, err
	}
	c.ID = cur.ID
	return s.UpdateCluster(ctx, c)
}

func normPage(page, pageSize int) (int, int) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	return page, pageSize
}
