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
