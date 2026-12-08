package chart_test

import (
	"os"
	"strings"
	"testing"
)

func TestRBACTemplateGrantsCronJobManagement(t *testing.T) {
	b, err := os.ReadFile("templates/rbac.yaml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, needle := range []string{
		"kind: ClusterRole",
		"kind: RoleBinding",
		"kind: ClusterRoleBinding",
		`resources: ["cronjobs"]`,
		`resources: ["jobs"]`,
		`verbs: ["get", "list", "update"]`,
		`verbs: ["create"]`,
	} {
		if !strings.Contains(text, needle) {
			t.Fatalf("rbac template missing %s", needle)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		trim := strings.TrimSpace(line)
		if !strings.HasPrefix(trim, "verbs:") {
			continue
		}
		if strings.Contains(trim, "delete") || strings.Contains(trim, "*") {
			t.Fatalf("verb line grants too much: %s", trim)
		}
	}
	if !strings.Contains(text, "hasKey $seen") {
		t.Fatal("namespace list is not deduped")
	}
}

func TestChartShutdownAndSecret(t *testing.T) {
	dep, err := os.ReadFile("templates/deployment.yaml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(dep)
	for _, needle := range []string{
		"terminationGracePeriodSeconds",
		"failureThreshold: 1",
		"roundjob.secretName",
	} {
		if !strings.Contains(text, needle) {
			t.Fatalf("deployment missing %s", needle)
		}
	}
	secret, err := os.ReadFile("templates/secret.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(secret), "existingSecret") {
		t.Fatal("secret template always renders a Secret")
	}
	values, err := os.ReadFile("values.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(values), "terminationGracePeriodSeconds: 45") || !strings.Contains(string(values), "existingSecret:") {
		t.Fatal("values missing grace period or existingSecret")
	}
}
