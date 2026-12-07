// Package cronjob is a Kubernetes CronJob control plane.
// It lists, suspends, resumes, edits, and triggers CronJobs. Triggering creates
// a Job from the CronJob template. Schedule calculation stays with kube-controller-manager.
package cronjob

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/roundjob/roundjob/internal/store"
)

var (
	nsName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
)

// Factory builds a client for a stored connection reference.
type Factory func(store.Cluster) (kubernetes.Interface, error)

// Service serves the /k8s/cronjobs API.
type Service struct {
	repo    store.Repository
	factory Factory
}

// New wires the control plane.
func New(repo store.Repository, factory Factory) *Service {
	return &Service{repo: repo, factory: factory}
}

// View is the console projection of a CronJob. It is not an XXL job.
type View struct {
	Name                       string     `json:"name"`
	Namespace                  string     `json:"namespace"`
	Schedule                   string     `json:"schedule"`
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

// Update applies a partial spec edit. The schedule is a Kubernetes 5-field cron, not Quartz.
func (s *Service) Update(ctx context.Context, cluster, namespace, name string, upd Update) (View, error) {
	return s.mutate(ctx, cluster, namespace, name, func(cj *batchv1.CronJob) error {
		if upd.Schedule != nil {
			if err := ValidateSchedule(*upd.Schedule); err != nil {
				return err
			}
			cj.Spec.Schedule = strings.TrimSpace(*upd.Schedule)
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
				return fmt.Errorf("concurrencyPolicy must be Allow, Forbid, or Replace")
			}
		}
		if upd.SuccessfulJobsHistoryLimit != nil {
			if *upd.SuccessfulJobsHistoryLimit < 0 || *upd.SuccessfulJobsHistoryLimit > 100 {
				return fmt.Errorf("successfulJobsHistoryLimit out of range")
			}
			cj.Spec.SuccessfulJobsHistoryLimit = upd.SuccessfulJobsHistoryLimit
		}
		if upd.FailedJobsHistoryLimit != nil {
			if *upd.FailedJobsHistoryLimit < 0 || *upd.FailedJobsHistoryLimit > 100 {
				return fmt.Errorf("failedJobsHistoryLimit out of range")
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
	spec := cj.Spec.JobTemplate.Spec.DeepCopy()
	suffix := fmt.Sprintf("-%x", time.Now().UnixNano())
	base := cj.Name
	if max := 63 - len(suffix); len(base) > max {
		base = strings.TrimRight(base[:max], "-")
	}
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
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        base + suffix,
			Namespace:   namespace,
			Labels:      labels,
			Annotations: annotations,
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion:         "batch/v1",
				Kind:               "CronJob",
				Name:               cj.Name,
				UID:                cj.UID,
				Controller:         &yes,
				BlockOwnerDeletion: &yes,
			}},
		},
		Spec: *spec,
	}
	created, err := client.BatchV1().Jobs(namespace).Create(ctx, job, metav1.CreateOptions{})
	if err != nil {
		return "", err
	}
	return created.Name, nil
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
	if !nsName.MatchString(namespace) || !nsName.MatchString(name) {
		return store.Cluster{}, nil, fmt.Errorf("invalid namespace or name")
	}
	c, client, err := s.client(ctx, cluster)
	if err != nil {
		return store.Cluster{}, nil, err
	}
	if err := allow(c, namespace); err != nil {
		return store.Cluster{}, nil, err
	}
	return c, client, nil
}

func (s *Service) client(ctx context.Context, name string) (store.Cluster, kubernetes.Interface, error) {
	c, err := s.repo.GetClusterByName(ctx, name)
	if err != nil {
		return store.Cluster{}, nil, err
	}
	client, err := s.factory(c)
	if err != nil {
		return store.Cluster{}, nil, err
	}
	return c, client, nil
}

func (s *Service) namespaces(c store.Cluster, namespace string) ([]string, error) {
	allowed := splitAllow(c.NamespaceAllowlist)
	if len(allowed) == 0 {
		return nil, fmt.Errorf("cluster %s has an empty namespace allow-list", c.Name)
	}
	star := false
	for _, a := range allowed {
		if a == "*" {
			star = true
		}
	}
	if namespace == "" {
		if star {
			return []string{""}, nil
		}
		return allowed, nil
	}
	if err := allow(c, namespace); err != nil {
		return nil, err
	}
	return []string{namespace}, nil
}

func allow(c store.Cluster, namespace string) error {
	allowed := splitAllow(c.NamespaceAllowlist)
	if len(allowed) == 0 {
		return fmt.Errorf("cluster %s has an empty namespace allow-list", c.Name)
	}
	for _, a := range allowed {
		if a == "*" || a == namespace {
			return nil
		}
	}
	return fmt.Errorf("namespace %s is outside the allow-list", namespace)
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

// ValidateSchedule checks the Kubernetes cron dialect (5 fields, @macros, or TZ= prefix).
// It deliberately does not accept Quartz 6-field expressions.
func ValidateSchedule(schedule string) error {
	s := strings.TrimSpace(schedule)
	if s == "" {
		return fmt.Errorf("schedule is required")
	}
	if strings.HasPrefix(s, "TZ=") || strings.HasPrefix(s, "CRON_TZ=") {
		parts := strings.SplitN(s, " ", 2)
		if len(parts) != 2 {
			return fmt.Errorf("timezone prefix must be followed by a 5-field cron")
		}
		s = strings.TrimSpace(parts[1])
	}
	switch s {
	case "@yearly", "@annually", "@monthly", "@weekly", "@daily", "@midnight", "@hourly":
		return nil
	}
	if strings.HasPrefix(s, "@every ") && len(strings.TrimPrefix(s, "@every ")) > 0 {
		return nil
	}
	if strings.HasPrefix(s, "@") {
		return fmt.Errorf("unsupported schedule macro %q", s)
	}
	if n := len(strings.Fields(s)); n != 5 {
		return fmt.Errorf("kubernetes CronJob schedule uses 5 fields (min hour dom month dow), got %d", n)
	}
	return nil
}

func toView(cj *batchv1.CronJob) View {
	v := View{
		Name:                       cj.Name,
		Namespace:                  cj.Namespace,
		Schedule:                   cj.Spec.Schedule,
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
