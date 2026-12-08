// Package mem is an in-memory Repository for tests.
// It enforces the same unique (job_id, trigger_time) conflict as PostgreSQL.
package mem

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/roundjob/roundjob/internal/store"
)

// Store is safe for concurrent schedulers.
type Store struct {
	mu          sync.Mutex
	users       map[string]store.User
	perms       map[string]map[string]bool
	apps        map[string]store.App
	jobs        map[int64]store.Job
	logs        map[int64]store.JobLog
	logKey      map[string]int64
	clusters    map[int64]store.Cluster
	clusterName map[string]int64
	nextUser    int64
	nextApp     int64
	nextJob     int64
	nextLog     int64
	nextCluster int64
}

// New returns an empty store seeded with the MVP role table.
func New() *Store {
	s := &Store{
		users:       map[string]store.User{},
		perms:       map[string]map[string]bool{},
		apps:        map[string]store.App{},
		jobs:        map[int64]store.Job{},
		logs:        map[int64]store.JobLog{},
		logKey:      map[string]int64{},
		clusters:    map[int64]store.Cluster{},
		clusterName: map[string]int64{},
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
func (s *Store) Ping(context.Context) error    { return nil }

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
	now := time.Now()
	s.users[username] = store.User{ID: s.nextUser, Username: username, PasswordHash: passwordHash, Role: role, CreatedAt: now, UpdatedAt: now}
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

func (s *Store) userByID(id int64) (store.User, bool) {
	for _, u := range s.users {
		if u.ID == id {
			return u, true
		}
	}
	return store.User{}, false
}

func (s *Store) adminCount() int {
	n := 0
	for _, u := range s.users {
		if u.Role == "ADMIN" {
			n++
		}
	}
	return n
}

func (s *Store) GetUserByID(_ context.Context, id int64) (store.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.userByID(id)
	if !ok {
		return store.User{}, store.ErrNotFound
	}
	return u, nil
}

func (s *Store) ListUsers(context.Context) ([]store.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]store.User, 0, len(s.users))
	for _, u := range s.users {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Username < out[j].Username })
	return out, nil
}

func (s *Store) UpdateUser(_ context.Context, id int64, passwordHash, role string) (store.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.userByID(id)
	if !ok {
		return store.User{}, store.ErrNotFound
	}
	if cur.Role == "ADMIN" && role != "ADMIN" && s.adminCount() <= 1 {
		return store.User{}, store.ErrLastAdmin
	}
	if passwordHash != "" {
		cur.PasswordHash = passwordHash
	}
	cur.Role = role
	cur.UpdatedAt = time.Now()
	s.users[cur.Username] = cur
	return cur, nil
}

func (s *Store) DeleteUser(_ context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.userByID(id)
	if !ok {
		return store.ErrNotFound
	}
	if cur.Role == "ADMIN" && s.adminCount() <= 1 {
		return store.ErrLastAdmin
	}
	delete(s.users, cur.Username)
	return nil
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
	now := time.Now()
	a.ID = s.nextApp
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
	a.CreatedAt = cur.CreatedAt
	a.UpdatedAt = time.Now()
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
	if _, ok := s.apps[j.AppName]; !ok {
		return store.Job{}, store.ErrInvalidReference
	}
	s.nextJob++
	now := time.Now()
	j.ID = s.nextJob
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
	if _, ok := s.apps[j.AppName]; !ok {
		return store.Job{}, store.ErrInvalidReference
	}
	j.CreatedAt = cur.CreatedAt
	j.UpdatedAt = time.Now()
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
	j.UpdatedAt = time.Now()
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
	now := time.Now()
	l.ID = s.nextLog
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

func (s *Store) UpdateTriggerResult(_ context.Context, id int64, address string, code int, msg string, attempt int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.logs[id]
	if !ok {
		return store.ErrNotFound
	}
	if attempt < 1 {
		attempt = 1
	}
	l.ExecutorAddress = address
	l.TriggerCode = code
	l.TriggerMsg = msg
	l.Attempt = attempt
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
	if l.HandleCode != 0 {
		return store.ErrTerminal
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
		all = append(all, l)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID > all[j].ID })
	return pageSliceLog(all, f.Page, f.PageSize), len(all), nil
}

func (s *Store) MarkTimeouts(_ context.Context, now, staleBefore time.Time) ([]store.JobLog, []store.JobLog, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var timedOut, stale []store.JobLog
	for id, l := range s.logs {
		if l.HandleCode == 0 && l.TriggerCode == 200 && l.ExecutorTimeout > 0 && l.TriggerTime.Add(time.Duration(l.ExecutorTimeout)*time.Second).Before(now) {
			t := now
			l.HandleCode = 502
			l.HandleMsg = "execution timeout"
			l.HandleTime = &t
			s.logs[id] = l
			timedOut = append(timedOut, l)
			continue
		}
		if l.HandleCode == 0 && l.TriggerCode == 0 && l.TriggerTime.Before(staleBefore) {
			l.TriggerCode = 500
			if l.TriggerMsg == "" {
				l.TriggerMsg = "trigger interrupted"
			}
			s.logs[id] = l
			stale = append(stale, l)
		}
	}
	return timedOut, stale, nil
}

// purgeBatch is the oldest-first delete cap for one PurgeLogs call.
// Tests lower it to prove ordering. PostgreSQL uses the same oldest-first order.
var purgeBatch = 5000

// PurgeLogs drops the oldest logs triggered before the cutoff, up to one sweep batch.
func (s *Store) PurgeLogs(_ context.Context, before time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	type cand struct {
		id   int64
		when time.Time
	}
	var old []cand
	for id, l := range s.logs {
		if l.TriggerTime.Before(before) {
			old = append(old, cand{id: id, when: l.TriggerTime})
		}
	}
	sort.Slice(old, func(i, j int) bool {
		if old[i].when.Equal(old[j].when) {
			return old[i].id < old[j].id
		}
		return old[i].when.Before(old[j].when)
	})
	limit := purgeBatch
	if limit > len(old) {
		limit = len(old)
	}
	for _, c := range old[:limit] {
		l := s.logs[c.id]
		delete(s.logs, c.id)
		delete(s.logKey, fmt.Sprintf("%d:%d", l.JobID, l.TriggerTimeMs))
	}
	return limit, nil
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
		if l.TriggerCode >= 500 || l.HandleCode >= 500 {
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
	now := time.Now()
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
	c.UpdatedAt = time.Now()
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

// UpsertClusterByName inserts under one lock when name is absent.
// An existing row is returned as stored. Restarting a replica must not
// overwrite a console-edited allow-list or kubeconfig path.
func (s *Store) UpsertClusterByName(_ context.Context, c store.Cluster) (store.Cluster, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id, ok := s.clusterName[c.Name]; ok {
		return s.clusters[id], nil
	}
	s.nextCluster++
	now := time.Now()
	c.ID = s.nextCluster
	c.CreatedAt, c.UpdatedAt = now, now
	s.clusters[c.ID] = c
	s.clusterName[c.Name] = c.ID
	return c, nil
}

func pageSlice(all []store.Job, page, pageSize int) []store.Job {
	page, pageSize = store.NormalizePage(page, pageSize)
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
	page, pageSize = store.NormalizePage(page, pageSize)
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
