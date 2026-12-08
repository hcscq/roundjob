// Package cronjob is a Kubernetes CronJob control plane.
// It lists, suspends, resumes, edits, and triggers CronJobs. Triggering creates
// a Job from the CronJob template. kube-controller-manager still creates Jobs
// on the schedule. NextTimes only previews fire times for the console.
package cronjob

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	cron "github.com/robfig/cron/v3"
	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/roundjob/roundjob/internal/store"
)

var (
	// DNS-1123 label: one segment, no dots, at most 63 characters.
	dns1123Label = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	// IANA timezone path component, matching the API server's check.
	tzPart = regexp.MustCompile(`^[A-Za-z.\-_0-9+]{1,14}$`)
)

// InputError is caller input the control plane rejects before calling the API server.
// The HTTP layer maps it to 400.
type InputError struct {
	Message string
}

func (e *InputError) Error() string { return e.Message }

func invalidf(format string, args ...any) error {
	return &InputError{Message: fmt.Sprintf(format, args...)}
}

// Factory builds a client for a stored connection reference.
type Factory func(store.Cluster) (kubernetes.Interface, error)

// Service serves the /k8s/cronjobs API.
// namespaceCap is ROUNDJOB_K8S_NAMESPACE_ALLOWLIST. It is a hard upper bound
// intersected with each cluster row, including rows saved as "*".
// clients caches the factory result per cluster id so HTTP handlers do not
// rebuild a clientset and transport on every request. ForgetClient drops one
// entry after the row is updated or deleted.
type Service struct {
	repo         store.Repository
	factory      Factory
	namespaceCap string

	mu      sync.Mutex
	clients map[int64]clientEntry
}

type clientEntry struct {
	sig    string
	client kubernetes.Interface
}

// New wires the control plane. namespaceCap is the process allow-list.
func New(repo store.Repository, factory Factory, namespaceCap string) *Service {
	return &Service{
		repo: repo, factory: factory, namespaceCap: namespaceCap,
		clients: map[int64]clientEntry{},
	}
}

// ForgetClient drops the cached client for a cluster id.
// The next request calls the factory again.
func (s *Service) ForgetClient(id int64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	delete(s.clients, id)
	s.mu.Unlock()
}

// clusterSig is the client cache key. The kubeconfig mtime, size, and resolved
// path are included so a rotated Secret is picked up without an update to the
// cluster row. Size covers an in-place rewrite that keeps the previous mtime.
// The resolved path covers a Kubernetes ..data symlink swing onto a new
// directory when the file's size and mtime happen to match. In-cluster
// clients do not read that file.
func clusterSig(c store.Cluster) string {
	mod, size, resolved := "", "", ""
	if path := strings.TrimSpace(c.KubeconfigPath); path != "" && !c.InCluster {
		if info, err := os.Stat(path); err == nil {
			mod = info.ModTime().UTC().Format(time.RFC3339Nano)
			size = strconv.FormatInt(info.Size(), 10)
		}
		if real, err := filepath.EvalSymlinks(path); err == nil {
			resolved = real
		}
	}
	return strings.Join([]string{
		c.UpdatedAt.UTC().Format(time.RFC3339Nano),
		c.KubeconfigPath,
		c.APIServer,
		strconv.FormatBool(c.InCluster),
		mod,
		size,
		resolved,
	}, "\n")
}

// View is the console projection of a CronJob. It is not an XXL job.
type View struct {
	Name                       string     `json:"name"`
	Namespace                  string     `json:"namespace"`
	Schedule                   string     `json:"schedule"`
	TimeZone                   string     `json:"timeZone,omitempty"`
	Suspend                    bool       `json:"suspend"`
	ConcurrencyPolicy          string     `json:"concurrencyPolicy"`
	SuccessfulJobsHistoryLimit *int32     `json:"successfulJobsHistoryLimit,omitempty"`
	FailedJobsHistoryLimit     *int32     `json:"failedJobsHistoryLimit,omitempty"`
	Active                     int        `json:"active"`
	LastScheduleTime           *time.Time `json:"lastScheduleTime,omitempty"`
	LastSuccessfulTime         *time.Time `json:"lastSuccessfulTime,omitempty"`
}

// Update is a partial edit. Nil fields are left unchanged.
type Update struct {
	Schedule                   *string `json:"schedule"`
	TimeZone                   *string `json:"timeZone"`
	Suspend                    *bool   `json:"suspend"`
	ConcurrencyPolicy          *string `json:"concurrencyPolicy"`
	SuccessfulJobsHistoryLimit *int32  `json:"successfulJobsHistoryLimit"`
	FailedJobsHistoryLimit     *int32  `json:"failedJobsHistoryLimit"`
}

// List returns CronJobs in one namespace, or across the allow-list when namespace is empty.
func (s *Service) List(ctx context.Context, cluster, namespace string) ([]View, error) {
	c, client, err := s.client(ctx, cluster)
	if err != nil {
		return nil, err
	}
	namespaces, err := s.namespaces(c, namespace)
	if err != nil {
		return nil, err
	}
	var out []View
	if len(namespaces) == 1 && namespaces[0] == "" {
		list, err := client.BatchV1().CronJobs("").List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, err
		}
		for i := range list.Items {
			out = append(out, toView(&list.Items[i]))
		}
	} else {
		for _, ns := range namespaces {
			list, err := client.BatchV1().CronJobs(ns).List(ctx, metav1.ListOptions{})
			if err != nil {
				return nil, fmt.Errorf("list %s: %w", ns, err)
			}
			for i := range list.Items {
				out = append(out, toView(&list.Items[i]))
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Namespace == out[j].Namespace {
			return out[i].Name < out[j].Name
		}
		return out[i].Namespace < out[j].Namespace
	})
	if out == nil {
		out = []View{}
	}
	return out, nil
}

// Get returns one CronJob.
func (s *Service) Get(ctx context.Context, cluster, namespace, name string) (View, error) {
	_, client, err := s.prepare(ctx, cluster, namespace, name)
	if err != nil {
		return View{}, err
	}
	cj, err := client.BatchV1().CronJobs(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return View{}, err
	}
	return toView(cj), nil
}

// Suspend sets spec.suspend=true.
func (s *Service) Suspend(ctx context.Context, cluster, namespace, name string) (View, error) {
	return s.mutate(ctx, cluster, namespace, name, func(cj *batchv1.CronJob) error {
		v := true
		cj.Spec.Suspend = &v
		return nil
	})
}

// Resume sets spec.suspend=false.
func (s *Service) Resume(ctx context.Context, cluster, namespace, name string) (View, error) {
	return s.mutate(ctx, cluster, namespace, name, func(cj *batchv1.CronJob) error {
		v := false
		cj.Spec.Suspend = &v
		return nil
	})
}

// Update applies a partial spec edit. The schedule is a Kubernetes cron
// (5 fields or a standard macro), not Quartz, and not a TZ= prefix.
// TimeZone sets spec.timeZone. An empty string clears it.
func (s *Service) Update(ctx context.Context, cluster, namespace, name string, upd Update) (View, error) {
	return s.mutate(ctx, cluster, namespace, name, func(cj *batchv1.CronJob) error {
		if upd.Schedule != nil {
			sched := strings.TrimSpace(*upd.Schedule)
			if err := ValidateSchedule(sched); err != nil {
				return err
			}
			cj.Spec.Schedule = sched
		}
		if upd.TimeZone != nil {
			tz := strings.TrimSpace(*upd.TimeZone)
			if tz == "" {
				cj.Spec.TimeZone = nil
			} else {
				if err := validateTimeZone(tz); err != nil {
					return err
				}
				cj.Spec.TimeZone = &tz
			}
		}
		if upd.Suspend != nil {
			v := *upd.Suspend
			cj.Spec.Suspend = &v
		}
		if upd.ConcurrencyPolicy != nil {
			switch batchv1.ConcurrencyPolicy(*upd.ConcurrencyPolicy) {
			case batchv1.AllowConcurrent, batchv1.ForbidConcurrent, batchv1.ReplaceConcurrent:
				cj.Spec.ConcurrencyPolicy = batchv1.ConcurrencyPolicy(*upd.ConcurrencyPolicy)
			default:
				return invalidf("concurrencyPolicy must be Allow, Forbid, or Replace")
			}
		}
		if upd.SuccessfulJobsHistoryLimit != nil {
			if *upd.SuccessfulJobsHistoryLimit < 0 || *upd.SuccessfulJobsHistoryLimit > 100 {
				return invalidf("successfulJobsHistoryLimit out of range")
			}
			cj.Spec.SuccessfulJobsHistoryLimit = upd.SuccessfulJobsHistoryLimit
		}
		if upd.FailedJobsHistoryLimit != nil {
			if *upd.FailedJobsHistoryLimit < 0 || *upd.FailedJobsHistoryLimit > 100 {
				return invalidf("failedJobsHistoryLimit out of range")
			}
			cj.Spec.FailedJobsHistoryLimit = upd.FailedJobsHistoryLimit
		}
		return nil
	})
}

// Trigger creates a Job from the CronJob pod template. kube-controller is not asked to schedule it.
func (s *Service) Trigger(ctx context.Context, cluster, namespace, name string) (string, error) {
	_, client, err := s.prepare(ctx, cluster, namespace, name)
	if err != nil {
		return "", err
	}
	cj, err := client.BatchV1().CronJobs(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		jobName, err := manualJobName(cj.Name, time.Now().Add(time.Duration(attempt)))
		if err != nil {
			return "", err
		}
		job := jobFromCronJob(cj, namespace, jobName)
		created, err := client.BatchV1().Jobs(namespace).Create(ctx, job, metav1.CreateOptions{})
		if err == nil {
			return created.Name, nil
		}
		if apierrors.IsAlreadyExists(err) {
			last = err
			continue
		}
		return "", err
	}
	return "", last
}

func jobFromCronJob(cj *batchv1.CronJob, namespace, jobName string) *batchv1.Job {
	annotations := map[string]string{}
	for k, v := range cj.Spec.JobTemplate.Annotations {
		annotations[k] = v
	}
	annotations["cronjob.kubernetes.io/instantiate"] = "manual"
	annotations["roundjob.io/triggered-by"] = "console"
	labels := map[string]string{}
	for k, v := range cj.Spec.JobTemplate.Labels {
		labels[k] = v
	}
	yes := true
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        jobName,
			Namespace:   namespace,
			Labels:      labels,
			Annotations: annotations,
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion:         batchv1.SchemeGroupVersion.String(),
				Kind:               "CronJob",
				Name:               cj.Name,
				UID:                cj.UID,
				Controller:         &yes,
				BlockOwnerDeletion: &yes,
			}},
		},
		Spec: *cj.Spec.JobTemplate.Spec.DeepCopy(),
	}
}

// manualJobName builds a DNS-1123 name of at most 63 characters.
// Job objects store that name in a label, so the CronJob controller's 52-character
// budget does not apply, but the 63-character label limit does.
func manualJobName(cronName string, now time.Time) (string, error) {
	suffix := fmt.Sprintf("-%x", now.UnixNano())
	maxBase := 63 - len(suffix)
	if maxBase < 1 {
		return "", invalidf("cannot build a job name")
	}
	base := cronName
	if len(base) > maxBase {
		base = base[:maxBase]
	}
	base = strings.TrimRight(base, "-.")
	if base == "" || !validCronJobName(base) {
		base = "job"
	}
	name := base + suffix
	if len(name) > 63 || !validCronJobName(name) {
		return "", invalidf("cannot build a job name")
	}
	return name, nil
}

func (s *Service) mutate(ctx context.Context, cluster, namespace, name string, fn func(*batchv1.CronJob) error) (View, error) {
	_, client, err := s.prepare(ctx, cluster, namespace, name)
	if err != nil {
		return View{}, err
	}
	var last error
	for i := 0; i < 3; i++ {
		cj, err := client.BatchV1().CronJobs(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return View{}, err
		}
		if err := fn(cj); err != nil {
			return View{}, err
		}
		updated, err := client.BatchV1().CronJobs(namespace).Update(ctx, cj, metav1.UpdateOptions{})
		if err == nil {
			return toView(updated), nil
		}
		if apierrors.IsConflict(err) {
			last = err
			continue
		}
		return View{}, err
	}
	return View{}, last
}

func (s *Service) prepare(ctx context.Context, cluster, namespace, name string) (store.Cluster, kubernetes.Interface, error) {
	if !validNamespace(namespace) || !validCronJobName(name) {
		return store.Cluster{}, nil, invalidf("invalid namespace or name")
	}
	c, client, err := s.client(ctx, cluster)
	if err != nil {
		return store.Cluster{}, nil, err
	}
	if err := s.allow(c, namespace); err != nil {
		return store.Cluster{}, nil, err
	}
	return c, client, nil
}

func (s *Service) client(ctx context.Context, name string) (store.Cluster, kubernetes.Interface, error) {
	c, err := s.repo.GetClusterByName(ctx, name)
	if err != nil {
		return store.Cluster{}, nil, err
	}
	sig := clusterSig(c)
	s.mu.Lock()
	if e, ok := s.clients[c.ID]; ok && e.sig == sig && e.client != nil {
		s.mu.Unlock()
		return c, e.client, nil
	}
	s.mu.Unlock()
	client, err := s.factory(c)
	if err != nil {
		return store.Cluster{}, nil, err
	}
	s.mu.Lock()
	s.clients[c.ID] = clientEntry{sig: sig, client: client}
	s.mu.Unlock()
	return c, client, nil
}

func (s *Service) namespaces(c store.Cluster, namespace string) ([]string, error) {
	all, names, err := EffectiveAllow(s.namespaceCap, c.NamespaceAllowlist)
	if err != nil {
		return nil, err
	}
	if namespace == "" {
		if all {
			return []string{""}, nil
		}
		return names, nil
	}
	if err := allowNames(all, names, namespace); err != nil {
		return nil, err
	}
	return []string{namespace}, nil
}

func (s *Service) allow(c store.Cluster, namespace string) error {
	all, names, err := EffectiveAllow(s.namespaceCap, c.NamespaceAllowlist)
	if err != nil {
		return err
	}
	return allowNames(all, names, namespace)
}

func allowNames(all bool, names []string, namespace string) error {
	if all {
		return nil
	}
	for _, n := range names {
		if n == namespace {
			return nil
		}
	}
	return invalidf("namespace %s is outside the allow-list", namespace)
}

func splitAllow(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ValidateSchedule checks the cron dialect the API server actually admits.
// That is robfig's standard parser: 5 fields, or @yearly / @annually / @monthly /
// @weekly / @daily / @midnight / @hourly / @every <duration>. Quartz (6 fields, `?`)
// is rejected. Since Kubernetes 1.29 the schedule string must not contain TZ or
// CRON_TZ; set spec.timeZone instead. ParseStandard panics on a few malformed
// values, so the recover matches the API server's parser wrapper.
func ValidateSchedule(schedule string) error {
	s := strings.TrimSpace(schedule)
	if s == "" {
		return invalidf("schedule is required")
	}
	if strings.Contains(s, "TZ") {
		return invalidf("schedule must not contain TZ or CRON_TZ; set timeZone instead")
	}
	if err := parseStandard(s); err != nil {
		return invalidf("kubernetes CronJob schedule is 5 fields or a standard macro, not Quartz: %s", err.Error())
	}
	return nil
}

func parseStandard(schedule string) error {
	_, err := standardSchedule(schedule)
	return err
}

func standardSchedule(schedule string) (sched cron.Schedule, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("invalid schedule format: %v", r)
		}
	}()
	return cron.ParseStandard(schedule)
}

func validateTimeZone(tz string) error {
	if strings.EqualFold(tz, "Local") {
		return invalidf("timeZone must be an IANA name, not Local")
	}
	if strings.Contains(tz, "//") || strings.HasPrefix(tz, "/") || strings.HasSuffix(tz, "/") {
		return invalidf("invalid timeZone %q", tz)
	}
	for _, part := range strings.Split(tz, "/") {
		if part == "." || part == ".." || strings.HasPrefix(part, "-") || !tzPart.MatchString(part) {
			return invalidf("invalid timeZone %q", tz)
		}
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return invalidf("invalid timeZone %q", tz)
	}
	return nil
}

func validNamespace(ns string) bool {
	return len(ns) > 0 && len(ns) <= 63 && dns1123Label.MatchString(ns)
}

func validCronJobName(name string) bool {
	if name == "" || len(name) > 253 {
		return false
	}
	for _, part := range strings.Split(name, ".") {
		if len(part) > 63 || !dns1123Label.MatchString(part) {
			return false
		}
	}
	return true
}

func toView(cj *batchv1.CronJob) View {
	v := View{
		Name:                       cj.Name,
		Namespace:                  cj.Namespace,
		Schedule:                   cj.Spec.Schedule,
		TimeZone:                   deref(cj.Spec.TimeZone),
		ConcurrencyPolicy:          string(cj.Spec.ConcurrencyPolicy),
		SuccessfulJobsHistoryLimit: cj.Spec.SuccessfulJobsHistoryLimit,
		FailedJobsHistoryLimit:     cj.Spec.FailedJobsHistoryLimit,
		Active:                     len(cj.Status.Active),
	}
	if cj.Spec.Suspend != nil {
		v.Suspend = *cj.Spec.Suspend
	}
	if cj.Status.LastScheduleTime != nil {
		t := cj.Status.LastScheduleTime.Time
		v.LastScheduleTime = &t
	}
	if cj.Status.LastSuccessfulTime != nil {
		t := cj.Status.LastSuccessfulTime.Time
		v.LastSuccessfulTime = &t
	}
	return v
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
