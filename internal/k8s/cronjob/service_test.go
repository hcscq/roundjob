package cronjob

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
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
	return New(repo, func(store.Cluster) (kubernetes.Interface, error) { return cs, nil }, allow)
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

func TestHistoryLimitsSurviveOtherEdits(t *testing.T) {
	cj := sampleCron("jobs", "nightly", "0 2 * * *")
	success, failed := int32(8), int32(4)
	tz := "Asia/Shanghai"
	cj.Spec.SuccessfulJobsHistoryLimit = &success
	cj.Spec.FailedJobsHistoryLimit = &failed
	cj.Spec.TimeZone = &tz
	cs := fake.NewSimpleClientset(cj)
	svc := testService(t, cs, "jobs")
	ctx := context.Background()

	items, err := svc.List(ctx, "dev", "jobs")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].SuccessfulJobsHistoryLimit == nil || *items[0].SuccessfulJobsHistoryLimit != 8 ||
		items[0].FailedJobsHistoryLimit == nil || *items[0].FailedJobsHistoryLimit != 4 || items[0].TimeZone != tz {
		t.Fatalf("list dropped limits or time zone: %+v", items)
	}
	got, err := svc.Get(ctx, "dev", "jobs", "nightly")
	if err != nil {
		t.Fatal(err)
	}
	if got.SuccessfulJobsHistoryLimit == nil || *got.SuccessfulJobsHistoryLimit != 8 ||
		got.FailedJobsHistoryLimit == nil || *got.FailedJobsHistoryLimit != 4 {
		t.Fatalf("get dropped limits: %+v", got)
	}

	sched := "15 4 * * 1"
	view, err := svc.Update(ctx, "dev", "jobs", "nightly", Update{Schedule: &sched})
	if err != nil {
		t.Fatal(err)
	}
	if view.Schedule != sched || view.TimeZone != tz ||
		view.SuccessfulJobsHistoryLimit == nil || *view.SuccessfulJobsHistoryLimit != 8 ||
		view.FailedJobsHistoryLimit == nil || *view.FailedJobsHistoryLimit != 4 {
		t.Fatalf("schedule edit reset other fields: %+v", view)
	}

	zero := int32(0)
	bare := sampleCron("jobs", "bare", "@hourly")
	bare.Spec.SuccessfulJobsHistoryLimit = &zero
	if _, err := cs.BatchV1().CronJobs("jobs").Create(ctx, bare, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	view, err = svc.Update(ctx, "dev", "jobs", "bare", Update{Schedule: &sched})
	if err != nil {
		t.Fatal(err)
	}
	if view.SuccessfulJobsHistoryLimit == nil || *view.SuccessfulJobsHistoryLimit != 0 || view.FailedJobsHistoryLimit != nil {
		t.Fatalf("zero limit was not preserved and nil limit was filled in: %+v", view)
	}
}

func TestNextTimes(t *testing.T) {
	from := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}

	five, err := NextTimes("30 4 * * *", "", from, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(five) != 3 || !five[0].Equal(time.Date(2026, 1, 15, 4, 30, 0, 0, time.UTC)) ||
		!five[1].Equal(time.Date(2026, 1, 16, 4, 30, 0, 0, time.UTC)) || five[0].Location().String() != "UTC" {
		t.Fatalf("empty timeZone: %+v", five)
	}

	zoned, err := NextTimes("30 4 * * *", "America/New_York", from, 1)
	if err != nil {
		t.Fatal(err)
	}
	wantNY := time.Date(2026, 1, 15, 4, 30, 0, 0, ny)
	if len(zoned) != 1 || !zoned[0].Equal(wantNY) || zoned[0].Equal(five[0]) {
		t.Fatalf("timeZone not applied: got %s want %s utc %s", zoned[0], wantNY, five[0])
	}

	fromNY := time.Date(2026, 1, 15, 0, 0, 0, 0, ny)
	local, err := NextTimes("0 9 * * *", "  ", fromNY, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !local[0].Equal(time.Date(2026, 1, 15, 9, 0, 0, 0, ny)) {
		t.Fatalf("blank timeZone should use from's location, got %s", local[0])
	}

	hourlyFrom := time.Date(2026, 1, 15, 10, 17, 0, 0, time.UTC)
	hourly, err := NextTimes("@hourly", "UTC", hourlyFrom, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !hourly[0].Equal(time.Date(2026, 1, 15, 11, 0, 0, 0, time.UTC)) ||
		!hourly[1].Equal(time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("@hourly: %+v", hourly)
	}
	// robfig v3.0.1 @every is a fixed delay from the reference instant, not an
	// aligned wall-clock boundary. Kubernetes uses that same parser.
	every, err := NextTimes("@every 1h", "UTC", hourlyFrom, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !every[0].Equal(time.Date(2026, 1, 15, 11, 17, 0, 0, time.UTC)) ||
		!every[1].Equal(time.Date(2026, 1, 15, 12, 17, 0, 0, time.UTC)) {
		t.Fatalf("@every 1h: %+v", every)
	}

	cases := []struct{ schedule, tz, needle string }{
		{"0 0/1 * * * ?", "", "Quartz"},
		{"0 0 12 * * *", "", "5 fields"},
		{"TZ=UTC 0 2 * * *", "", "TZ"},
		{"CRON_TZ=Europe/Paris 0 2 * * *", "", "CRON_TZ"},
		{"0 9 * * *", "Local", "Local"},
		{"0 9 * * *", "local", "Local"},
		{"0 9 * * *", "Not/AZone", "timeZone"},
	}
	for _, tc := range cases {
		_, err := NextTimes(tc.schedule, tc.tz, from, 2)
		if err == nil {
			t.Fatalf("accepted schedule %q timeZone %q", tc.schedule, tc.tz)
		}
		if strings.Contains(err.Error(), "quartz cron must have") {
			t.Fatalf("quartz parser leaked for %q: %v", tc.schedule, err)
		}
		if !strings.Contains(err.Error(), tc.needle) {
			t.Fatalf("schedule %q timeZone %q: %v", tc.schedule, tc.tz, err)
		}
		var input *InputError
		if !errors.As(err, &input) {
			t.Fatalf("schedule %q: want InputError, got %v", tc.schedule, err)
		}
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

func TestProcessCapNarrowsStoredStar(t *testing.T) {
	cs := fake.NewSimpleClientset(
		sampleCron("jobs", "nightly", "0 2 * * *"),
		sampleCron("kube-system", "noise", "0 3 * * *"),
	)
	repo := mem.New()
	if _, err := repo.CreateCluster(context.Background(), store.Cluster{
		Name: "dev", KubeconfigPath: "/var/run/roundjob/kubeconfig", NamespaceAllowlist: "*",
	}); err != nil {
		t.Fatal(err)
	}
	svc := New(repo, func(store.Cluster) (kubernetes.Interface, error) { return cs, nil }, "jobs")
	items, err := svc.List(context.Background(), "dev", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Namespace != "jobs" || items[0].Name != "nightly" {
		t.Fatalf("stored * widened past the process cap: %+v", items)
	}
	if _, err := svc.List(context.Background(), "dev", "kube-system"); err == nil {
		t.Fatal("process cap must reject kube-system even when the row is *")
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

func TestClusterClientIsCachedUntilForgottenOrUpdated(t *testing.T) {
	repo := mem.New()
	ctx := context.Background()
	if _, err := repo.CreateCluster(ctx, store.Cluster{
		Name: "dev", KubeconfigPath: "/var/run/roundjob/kubeconfig", NamespaceAllowlist: "jobs",
	}); err != nil {
		t.Fatal(err)
	}
	cs := fake.NewSimpleClientset()
	var builds int
	svc := New(repo, func(store.Cluster) (kubernetes.Interface, error) {
		builds++
		return cs, nil
	}, "jobs")
	if _, _, err := svc.client(ctx, "dev"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.client(ctx, "dev"); err != nil {
		t.Fatal(err)
	}
	if builds != 1 {
		t.Fatalf("builds %d", builds)
	}
	c, err := repo.GetClusterByName(ctx, "dev")
	if err != nil {
		t.Fatal(err)
	}
	svc.ForgetClient(c.ID)
	if _, _, err := svc.client(ctx, "dev"); err != nil {
		t.Fatal(err)
	}
	if builds != 2 {
		t.Fatalf("forget builds %d", builds)
	}
	c.APIServer = "https://k8s.example"
	if _, err := repo.UpdateCluster(ctx, c); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.client(ctx, "dev"); err != nil {
		t.Fatal(err)
	}
	if builds != 3 {
		t.Fatalf("update builds %d", builds)
	}
}

func TestClusterSigFollowsKubeconfigModTime(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "kube.config")
	if err := os.WriteFile(path, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	c := store.Cluster{KubeconfigPath: path, UpdatedAt: time.Unix(10, 0).UTC()}
	first := clusterSig(c)
	if err := os.Chtimes(path, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if clusterSig(c) == first {
		t.Fatal("kubeconfig mtime did not change the client cache key")
	}
	c.InCluster = true
	inCluster := clusterSig(c)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	if clusterSig(c) != inCluster {
		t.Fatal("in-cluster cache key followed a file it does not open")
	}
}

func TestClusterSigFollowsKubeconfigSize(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "kube.config")
	if err := os.WriteFile(path, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixed := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(path, fixed, fixed); err != nil {
		t.Fatal(err)
	}
	c := store.Cluster{KubeconfigPath: path, UpdatedAt: time.Unix(10, 0).UTC()}
	first := clusterSig(c)
	if err := os.WriteFile(path, []byte("abcd"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, fixed, fixed); err != nil {
		t.Fatal(err)
	}
	if clusterSig(c) == first {
		t.Fatal("kubeconfig size did not change the client cache key")
	}
}

func TestClusterSigFollowsResolvedSymlink(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) string {
		t.Helper()
		path := filepath.Join(dir, name, "kube.config")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("same"), 0o600); err != nil {
			t.Fatal(err)
		}
		fixed := time.Unix(1_700_000_000, 0)
		if err := os.Chtimes(path, fixed, fixed); err != nil {
			t.Fatal(err)
		}
		return path
	}
	a := write("..2024_01_01")
	b := write("..2024_02_02")
	link := filepath.Join(dir, "kube.config")
	if err := os.Symlink(a, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip(err.Error())
		}
		t.Fatal(err)
	}
	c := store.Cluster{KubeconfigPath: link, UpdatedAt: time.Unix(10, 0).UTC()}
	first := clusterSig(c)
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(b, link); err != nil {
		t.Fatal(err)
	}
	if clusterSig(c) == first {
		t.Fatal("kubeconfig ..data retarget did not change the client cache key")
	}
}
