package cronjob

import "testing"

func TestNamespaceCapIsHardUpperBound(t *testing.T) {
	stored, err := NormalizeAllowlist("jobs,billing", "*")
	if err != nil {
		t.Fatal(err)
	}
	if stored != "jobs,billing" {
		t.Fatalf("star stored as %q", stored)
	}
	if _, err := NormalizeAllowlist("jobs", "jobs,kube-system"); err == nil {
		t.Fatal("namespace outside the cap was accepted")
	}
	all, names, err := EffectiveAllow("jobs", "*")
	if err != nil || all || len(names) != 1 || names[0] != "jobs" {
		t.Fatalf("all=%v names=%v err=%v", all, names, err)
	}
	all, names, err = EffectiveAllow("*", "jobs")
	if err != nil || all || len(names) != 1 || names[0] != "jobs" {
		t.Fatalf("cap star all=%v names=%v err=%v", all, names, err)
	}
	all, _, err = EffectiveAllow("*", "*")
	if err != nil || !all {
		t.Fatalf("both star all=%v err=%v", all, err)
	}
	if _, _, err := EffectiveAllow("", "*"); err == nil {
		t.Fatal("empty process cap must deny")
	}
	if _, _, err := EffectiveAllow("jobs", "kube-system"); err == nil {
		t.Fatal("disjoint lists must deny")
	}
	partial, names, err := EffectiveAllow("jobs", "jobs,kube-system")
	if err != nil || partial || len(names) != 1 || names[0] != "jobs" {
		t.Fatalf("stale wider row all=%v names=%v err=%v", partial, names, err)
	}
}
