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
}
