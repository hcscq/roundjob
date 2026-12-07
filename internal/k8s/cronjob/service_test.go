package cronjob

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/roundjob/roundjob/internal/store"
	"github.com/roundjob/roundjob/internal/store/mem"
)

func testService(t *testing.T, cs kubernetes.Interface, allow string) *Service {
	t.Helper()
	repo := mem.New()
	if _, err := repo.CreateCluster(context.Background(), store.Cluster{
		Name: "dev", KubeconfigPath: "/var/run/roundjob/kubeconfig", NamespaceAllowlist: allow,
	}); err != nil {
		t.Fatal(err)
	}
	return New(repo, func(store.Cluster) (kubernetes.Interface, error) { return cs, nil })
}

func sampleCron(ns, name, schedule string) *batchv1.CronJob {
	return &batchv1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, UID: types.UID("uid-" + name)},
		Spec: batchv1.CronJobSpec{
			Schedule:          schedule,
			ConcurrencyPolicy: batchv1.ForbidConcurrent,
			JobTemplate: batchv1.JobTemplateSpec{
				Spec: batchv1.JobSpec{
					Template: corev1.PodTemplateSpec{
						Spec: corev1.PodSpec{
							RestartPolicy: corev1.RestartPolicyNever,
							Containers:    []corev1.Container{{Name: "job", Image: "busybox"}},
						},
					},
				},
			},
		},
	}
}

func TestListSuspendTriggerEdit(t *testing.T) {
	cs := fake.NewSimpleClientset(sampleCron("jobs", "nightly", "0 2 * * *"))
	svc := testService(t, cs, "jobs")
	ctx := context.Background()

	items, err := svc.List(ctx, "dev", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Name != "nightly" || items[0].Suspend {
		t.Fatalf("%+v", items)
	}
	if _, err := svc.List(ctx, "dev", "kube-system"); err == nil {
		t.Fatal("expected allow-list rejection")
	}

	view, err := svc.Suspend(ctx, "dev", "jobs", "nightly")
	if err != nil || !view.Suspend {
		t.Fatalf("suspend %+v %v", view, err)
	}
	view, err = svc.Resume(ctx, "dev", "jobs", "nightly")
	if err != nil || view.Suspend {
		t.Fatalf("resume %+v %v", view, err)
	}

	sched := "*/5 * * * *"
	limit := int32(2)
	view, err = svc.Update(ctx, "dev", "jobs", "nightly", Update{
		Schedule: &sched, SuccessfulJobsHistoryLimit: &limit,
	})
	if err != nil {
		t.Fatal(err)
	}
	if view.Schedule != sched || view.SuccessfulJobsHistoryLimit == nil || *view.SuccessfulJobsHistoryLimit != 2 {
		t.Fatalf("%+v", view)
	}
	bad := "0 0/1 * * * ?"
	if _, err := svc.Update(ctx, "dev", "jobs", "nightly", Update{Schedule: &bad}); err == nil {
		t.Fatal("quartz schedule must be rejected for Kubernetes CronJobs")
	}

	jobName, err := svc.Trigger(ctx, "dev", "jobs", "nightly")
	if err != nil {
		t.Fatal(err)
	}
	if jobName == "" {
		t.Fatal("empty job name")
	}
	jobs, err := cs.BatchV1().Jobs("jobs").List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs.Items) != 1 {
		t.Fatalf("jobs %d", len(jobs.Items))
	}
	if jobs.Items[0].Annotations["cronjob.kubernetes.io/instantiate"] != "manual" {
		t.Fatalf("annotations %#v", jobs.Items[0].Annotations)
	}
	if jobs.Items[0].Spec.Template.Spec.Containers[0].Image != "busybox" {
		t.Fatal("template not copied")
	}
}

func TestValidateSchedule(t *testing.T) {
	for _, ok := range []string{"0 2 * * *", "@daily", "@hourly", "@every 1h", "*/5 * * * *"} {
		if err := ValidateSchedule(ok); err != nil {
			t.Fatalf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "0 0/1 * * * ?", "* * * * * *", "61 * * * *", "@every nope", "@reboot", "TZ=UTC 0 2 * * *", "CRON_TZ=UTC 0 2 * * *"} {
		if err := ValidateSchedule(bad); err == nil {
			t.Fatalf("expected rejection of %q", bad)
		}
		var input *InputError
		if !errors.As(ValidateSchedule(bad), &input) {
			t.Fatalf("%q: want InputError, got %v", bad, ValidateSchedule(bad))
		}
	}
}

func TestUpdateTimeZoneAndKeepScheduleOnReject(t *testing.T) {
	cs := fake.NewSimpleClientset(sampleCron("jobs", "nightly", "0 2 * * *"))
	svc := testService(t, cs, "jobs")
	ctx := context.Background()
	tz := "UTC"
	view, err := svc.Update(ctx, "dev", "jobs", "nightly", Update{TimeZone: &tz})
	if err != nil || view.TimeZone != "UTC" {
		t.Fatalf("%+v %v", view, err)
	}
	bad := "TZ=UTC 0 3 * * *"
	if _, err := svc.Update(ctx, "dev", "jobs", "nightly", Update{Schedule: &bad}); err == nil {
		t.Fatal("TZ= prefix must be rejected; set timeZone instead")
	}
	view, err = svc.Get(ctx, "dev", "jobs", "nightly")
	if err != nil || view.Schedule != "0 2 * * *" || view.TimeZone != "UTC" {
		t.Fatalf("rejected edit changed the object: %+v %v", view, err)
	}
	local := "Local"
	if _, err := svc.Update(ctx, "dev", "jobs", "nightly", Update{TimeZone: &local}); err == nil {
		t.Fatal("Local is not an IANA timeZone")
	}
	policy := "Sometimes"
	if _, err := svc.Update(ctx, "dev", "jobs", "nightly", Update{ConcurrencyPolicy: &policy}); err == nil {
		t.Fatal("expected concurrency rejection")
	}
}

func TestDottedNameAndManualJobName(t *testing.T) {
	cs := fake.NewSimpleClientset(sampleCron("jobs", "nightly.backup", "@daily"))
	svc := testService(t, cs, "jobs")
	ctx := context.Background()
	view, err := svc.Get(ctx, "dev", "jobs", "nightly.backup")
	if err != nil || view.Schedule != "@daily" {
		t.Fatalf("%+v %v", view, err)
	}
	if _, err := svc.Get(ctx, "dev", "Not_A_Namespace", "nightly.backup"); err == nil {
		t.Fatal("expected invalid namespace")
	}
	now := time.Unix(0, 1_700_000_000_000_000_000)
	name, err := manualJobName(strings.Repeat("a", 60), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(name) > 63 || !validCronJobName(name) {
		t.Fatalf("job name %q len %d", name, len(name))
	}
	dotted, err := manualJobName("nightly.backup", now)
	if err != nil || !strings.HasPrefix(dotted, "nightly.backup-") || !validCronJobName(dotted) {
		t.Fatalf("%q %v", dotted, err)
	}
}
