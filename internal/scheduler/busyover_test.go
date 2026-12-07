package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/roundjob/roundjob/internal/job"
	"github.com/roundjob/roundjob/internal/protocol/xxl"
)

func TestBusyoverSkipsBusyAndDown(t *testing.T) {
	sched, repo, ex, st := harness(t, nil)
	ctx := context.Background()
	jobs := seed(t, repo, 1, job.RouteBusyover, "0 0 0 * * ?")
	addrs := []string{"http://10.0.0.3:9999/", "http://10.0.0.1:9999/", "http://10.0.0.2:9999/"}
	for _, a := range addrs {
		if err := st.Register(ctx, "billing", a, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	ex.busy["http://10.0.0.1:9999/"] = map[int64]bool{jobs[0].ID: true}
	ex.idleErr["http://10.0.0.2:9999/"] = errors.New("dial timeout")

	res, err := sched.Fire(ctx, jobs[0], time.Now(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Log.TriggerCode != xxl.CodeSuccess || res.Log.ExecutorAddress != "http://10.0.0.3:9999/" {
		t.Fatalf("%+v", res.Log)
	}
	if len(ex.beats) != 0 {
		t.Fatalf("BUSYOVER must not call /beat: %v", ex.beats)
	}
	want := []string{"http://10.0.0.1:9999/", "http://10.0.0.2:9999/", "http://10.0.0.3:9999/"}
	if strings.Join(ex.idles, ",") != strings.Join(want, ",") {
		t.Fatalf("probe order %v", ex.idles)
	}
	if !strings.Contains(res.Log.TriggerMsg, "idleBeat") || !strings.Contains(res.Log.TriggerMsg, "dial timeout") {
		t.Fatalf("msg %s", res.Log.TriggerMsg)
	}
	if ex.count() != 1 {
		t.Fatalf("runs %d", ex.count())
	}
}

func TestBusyoverIsPerJob(t *testing.T) {
	sched, repo, ex, st := harness(t, nil)
	ctx := context.Background()
	jobs := seed(t, repo, 2, job.RouteBusyover, "0 0 0 * * ?")
	for _, a := range []string{"http://10.0.0.2:9999/", "http://10.0.0.1:9999/"} {
		if err := st.Register(ctx, "billing", a, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	// Only job 0 is busy on the first sorted address. Job 1 must still land there.
	ex.busy["http://10.0.0.1:9999/"] = map[int64]bool{jobs[0].ID: true}

	first, err := sched.Fire(ctx, jobs[0], time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := sched.Fire(ctx, jobs[1], time.Date(2024, 3, 1, 0, 0, 1, 0, time.UTC), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.Log.ExecutorAddress != "http://10.0.0.2:9999/" {
		t.Fatalf("job %d address %s msg %s", jobs[0].ID, first.Log.ExecutorAddress, first.Log.TriggerMsg)
	}
	if second.Log.ExecutorAddress != "http://10.0.0.1:9999/" || second.Log.TriggerCode != xxl.CodeSuccess {
		t.Fatalf("job %d address %s msg %s", jobs[1].ID, second.Log.ExecutorAddress, second.Log.TriggerMsg)
	}
}

func TestBusyoverAllBusyDoesNotRun(t *testing.T) {
	sched, repo, ex, st := harness(t, nil)
	ctx := context.Background()
	jobs := seed(t, repo, 1, job.RouteBusyover, "0 0 0 * * ?")
	for _, a := range []string{"http://10.0.0.1:9999/", "http://10.0.0.2:9999/"} {
		if err := st.Register(ctx, "billing", a, time.Minute); err != nil {
			t.Fatal(err)
		}
		ex.busy[a] = map[int64]bool{jobs[0].ID: true}
	}
	res, err := sched.Fire(ctx, jobs[0], time.Now(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Log.TriggerCode != xxl.CodeFail || res.Log.ExecutorAddress != "" || ex.count() != 0 {
		t.Fatalf("log=%+v runs=%d", res.Log, ex.count())
	}
	if !strings.Contains(res.Log.TriggerMsg, "no idle executor") {
		t.Fatalf("msg %s", res.Log.TriggerMsg)
	}
	if strings.Contains(res.Log.TriggerMsg, "no live executor") {
		t.Fatalf("a busy answer is not an empty registry: %s", res.Log.TriggerMsg)
	}
}

func TestBusyoverAllUnreachable(t *testing.T) {
	sched, repo, ex, st := harness(t, nil)
	ctx := context.Background()
	jobs := seed(t, repo, 1, job.RouteBusyover, "0 0 0 * * ?")
	for _, a := range []string{"http://10.0.0.1:9999/", "http://10.0.0.2:9999/"} {
		if err := st.Register(ctx, "billing", a, time.Minute); err != nil {
			t.Fatal(err)
		}
		ex.idleErr[a] = errors.New("down")
	}
	res, err := sched.Fire(ctx, jobs[0], time.Now(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Log.TriggerCode != xxl.CodeFail || ex.count() != 0 {
		t.Fatalf("%+v runs=%d", res.Log, ex.count())
	}
	if !strings.Contains(res.Log.TriggerMsg, "no live executor") {
		t.Fatalf("msg %s", res.Log.TriggerMsg)
	}
}

func TestBusyoverRetryFindsIdleOnNextAttempt(t *testing.T) {
	sched, repo, ex, st := harness(t, nil)
	ctx := context.Background()
	jobs := seed(t, repo, 1, job.RouteBusyover, "0 0 0 * * ?")
	for _, a := range []string{"http://10.0.0.1:9999/", "http://10.0.0.2:9999/"} {
		if err := st.Register(ctx, "billing", a, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	j := jobs[0]
	j.FailRetryCount = 1
	var n int
	ex.onIdle = func(addr string, jobID int64) (int, string, error) {
		n++
		// First pass: both addresses busy. Second pass: only the later address is idle.
		if n <= 2 || addr == "http://10.0.0.1:9999/" {
			return xxl.CodeFail, "busy", nil
		}
		return xxl.CodeSuccess, "ok", nil
	}
	res, err := sched.Fire(ctx, j, time.Now(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Log.TriggerCode != xxl.CodeSuccess || res.Log.ExecutorAddress != "http://10.0.0.2:9999/" {
		t.Fatalf("%+v", res.Log)
	}
	if n != 4 || ex.count() != 1 {
		t.Fatalf("probes=%d runs=%d", n, ex.count())
	}
}
