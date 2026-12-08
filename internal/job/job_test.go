package job

import (
	"strings"
	"testing"

	"github.com/roundjob/roundjob/internal/store"
)

func TestNormalizeJobAcceptsBusyover(t *testing.T) {
	j := store.Job{
		AppName: "billing", JobDesc: "nightly", Cron: "0 0 0 * * ?",
		RouteStrategy: "busyover", ExecutorHandler: "demo",
	}
	if err := NormalizeJob(&j); err != nil {
		t.Fatal(err)
	}
	if j.RouteStrategy != RouteBusyover {
		t.Fatalf("stored %s", j.RouteStrategy)
	}
	if j.BlockStrategy != BlockSerial || j.GlueType != GlueBean || j.MisfireStrategy != MisfireDoNothing {
		t.Fatalf("defaults %+v", j)
	}
}

func TestNormalizeAppTriggerPathAndAddresses(t *testing.T) {
	a := store.App{AppName: "billing", Title: "Billing", AddressType: AddressManual, AddressList: "http://10.0.0.1:9999/,http://10.0.0.1:9999", TriggerPath: " /trigger "}
	if err := NormalizeApp(&a); err != nil {
		t.Fatal(err)
	}
	if a.TriggerPath != "/trigger" || a.AddressList != "http://10.0.0.1:9999" {
		t.Fatalf("%+v", a)
	}
	a.TriggerPath = "run"
	if err := NormalizeApp(&a); err == nil {
		t.Fatal("relative trigger path")
	}
	a.TriggerPath = ""
	if err := NormalizeApp(&a); err != nil {
		t.Fatal(err)
	}
	if got := ManualAddresses("http://10.0.0.2:9999/, http://10.0.0.2:9999"); len(got) != 1 || got[0] != "http://10.0.0.2:9999" {
		t.Fatalf("%v", got)
	}
}

func TestNormalizeJobRejectsUnknownRoute(t *testing.T) {
	j := store.Job{
		AppName: "billing", JobDesc: "nightly", Cron: "0 0 0 * * ?",
		RouteStrategy: "LFU", ExecutorHandler: "demo",
	}
	err := NormalizeJob(&j)
	if err == nil || !strings.Contains(err.Error(), "BUSYOVER") {
		t.Fatal(err)
	}
}
