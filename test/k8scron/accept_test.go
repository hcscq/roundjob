//go:build integration

// Package k8scron accepts RoundJob's CronJob HTTP API against a real Kubernetes
// API server. scripts/k8s-cronjob-it.sh starts kind and sets ROUNDJOB_K8S_IT_KUBECONFIG.
// The test skips when that variable is unset, and it refuses any API server that
// is not on a loopback address.
package k8scron

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	authenticationv1 "k8s.io/api/authentication/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/roundjob/roundjob/internal/api"
	"github.com/roundjob/roundjob/internal/auth"
	"github.com/roundjob/roundjob/internal/config"
	"github.com/roundjob/roundjob/internal/k8s/cronjob"
	"github.com/roundjob/roundjob/internal/metrics"
	"github.com/roundjob/roundjob/internal/protocol/xxl"
	"github.com/roundjob/roundjob/internal/store/mem"
)

func TestCronJobAcceptance(t *testing.T) {
	kubeconfig := os.Getenv("ROUNDJOB_K8S_IT_KUBECONFIG")
	if kubeconfig == "" {
		t.Skip("set ROUNDJOB_K8S_IT_KUBECONFIG (bash scripts/k8s-cronjob-it.sh)")
	}
	adminCfg := mustLoopbackConfig(t, kubeconfig)
	adminClient, err := kubernetes.NewForConfig(adminCfg)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	t.Cleanup(cancel)

	id := fmt.Sprintf("%x", time.Now().UnixNano())
	if len(id) > 8 {
		id = id[len(id)-8:]
	}
	ns := "rj-" + id
	outside := "out-" + id
	roleName := "rj-cron-" + id
	saName := "roundjob"

	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanCancel()
		_ = adminClient.RbacV1().ClusterRoles().Delete(cleanCtx, roleName, metav1.DeleteOptions{})
		_ = adminClient.CoreV1().Namespaces().Delete(cleanCtx, ns, metav1.DeleteOptions{})
		_ = adminClient.CoreV1().Namespaces().Delete(cleanCtx, outside, metav1.DeleteOptions{})
	})

	mustCreateNS(t, ctx, adminClient, ns)
	mustCreateNS(t, ctx, adminClient, outside)
	mustCreateCron(t, ctx, adminClient, ns, "nightly", "0 0 1 1 *")
	mustCreateCron(t, ctx, adminClient, ns, "nightly.backup", "@daily")
	mustCreateCron(t, ctx, adminClient, outside, "noise", "0 0 1 1 *")

	// Same verbs as deploy/helm/roundjob/templates/rbac.yaml.
	if _, err := adminClient.RbacV1().ClusterRoles().Create(ctx, &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: roleName},
		Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{"batch"}, Resources: []string{"cronjobs"}, Verbs: []string{"get", "list", "update"}},
			{APIGroups: []string{"batch"}, Resources: []string{"jobs"}, Verbs: []string{"create"}},
		},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := adminClient.CoreV1().ServiceAccounts(ns).Create(ctx, &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{Name: saName, Namespace: ns},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := adminClient.RbacV1().RoleBindings(ns).Create(ctx, &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: roleName, Namespace: ns},
		RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: roleName},
		Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: saName, Namespace: ns}},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}

	exp := int64(3600)
	tokenReq, err := adminClient.CoreV1().ServiceAccounts(ns).CreateToken(ctx, saName, &authenticationv1.TokenRequest{
		Spec: authenticationv1.TokenRequestSpec{ExpirationSeconds: &exp},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	saKube := writeTokenKubeconfig(t, adminCfg, tokenReq.Status.Token)
	saCfg := mustLoopbackConfig(t, saKube)
	saClient, err := kubernetes.NewForConfig(saCfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := saClient.BatchV1().CronJobs(outside).List(ctx, metav1.ListOptions{}); !apierrors.IsForbidden(err) {
		t.Fatalf("restricted service account should not list %s: %v", outside, err)
	}

	repo := mem.New()
	cfg := config.Config{
		Env: "development", HTTPAddr: ":0", AccessToken: "roundjob-dev-token",
		XXLPrefix: "/xxl-job-admin", TriggerPath: "/run",
		RegistryTTL: time.Minute, TriggerLockTTL: time.Minute,
		ExecutorHTTPTimeout: time.Second, Timezone: "UTC",
		K8sEnabled: true, InstanceID: "k8s-it",
		K8sNamespaceAllowlist: "*", K8sKubeconfigDir: filepath.Dir(saKube),
		SessionTTL: time.Hour, AdminUser: "admin", AdminPassword: "admin",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := auth.Bootstrap(ctx, repo, cfg, logger); err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("viewer-pass"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateUser(ctx, "viewer", string(hash), "VIEWER"); err != nil {
		t.Fatal(err)
	}
	secret, _ := cfg.EffectiveSessionSecret()
	srv := api.New(api.Dependencies{
		Config: cfg, Logger: logger, Repo: repo,
		K8s:     cronjob.New(repo, cronjob.RealFactory(cronjob.Policy{KubeconfigDir: cfg.K8sKubeconfigDir}), cfg.K8sNamespaceAllowlist),
		Metrics: metrics.New(),
		Auth:    auth.New(repo, secret, time.Hour),
		XXL:     &xxl.Handler{},
	})
	httpSrv := httptest.NewServer(srv.Handler())
	t.Cleanup(httpSrv.Close)
	base := httpSrv.URL
	token := login(t, base, "admin", "admin")

	status, raw := do(t, http.MethodPost, base+"/k8s/clusters", token, map[string]any{
		"name": "local", "kubeconfigPath": saKube, "namespaceAllowlist": ns, "token": "nope",
	})
	if status != http.StatusBadRequest {
		t.Fatalf("token in the database must be rejected, got %d %s", status, raw)
	}
	status, raw = do(t, http.MethodPost, base+"/k8s/clusters", token, map[string]any{
		"name": "local", "kubeconfigPath": saKube, "namespaceAllowlist": ns,
	})
	if status != http.StatusCreated {
		t.Fatalf("create cluster %d %s", status, raw)
	}

	var listed struct {
		Items []cronjob.View `json:"items"`
	}
	status, raw = do(t, http.MethodGet, base+"/k8s/cronjobs?cluster=local&namespace="+ns, token, nil)
	if status != http.StatusOK {
		t.Fatalf("list %d %s", status, raw)
	}
	decode(t, raw, &listed)
	if len(listed.Items) != 2 || listed.Items[0].Name != "nightly" || listed.Items[1].Name != "nightly.backup" {
		t.Fatalf("list = %+v", listed.Items)
	}
	status, raw = do(t, http.MethodGet, base+"/k8s/cronjobs?cluster=local", token, nil)
	if status != http.StatusOK {
		t.Fatalf("list allow-list %d %s", status, raw)
	}
	decode(t, raw, &listed)
	if len(listed.Items) != 2 {
		t.Fatalf("allow-list leaked or dropped items: %+v", listed.Items)
	}

	var view cronjob.View
	status, raw = do(t, http.MethodGet, base+"/k8s/cronjobs/local/"+ns+"/nightly.backup", token, nil)
	if status != http.StatusOK {
		t.Fatalf("get dotted name %d %s", status, raw)
	}
	decode(t, raw, &view)
	if view.Schedule != "@daily" || view.Namespace != ns {
		t.Fatalf("get %+v", view)
	}

	status, raw = do(t, http.MethodPost, base+"/k8s/cronjobs", token, map[string]any{"name": "new"})
	if status == http.StatusOK || status == http.StatusCreated {
		t.Fatalf("CronJob create is not a RoundJob API, got %d %s", status, raw)
	}
	status, raw = do(t, http.MethodDelete, base+"/k8s/cronjobs/local/"+ns+"/nightly", token, nil)
	if status == http.StatusOK || status == http.StatusNoContent {
		t.Fatalf("CronJob delete is not a RoundJob API, got %d %s", status, raw)
	}
	if _, err := adminClient.BatchV1().CronJobs(ns).Get(ctx, "nightly", metav1.GetOptions{}); err != nil {
		t.Fatalf("nightly should still exist: %v", err)
	}

	status, raw = do(t, http.MethodPut, base+"/k8s/cronjobs/local/"+ns+"/nightly", token, map[string]any{
		"schedule":                   "*/10 * * * *",
		"timeZone":                   "UTC",
		"concurrencyPolicy":          "Replace",
		"successfulJobsHistoryLimit": 4,
		"failedJobsHistoryLimit":     2,
	})
	if status != http.StatusOK {
		t.Fatalf("update %d %s", status, raw)
	}
	decode(t, raw, &view)
	if view.Schedule != "*/10 * * * *" || view.TimeZone != "UTC" || view.ConcurrencyPolicy != "Replace" ||
		view.SuccessfulJobsHistoryLimit == nil || *view.SuccessfulJobsHistoryLimit != 4 ||
		view.FailedJobsHistoryLimit == nil || *view.FailedJobsHistoryLimit != 2 {
		t.Fatalf("update view %+v", view)
	}
	stored := mustCron(t, ctx, adminClient, ns, "nightly")
	if stored.Spec.Schedule != "*/10 * * * *" || stored.Spec.TimeZone == nil || *stored.Spec.TimeZone != "UTC" ||
		stored.Spec.ConcurrencyPolicy != batchv1.ReplaceConcurrent ||
		stored.Spec.SuccessfulJobsHistoryLimit == nil || *stored.Spec.SuccessfulJobsHistoryLimit != 4 ||
		stored.Spec.FailedJobsHistoryLimit == nil || *stored.Spec.FailedJobsHistoryLimit != 2 {
		t.Fatalf("apiserver cronjob not updated: schedule=%s tz=%v policy=%s", stored.Spec.Schedule, stored.Spec.TimeZone, stored.Spec.ConcurrencyPolicy)
	}

	status, raw = do(t, http.MethodPut, base+"/k8s/cronjobs/local/"+ns+"/nightly", token, map[string]any{
		"schedule": "@every 1h",
	})
	if status != http.StatusOK {
		t.Fatalf("@every %d %s", status, raw)
	}
	stored = mustCron(t, ctx, adminClient, ns, "nightly")
	if stored.Spec.Schedule != "@every 1h" || stored.Spec.TimeZone == nil || *stored.Spec.TimeZone != "UTC" {
		t.Fatalf("partial update dropped fields: schedule=%s tz=%v", stored.Spec.Schedule, stored.Spec.TimeZone)
	}

	for _, body := range []map[string]any{
		{"schedule": "0 0/1 * * * ?"},
		{"schedule": "TZ=UTC 15 4 * * *"},
		{"schedule": "61 * * * *"},
		{"timeZone": "Local"},
		{"timeZone": "Not/AZone"},
		{"concurrencyPolicy": "Sometimes"},
		{"successfulJobsHistoryLimit": 101},
	} {
		status, raw = do(t, http.MethodPut, base+"/k8s/cronjobs/local/"+ns+"/nightly", token, body)
		if status != http.StatusBadRequest {
			t.Fatalf("bad edit %v: %d %s", body, status, raw)
		}
	}
	stored = mustCron(t, ctx, adminClient, ns, "nightly")
	if stored.Spec.Schedule != "@every 1h" {
		t.Fatalf("rejected edit changed schedule to %s", stored.Spec.Schedule)
	}

	status, raw = do(t, http.MethodPost, base+"/k8s/cronjobs/local/"+ns+"/nightly/suspend", token, map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("suspend %d %s", status, raw)
	}
	decode(t, raw, &view)
	if !view.Suspend {
		t.Fatalf("suspend view %+v", view)
	}
	stored = mustCron(t, ctx, adminClient, ns, "nightly")
	if stored.Spec.Suspend == nil || !*stored.Spec.Suspend {
		t.Fatal("apiserver suspend was not set")
	}

	status, raw = do(t, http.MethodPost, base+"/k8s/cronjobs/local/"+ns+"/nightly/trigger", token, map[string]any{})
	if status != http.StatusCreated {
		t.Fatalf("trigger %d %s", status, raw)
	}
	var triggered struct {
		JobName string `json:"jobName"`
	}
	decode(t, raw, &triggered)
	if triggered.JobName == "" {
		t.Fatal("empty job name")
	}
	job, err := adminClient.BatchV1().Jobs(ns).Get(ctx, triggered.JobName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if job.Annotations["cronjob.kubernetes.io/instantiate"] != "manual" || job.Annotations["roundjob.io/triggered-by"] != "console" || job.Annotations["roundjob.io/note"] != "keep" {
		t.Fatalf("annotations %#v", job.Annotations)
	}
	if job.Labels["roundjob.io/from"] != "template" {
		t.Fatalf("labels %#v", job.Labels)
	}
	if len(job.Spec.Template.Spec.Containers) != 1 || job.Spec.Template.Spec.Containers[0].Image != "busybox:1.36" {
		t.Fatalf("template %+v", job.Spec.Template.Spec.Containers)
	}
	if len(job.OwnerReferences) != 1 || job.OwnerReferences[0].Kind != "CronJob" || job.OwnerReferences[0].Name != "nightly" || job.OwnerReferences[0].UID != stored.UID || job.OwnerReferences[0].APIVersion != "batch/v1" {
		t.Fatalf("owner %#v", job.OwnerReferences)
	}
	if job.OwnerReferences[0].Controller == nil || !*job.OwnerReferences[0].Controller {
		t.Fatal("manual job is not a controller child of the CronJob")
	}
	stored = mustCron(t, ctx, adminClient, ns, "nightly")
	if stored.Spec.Suspend == nil || !*stored.Spec.Suspend {
		t.Fatal("trigger cleared suspend")
	}
	// Kubernetes 1.37 leaves status.active empty for this Job and emits UnexpectedJob.
	// The Job controller still creates the Pod from the template.
	waitManualJob(t, ctx, adminClient, ns, "nightly", triggered.JobName)

	status, raw = do(t, http.MethodPost, base+"/k8s/cronjobs/local/"+ns+"/nightly/resume", token, map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("resume %d %s", status, raw)
	}
	stored = mustCron(t, ctx, adminClient, ns, "nightly")
	if stored.Spec.Suspend == nil || *stored.Spec.Suspend {
		t.Fatal("apiserver resume was not set")
	}

	status, raw = do(t, http.MethodGet, base+"/k8s/cronjobs?cluster=local&namespace="+outside, token, nil)
	if status != http.StatusBadRequest {
		t.Fatalf("outside allow-list %d %s", status, raw)
	}
	status, raw = do(t, http.MethodGet, base+"/k8s/cronjobs/local/"+ns+"/missing", token, nil)
	if status != http.StatusNotFound {
		t.Fatalf("missing %d %s", status, raw)
	}
	status, raw = do(t, http.MethodGet, base+"/k8s/cronjobs/local/Not_A_Namespace/nightly", token, nil)
	if status != http.StatusBadRequest {
		t.Fatalf("bad namespace %d %s", status, raw)
	}

	vtoken := login(t, base, "viewer", "viewer-pass")
	status, raw = do(t, http.MethodPost, vtokenPath(base, ns), vtoken, map[string]any{})
	if status != http.StatusForbidden {
		t.Fatalf("viewer suspend %d %s", status, raw)
	}
	stored = mustCron(t, ctx, adminClient, ns, "nightly")
	if stored.Spec.Suspend != nil && *stored.Spec.Suspend {
		t.Fatal("viewer suspend changed the CronJob")
	}
}

func vtokenPath(base, ns string) string {
	return base + "/k8s/cronjobs/local/" + ns + "/nightly/suspend"
}

func mustCreateNS(t *testing.T, ctx context.Context, client kubernetes.Interface, name string) {
	t.Helper()
	_, err := client.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
}

func mustCreateCron(t *testing.T, ctx context.Context, client kubernetes.Interface, ns, name, schedule string) {
	t.Helper()
	success := int32(3)
	failed := int32(1)
	_, err := client.BatchV1().CronJobs(ns).Create(ctx, &batchv1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: batchv1.CronJobSpec{
			Schedule:                   schedule,
			ConcurrencyPolicy:          batchv1.ForbidConcurrent,
			SuccessfulJobsHistoryLimit: &success,
			FailedJobsHistoryLimit:     &failed,
			JobTemplate: batchv1.JobTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels:      map[string]string{"roundjob.io/from": "template"},
					Annotations: map[string]string{"roundjob.io/note": "keep"},
				},
				Spec: batchv1.JobSpec{
					Template: corev1.PodTemplateSpec{
						Spec: corev1.PodSpec{
							RestartPolicy: corev1.RestartPolicyNever,
							Containers: []corev1.Container{{
								Name:    "job",
								Image:   "busybox:1.36",
								Command: []string{"sleep", "120"},
							}},
						},
					},
				},
			},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
}

func mustCron(t *testing.T, ctx context.Context, client kubernetes.Interface, ns, name string) *batchv1.CronJob {
	t.Helper()
	cj, err := client.BatchV1().CronJobs(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return cj
}

func waitManualJob(t *testing.T, ctx context.Context, client kubernetes.Interface, ns, cronName, jobName string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	var sawPod, sawEvent bool
	var last string
	for time.Now().Before(deadline) {
		if !sawPod {
			pods, err := client.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
			if err != nil {
				t.Fatal(err)
			}
			for i := range pods.Items {
				p := &pods.Items[i]
				if !podForJob(p, jobName) {
					continue
				}
				if len(p.Spec.Containers) != 1 || p.Spec.Containers[0].Image != "busybox:1.36" || p.Spec.RestartPolicy != corev1.RestartPolicyNever {
					t.Fatalf("pod from job template: %+v", p.Spec)
				}
				sawPod = true
				break
			}
			last = fmt.Sprintf("pods=%d", len(pods.Items))
		}
		if !sawEvent {
			events, err := client.CoreV1().Events(ns).List(ctx, metav1.ListOptions{})
			if err != nil {
				t.Fatal(err)
			}
			for i := range events.Items {
				e := &events.Items[i]
				if e.InvolvedObject.Kind == "CronJob" && e.InvolvedObject.Name == cronName && e.Reason == "UnexpectedJob" && strings.Contains(e.Message, jobName) {
					sawEvent = true
					break
				}
			}
		}
		if sawPod && sawEvent {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Second):
		}
	}
	t.Fatalf("manual job %s pod=%v cronjobEvent=%v (%s)", jobName, sawPod, sawEvent, last)
}

func podForJob(p *corev1.Pod, jobName string) bool {
	if p.Labels["job-name"] == jobName || p.Labels["batch.kubernetes.io/job-name"] == jobName {
		return true
	}
	for _, owner := range p.OwnerReferences {
		if owner.Kind == "Job" && owner.Name == jobName {
			return true
		}
	}
	return false
}

func mustLoopbackConfig(t *testing.T, path string) *rest.Config {
	t.Helper()
	cfg, err := clientcmd.BuildConfigFromFlags("", path)
	if err != nil {
		t.Fatal(err)
	}
	host := cfg.Host
	u, err := url.Parse(host)
	if err != nil {
		t.Fatal(err)
	}
	name := u.Hostname()
	if name != "127.0.0.1" && name != "localhost" && name != "::1" {
		t.Fatalf("refusing non-loopback Kubernetes API %q", host)
	}
	return cfg
}

func writeTokenKubeconfig(t *testing.T, admin *rest.Config, token string) string {
	t.Helper()
	ca := append([]byte(nil), admin.CAData...)
	if len(ca) == 0 && admin.CAFile != "" {
		b, err := os.ReadFile(admin.CAFile)
		if err != nil {
			t.Fatal(err)
		}
		ca = b
	}
	if len(ca) == 0 {
		t.Fatal("admin kubeconfig has no certificate authority")
	}
	cfg := clientcmdapi.Config{
		Clusters: map[string]*clientcmdapi.Cluster{
			"roundjob-it": {Server: admin.Host, CertificateAuthorityData: ca},
		},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{
			"roundjob-it": {Token: token},
		},
		Contexts: map[string]*clientcmdapi.Context{
			"roundjob-it": {Cluster: "roundjob-it", AuthInfo: "roundjob-it"},
		},
		CurrentContext: "roundjob-it",
	}
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := clientcmd.WriteToFile(cfg, path); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func login(t *testing.T, base, user, pass string) string {
	t.Helper()
	status, raw := do(t, http.MethodPost, base+"/api/login", "", map[string]any{"username": user, "password": pass})
	if status != http.StatusOK {
		t.Fatalf("login %d %s", status, raw)
	}
	var resp struct {
		Token string `json:"token"`
	}
	decode(t, raw, &resp)
	if resp.Token == "" {
		t.Fatal("empty token")
	}
	return resp.Token
}

func do(t *testing.T, method, url, token string, body any) (int, []byte) {
	t.Helper()
	var buf strings.Builder
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req, err := http.NewRequest(method, url, strings.NewReader(buf.String()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, raw
}

func decode(t *testing.T, raw []byte, dst any) {
	t.Helper()
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatalf("json %s: %v", raw, err)
	}
}
