// Package mem is an in-memory Repository for tests.
// It enforces the same unique (job_id, trigger_time) conflict as PostgreSQL.
package mem

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/roundjob/roundjob/internal/store"
)

// Store is safe for concurrent schedulers.
type Store struct {
	mu                sync.Mutex
	users             map[string]store.User
	extUsers          map[string]store.User
	perms             map[string]map[string]bool
	apps              map[string]store.App
	jobs              map[int64]store.Job
	logs              map[int64]store.JobLog
	logKey            map[string]int64
	clusters          map[int64]store.Cluster
	clusterName       map[string]int64
	grants            map[int64]store.UserGrant
	audits            []store.AuditLog
	appliedMigrations map[string]bool
	nextUser          int64
	nextApp           int64
	nextJob           int64
	nextLog           int64
	nextCluster       int64
	nextGrant         int64
	nextAudit         int64
}

// New returns an empty store seeded with the MVP role table.
func New() *Store {
	s := &Store{
		users:             map[string]store.User{},
		extUsers:          map[string]store.User{},
		perms:             map[string]map[string]bool{},
		apps:              map[string]store.App{},
		jobs:              map[int64]store.Job{},
		logs:              map[int64]store.JobLog{},
		logKey:            map[string]int64{},
		clusters:          map[int64]store.Cluster{},
		clusterName:       map[string]int64{},
		grants:            map[int64]store.UserGrant{},
		appliedMigrations: map[string]bool{},
	}
	s.grant("ADMIN", "*")
	for _, p := range []string{"job:read", "job:write", "job:trigger", "k8s:read", "k8s:write"} {
		s.grant("OPERATOR", p)
	}
	s.grant("VIEWER", "job:read")
	s.grant("VIEWER", "k8s:read")
	return s
}

func (s *Store) grant(role, perm string) {
	if s.perms[role] == nil {
		s.perms[role] = map[string]bool{}
	}
	s.perms[role][perm] = true
}

func (s *Store) Migrate(context.Context) error { return nil }

func (s *Store) MigratePlugins(_ context.Context, migrations []store.PluginMigration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range migrations {
		if m.PluginID == "" || m.Version == "" {
			return fmt.Errorf("plugin migration requires non-empty pluginId and version")
		}
		key := fmt.Sprintf("plugin:%s:%s", m.PluginID, m.Version)
		s.appliedMigrations[key] = true
	}
	return nil
}

// AppliedMigrations returns sorted applied migration keys for verification in tests.
func (s *Store) AppliedMigrations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.appliedMigrations))
	for k := range s.appliedMigrations {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (s *Store) Ping(context.Context) error { return nil }

func (s *Store) CountUsers(context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.users), nil
}

func (s *Store) CreateUser(_ context.Context, username, passwordHash, role string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.users[username]; ok {
		return store.ErrConflict
	}
	s.nextUser++
	now := time.Now().UTC()
	s.users[username] = store.User{
		ID:           s.nextUser,
		Username:     username,
		PasswordHash: passwordHash,
		Role:         role,
		Provider:     "local",
		IsActive:     true,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	return nil
}

func (s *Store) GetUser(_ context.Context, username string) (store.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[username]
	if !ok {
		return store.User{}, store.ErrNotFound
	}
	return u, nil
}

func (s *Store) GetUserByID(_ context.Context, id int64) (store.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.users {
		if u.ID == id {
			return u, nil
		}
	}
	for _, u := range s.extUsers {
		if u.ID == id {
			return u, nil
		}
	}
	return store.User{}, store.ErrNotFound
}

func (s *Store) GetUserByIdentity(_ context.Context, provider, subject string) (store.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := strings.TrimSpace(provider)
	if p == "" {
		p = "local"
	}
	sub := strings.TrimSpace(subject)
	if p == "local" {
		u, ok := s.users[sub]
		if !ok {
			return store.User{}, store.ErrNotFound
		}
		return u, nil
	}
	u, ok := s.extUsers[p+":"+sub]
	if !ok {
		return store.User{}, store.ErrNotFound
	}
	return u, nil
}

func (s *Store) ListUsers(context.Context) ([]store.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]store.User, 0, len(s.users)+len(s.extUsers))
	for _, u := range s.users {
		out = append(out, u)
	}
	for _, u := range s.extUsers {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *Store) UpdateUserRoleAndStatus(_ context.Context, id int64, role string, isActive bool) (store.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	normRole := strings.ToUpper(strings.TrimSpace(role))
	switch normRole {
	case "ADMIN", "OPERATOR", "VIEWER", "PENDING":
	default:
		return store.User{}, fmt.Errorf("invalid role %q", role)
	}
	now := time.Now().UTC()
	for k, u := range s.users {
		if u.ID == id {
			u.Role = normRole
			u.IsActive = isActive
			u.UpdatedAt = now
			s.users[k] = u
			return u, nil
		}
	}
	for k, u := range s.extUsers {
		if u.ID == id {
			u.Role = normRole
			u.IsActive = isActive
			u.UpdatedAt = now
			s.extUsers[k] = u
			return u, nil
		}
	}
	return store.User{}, store.ErrNotFound
}

func (s *Store) UpsertExternalUser(_ context.Context, provider, externalSub, username, displayName, defaultRole string) (store.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := strings.TrimSpace(provider)
	sub := strings.TrimSpace(externalSub)
	if p == "" || sub == "" {
		return store.User{}, fmt.Errorf("provider and externalSub are required")
	}
	key := p + ":" + sub
	now := time.Now().UTC()
	if existing, ok := s.extUsers[key]; ok {
		existing.DisplayName = displayName
		existing.UpdatedAt = now
		s.extUsers[key] = existing
		return existing, nil
	}
	role := strings.ToUpper(strings.TrimSpace(defaultRole))
	if role == "" {
		role = "PENDING"
	}
	cand := strings.TrimSpace(username)
	if cand == "" {
		cand = key
	}
	if s.usernameExistsLocked(cand) {
		sum := sha256.Sum256([]byte(key))
		cand = cand + "_" + hex.EncodeToString(sum[:4])
	}
	s.nextUser++
	u := store.User{
		ID:              s.nextUser,
		Username:        cand,
		Role:            role,
		Provider:        p,
		ExternalSubject: sub,
		DisplayName:     displayName,
		IsActive:        true,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	s.extUsers[key] = u
	return u, nil
}

func (s *Store) usernameExistsLocked(username string) bool {
	if _, ok := s.users[username]; ok {
		return true
	}
	for _, u := range s.extUsers {
		if u.Username == username {
			return true
		}
	}
	return false
}

func (s *Store) HasPermission(_ context.Context, role, permission string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	set := s.perms[role]
	return set["*"] || set[permission], nil
}

func (s *Store) CreateApp(_ context.Context, a store.App) (store.App, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.apps[a.AppName]; ok {
		return store.App{}, store.ErrConflict
	}
	s.nextApp++
	now := time.Now().UTC()
	a.ID = s.nextApp
	a.ExecutorType = store.EffectiveExecutorType(a.ExecutorType)
	a.CreatedAt, a.UpdatedAt = now, now
	s.apps[a.AppName] = a
	return a, nil
}

func (s *Store) UpdateApp(_ context.Context, a store.App) (store.App, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.apps[a.AppName]
	if !ok {
		return store.App{}, store.ErrNotFound
	}
	a.ID = cur.ID
	a.ExecutorType = store.EffectiveExecutorType(a.ExecutorType)
	a.CreatedAt = cur.CreatedAt
	a.UpdatedAt = time.Now().UTC()
	s.apps[a.AppName] = a
	return a, nil
}

func (s *Store) DeleteApp(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.apps[name]; !ok {
		return store.ErrNotFound
	}
	for _, j := range s.jobs {
		if j.AppName == name {
			return store.ErrInUse
		}
	}
	delete(s.apps, name)
	return nil
}

func (s *Store) GetApp(_ context.Context, name string) (store.App, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.apps[name]
	if !ok {
		return store.App{}, store.ErrNotFound
	}
	return a, nil
}

func (s *Store) ListApps(context.Context) ([]store.App, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]store.App, 0, len(s.apps))
	for _, a := range s.apps {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SortOrder == out[j].SortOrder {
			return out[i].AppName < out[j].AppName
		}
		return out[i].SortOrder < out[j].SortOrder
	})
	return out, nil
}

func (s *Store) CreateJob(_ context.Context, j store.Job) (store.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	app, ok := s.apps[j.AppName]
	if !ok {
		return store.Job{}, store.ErrNotFound
	}
	s.nextJob++
	now := time.Now().UTC()
	j.ID = s.nextJob
	if strings.TrimSpace(j.ExecutorType) == "" {
		j.ExecutorType = store.EffectiveExecutorType(app.ExecutorType)
	} else {
		j.ExecutorType = store.EffectiveExecutorType(j.ExecutorType)
	}
	if len(j.ParamsSchema) == 0 {
		j.ParamsSchema = json.RawMessage(`{}`)
	}
	if len(j.PolicyJSON) == 0 {
		j.PolicyJSON = json.RawMessage(`{}`)
	}
	j.CreatedAt, j.UpdatedAt = now, now
	s.jobs[j.ID] = j
	return j, nil
}

func (s *Store) UpdateJob(_ context.Context, j store.Job) (store.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.jobs[j.ID]
	if !ok {
		return store.Job{}, store.ErrNotFound
	}
	app, ok := s.apps[j.AppName]
	if !ok {
		return store.Job{}, store.ErrNotFound
	}
	if strings.TrimSpace(j.ExecutorType) == "" {
		j.ExecutorType = store.EffectiveExecutorType(app.ExecutorType)
	} else {
		j.ExecutorType = store.EffectiveExecutorType(j.ExecutorType)
	}
	if len(j.ParamsSchema) == 0 {
		j.ParamsSchema = json.RawMessage(`{}`)
	}
	if len(j.PolicyJSON) == 0 {
		j.PolicyJSON = json.RawMessage(`{}`)
	}
	j.CreatedAt = cur.CreatedAt
	j.UpdatedAt = time.Now().UTC()
	s.jobs[j.ID] = j
	return j, nil
}

func (s *Store) DeleteJob(_ context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.jobs[id]; !ok {
		return store.ErrNotFound
	}
	delete(s.jobs, id)
	return nil
}

func (s *Store) GetJob(_ context.Context, id int64) (store.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return store.Job{}, store.ErrNotFound
	}
	return j, nil
}

func (s *Store) ListJobs(_ context.Context, appName string, page, pageSize int) ([]store.Job, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var all []store.Job
	for _, j := range s.jobs {
		if appName == "" || j.AppName == appName {
			all = append(all, j)
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID > all[j].ID })
	return pageSlice(all, page, pageSize), len(all), nil
}

func (s *Store) ListEnabledJobs(context.Context) ([]store.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.Job
	for _, j := range s.jobs {
		if j.Enabled {
			out = append(out, j)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *Store) SetJobEnabled(_ context.Context, id int64, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return store.ErrNotFound
	}
	j.Enabled = enabled
	j.UpdatedAt = time.Now().UTC()
	s.jobs[id] = j
	return nil
}

func (s *Store) InsertLog(_ context.Context, l store.JobLog) (store.JobLog, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := fmt.Sprintf("%d:%d", l.JobID, l.TriggerTimeMs)
	if _, ok := s.logKey[key]; ok {
		return store.JobLog{}, store.ErrConflict
	}
	s.nextLog++
	now := time.Now().UTC()
	l.ID = s.nextLog
	l.ExecutorType = store.EffectiveExecutorType(l.ExecutorType)
	if strings.TrimSpace(l.TriggeredBy) == "" {
		l.TriggeredBy = "scheduler"
	}
	if l.CreatedAt.IsZero() {
		l.CreatedAt = now
	}
	if l.Attempt == 0 {
		l.Attempt = 1
	}
	s.logs[l.ID] = l
	s.logKey[key] = l.ID
	return l, nil
}

func (s *Store) UpdateTriggerResult(_ context.Context, id int64, address string, code int, msg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.logs[id]
	if !ok {
		return store.ErrNotFound
	}
	l.ExecutorAddress = address
	l.TriggerCode = code
	l.TriggerMsg = msg
	s.logs[id] = l
	return nil
}

func (s *Store) UpdateHandleResult(_ context.Context, id int64, code int, msg string, when time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.logs[id]
	if !ok {
		return store.ErrNotFound
	}
	l.HandleCode = code
	l.HandleMsg = msg
	t := when
	l.HandleTime = &t
	s.logs[id] = l
	return nil
}

func (s *Store) GetLog(_ context.Context, id int64) (store.JobLog, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.logs[id]
	if !ok {
		return store.JobLog{}, store.ErrNotFound
	}
	return l, nil
}

func (s *Store) ListLogs(_ context.Context, f store.LogFilter) ([]store.JobLog, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var all []store.JobLog
	for _, l := range s.logs {
		if f.JobID > 0 && l.JobID != f.JobID {
			continue
		}
		if f.AppName != "" && l.AppName != f.AppName {
			continue
		}
		if f.TriggerCode != nil && l.TriggerCode != *f.TriggerCode {
			continue
		}
		if f.HandleCode != nil && l.HandleCode != *f.HandleCode {
			continue
		}
		if f.StartTime != nil && l.TriggerTime.Before(*f.StartTime) {
			continue
		}
		if f.EndTime != nil && l.TriggerTime.After(*f.EndTime) {
			continue
		}
		switch f.Status {
		case "failed":
			if (l.TriggerCode == 0 || l.TriggerCode == 200) && (l.HandleCode == 0 || l.HandleCode == 200) {
				continue
			}
		case "success":
			if l.TriggerCode != 200 || l.HandleCode != 200 {
				continue
			}
		case "running":
			if (l.TriggerCode != 0 && l.TriggerCode != 200) || l.HandleCode != 0 {
				continue
			}
		}
		all = append(all, l)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID > all[j].ID })
	return pageSliceLog(all, f.Page, f.PageSize), len(all), nil
}

func (s *Store) MarkTimeouts(_ context.Context, now, staleBefore time.Time) (int, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	handleN, staleN := 0, 0
	for id, l := range s.logs {
		if l.HandleCode == 0 && l.TriggerCode == 200 && l.ExecutorTimeout > 0 && l.TriggerTime.Add(time.Duration(l.ExecutorTimeout)*time.Second).Before(now) {
			t := now
			l.HandleCode = 502
			l.HandleMsg = "execution timeout"
			l.HandleTime = &t
			s.logs[id] = l
			handleN++
			continue
		}
		if l.TriggerCode == 0 && l.TriggerTime.Before(staleBefore) {
			l.TriggerCode = 500
			if l.TriggerMsg == "" {
				l.TriggerMsg = "trigger interrupted"
			}
			s.logs[id] = l
			staleN++
		}
	}
	return handleN, staleN, nil
}

func (s *Store) CountActiveJobLogs(_ context.Context, jobID int64) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, l := range s.logs {
		if l.JobID == jobID && l.HandleCode == 0 && (l.TriggerCode == 0 || l.TriggerCode == 200) {
			n++
		}
	}
	return n, nil
}

func (s *Store) ListActiveLogsByExecutorType(_ context.Context, executorType string) ([]store.JobLog, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	et := store.EffectiveExecutorType(executorType)
	var out []store.JobLog
	for _, l := range s.logs {
		if store.EffectiveExecutorType(l.ExecutorType) == et && l.TriggerCode == 200 && l.HandleCode == 0 {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if len(out) > 1000 {
		out = out[:1000]
	}
	return out, nil
}

func (s *Store) CreateGrant(_ context.Context, g store.UserGrant) (store.UserGrant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextGrant++
	now := time.Now().UTC()
	if strings.TrimSpace(g.Provider) == "" {
		g.Provider = "local"
	}
	if strings.TrimSpace(g.PluginID) == "" {
		g.PluginID = "*"
	}
	if strings.TrimSpace(g.AppPattern) == "" {
		g.AppPattern = "*"
	}
	if strings.TrimSpace(g.JobPattern) == "" {
		g.JobPattern = "*"
	}
	if len(g.Actions) == 0 {
		g.Actions = json.RawMessage(`[]`)
	}
	if len(g.ParamBoundsJSON) == 0 {
		g.ParamBoundsJSON = json.RawMessage(`{}`)
	}
	g.ID = s.nextGrant
	g.CreatedAt, g.UpdatedAt = now, now
	s.grants[g.ID] = g
	return g, nil
}

func (s *Store) UpdateGrant(_ context.Context, g store.UserGrant) (store.UserGrant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.grants[g.ID]
	if !ok {
		return store.UserGrant{}, store.ErrNotFound
	}
	if strings.TrimSpace(g.Provider) == "" {
		g.Provider = "local"
	}
	if strings.TrimSpace(g.PluginID) == "" {
		g.PluginID = "*"
	}
	if strings.TrimSpace(g.AppPattern) == "" {
		g.AppPattern = "*"
	}
	if strings.TrimSpace(g.JobPattern) == "" {
		g.JobPattern = "*"
	}
	if len(g.Actions) == 0 {
		g.Actions = json.RawMessage(`[]`)
	}
	if len(g.ParamBoundsJSON) == 0 {
		g.ParamBoundsJSON = json.RawMessage(`{}`)
	}
	g.CreatedBy = cur.CreatedBy
	g.CreatedAt = cur.CreatedAt
	g.UpdatedAt = time.Now().UTC()
	s.grants[g.ID] = g
	return g, nil
}

func (s *Store) DeleteGrant(_ context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.grants[id]; !ok {
		return store.ErrNotFound
	}
	delete(s.grants, id)
	return nil
}

func (s *Store) GetGrant(_ context.Context, id int64) (store.UserGrant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.grants[id]
	if !ok {
		return store.UserGrant{}, store.ErrNotFound
	}
	return g, nil
}

func (s *Store) ListGrants(_ context.Context, provider, subject string) ([]store.UserGrant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []store.UserGrant{}
	for _, g := range s.grants {
		if provider != "" && g.Provider != provider {
			continue
		}
		if subject != "" && g.Subject != subject {
			continue
		}
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

func (s *Store) ListActiveGrantsForPrincipal(_ context.Context, provider, subject string, nowUTC time.Time) ([]store.UserGrant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := strings.TrimSpace(provider)
	if p == "" {
		p = "local"
	}
	sub := strings.TrimSpace(subject)
	out := []store.UserGrant{}
	for _, g := range s.grants {
		if !g.Enabled || g.Provider != p || g.Subject != sub {
			continue
		}
		if g.ExpiresAt != nil && !g.ExpiresAt.UTC().After(nowUTC.UTC()) {
			continue
		}
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *Store) InsertAuditLog(_ context.Context, a store.AuditLog) (store.AuditLog, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextAudit++
	a.ID = s.nextAudit
	if a.OccurredAt.IsZero() {
		a.OccurredAt = time.Now().UTC()
	} else {
		a.OccurredAt = a.OccurredAt.UTC()
	}
	if a.Outcome == "" {
		a.Outcome = "SUCCESS"
	}
	s.audits = append(s.audits, a)
	return a, nil
}

func (s *Store) ListAuditLogs(_ context.Context, f store.AuditFilter) ([]store.AuditLog, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var filtered []store.AuditLog
	for i := len(s.audits) - 1; i >= 0; i-- {
		a := s.audits[i]
		if f.ActorSubject != "" && a.ActorSubject != f.ActorSubject {
			continue
		}
		if f.Action != "" && a.Action != f.Action {
			continue
		}
		if f.ResourceType != "" && a.ResourceType != f.ResourceType {
			continue
		}
		if f.AppName != "" && a.AppName != f.AppName {
			continue
		}
		if f.Outcome != "" && a.Outcome != f.Outcome {
			continue
		}
		if f.StartTime != nil && a.OccurredAt.Before(*f.StartTime) {
			continue
		}
		if f.EndTime != nil && a.OccurredAt.After(*f.EndTime) {
			continue
		}
		filtered = append(filtered, a)
	}
	page := f.Page
	if page < 1 {
		page = 1
	}
	size := f.PageSize
	if size < 1 {
		size = 20
	}
	if size > 100 {
		size = 100
	}
	start := (page - 1) * size
	if start >= len(filtered) {
		return []store.AuditLog{}, len(filtered), nil
	}
	end := start + size
	if end > len(filtered) {
		end = len(filtered)
	}
	return filtered[start:end], len(filtered), nil
}

func (s *Store) JobTrend(_ context.Context, q store.JobTrendQuery) (store.JobTrendResult, error) {
	if q.Granularity != "hour" && q.Granularity != "day" {
		return store.JobTrendResult{}, fmt.Errorf("invalid trend granularity %q", q.Granularity)
	}
	_, loc := store.NormalizeTrendLocation(q.Timezone, q.Location)
	fromUTC := q.From.UTC()
	toUTC := q.To.UTC()

	buckets := store.BuildEmptyTrendBuckets(fromUTC, toUTC, q.Granularity, loc)
	byStartUnix := make(map[int64]int, len(buckets))
	for i := range buckets {
		byStartUnix[buckets[i].BucketStart.Unix()] = i
	}
	bucketDurations := make([][]float64, len(buckets))
	var allDurations []float64
	var summary store.JobTrendSummary

	s.mu.Lock()
	for _, l := range s.logs {
		if l.JobID != q.JobID {
			continue
		}
		tt := l.TriggerTime.UTC()
		if tt.Before(fromUTC) || !tt.Before(toUTC) {
			continue
		}

		isTrigFail := l.TriggerCode != 0 && l.TriggerCode != 200
		isTimeout := l.TriggerCode == 200 && l.HandleCode == 502
		isHandleFail := (l.TriggerCode == 0 || l.TriggerCode == 200) && l.HandleCode != 0 && l.HandleCode != 200 && l.HandleCode != 502
		isFail := isTrigFail || isTimeout || isHandleFail
		isSuccess := l.TriggerCode == 200 && l.HandleCode == 200
		isRunning := (l.TriggerCode == 0 || l.TriggerCode == 200) && l.HandleCode == 0

		summary.TotalCount++
		if isSuccess {
			summary.SuccessCount++
		}
		if isFail {
			summary.FailedCount++
		}
		if isRunning {
			summary.RunningCount++
		}
		if isTimeout {
			summary.TimeoutCount++
		}
		if isTrigFail {
			summary.TriggerFailedCount++
		}
		if isHandleFail {
			summary.HandleFailedCount++
		}

		var durMs *float64
		if l.HandleTime != nil && !l.HandleTime.Before(l.TriggerTime) {
			d := l.HandleTime.Sub(l.TriggerTime).Seconds() * 1000.0
			durMs = &d
			summary.CompletedCount++
			allDurations = append(allDurations, d)
		}

		bKey := store.TruncateToBucket(tt, q.Granularity, loc).Unix()
		idx, ok := byStartUnix[bKey]
		if !ok {
			continue
		}
		buckets[idx].TotalCount++
		if isSuccess {
			buckets[idx].SuccessCount++
		}
		if isFail {
			buckets[idx].FailedCount++
		}
		if isRunning {
			buckets[idx].RunningCount++
		}
		if isTimeout {
			buckets[idx].TimeoutCount++
		}
		if isTrigFail {
			buckets[idx].TriggerFailedCount++
		}
		if isHandleFail {
			buckets[idx].HandleFailedCount++
		}
		if durMs != nil {
			buckets[idx].CompletedCount++
			bucketDurations[idx] = append(bucketDurations[idx], *durMs)
		}
	}
	s.mu.Unlock()

	summary.SuccessRate = store.ComputeSuccessRate(summary.SuccessCount, summary.FailedCount)
	summary.AvgDurationMs, summary.P50DurationMs, summary.P95DurationMs, summary.MinDurationMs, summary.MaxDurationMs = store.SummarizeDurations(allDurations)

	for i := range buckets {
		buckets[i].AvgDurationMs, buckets[i].P50DurationMs, buckets[i].P95DurationMs, buckets[i].MinDurationMs, buckets[i].MaxDurationMs = store.SummarizeDurations(bucketDurations[i])
	}
	return store.JobTrendResult{Summary: summary, Buckets: buckets}, nil
}

func (s *Store) Stats(_ context.Context, since time.Time) (store.Stats, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := store.Stats{Apps: len(s.apps), Jobs: len(s.jobs)}
	for _, j := range s.jobs {
		if j.Enabled {
			st.EnabledJobs++
		}
	}
	for _, l := range s.logs {
		if l.TriggerTime.Before(since) {
			continue
		}
		st.Triggers24h++
		if (l.TriggerCode != 0 && l.TriggerCode != 200) || (l.HandleCode != 0 && l.HandleCode != 200) {
			st.Failures24h++
		}
	}
	return st, nil
}

func (s *Store) CreateCluster(_ context.Context, c store.Cluster) (store.Cluster, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.clusterName[c.Name]; ok {
		return store.Cluster{}, store.ErrConflict
	}
	s.nextCluster++
	now := time.Now().UTC()
	c.ID = s.nextCluster
	c.CreatedAt, c.UpdatedAt = now, now
	s.clusters[c.ID] = c
	s.clusterName[c.Name] = c.ID
	return c, nil
}

func (s *Store) UpdateCluster(_ context.Context, c store.Cluster) (store.Cluster, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.clusters[c.ID]
	if !ok {
		return store.Cluster{}, store.ErrNotFound
	}
	if other, ok := s.clusterName[c.Name]; ok && other != c.ID {
		return store.Cluster{}, store.ErrConflict
	}
	delete(s.clusterName, cur.Name)
	c.CreatedAt = cur.CreatedAt
	c.UpdatedAt = time.Now().UTC()
	s.clusters[c.ID] = c
	s.clusterName[c.Name] = c.ID
	return c, nil
}

func (s *Store) DeleteCluster(_ context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.clusters[id]
	if !ok {
		return store.ErrNotFound
	}
	delete(s.clusters, id)
	delete(s.clusterName, c.Name)
	return nil
}

func (s *Store) GetCluster(_ context.Context, id int64) (store.Cluster, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.clusters[id]
	if !ok {
		return store.Cluster{}, store.ErrNotFound
	}
	return c, nil
}

func (s *Store) GetClusterByName(_ context.Context, name string) (store.Cluster, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.clusterName[name]
	if !ok {
		return store.Cluster{}, store.ErrNotFound
	}
	return s.clusters[id], nil
}

func (s *Store) ListClusters(context.Context) ([]store.Cluster, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]store.Cluster, 0, len(s.clusters))
	for _, c := range s.clusters {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *Store) UpsertClusterByName(ctx context.Context, c store.Cluster) (store.Cluster, error) {
	cur, err := s.GetClusterByName(ctx, c.Name)
	if err != nil {
		if err == store.ErrNotFound {
			return s.CreateCluster(ctx, c)
		}
		return store.Cluster{}, err
	}
	c.ID = cur.ID
	return s.UpdateCluster(ctx, c)
}

func pageSlice(all []store.Job, page, pageSize int) []store.Job {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	start := (page - 1) * pageSize
	if start >= len(all) {
		return []store.Job{}
	}
	end := start + pageSize
	if end > len(all) {
		end = len(all)
	}
	return all[start:end]
}

func pageSliceLog(all []store.JobLog, page, pageSize int) []store.JobLog {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	start := (page - 1) * pageSize
	if start >= len(all) {
		return []store.JobLog{}
	}
	end := start + pageSize
	if end > len(all) {
		end = len(all)
	}
	return all[start:end]
}
