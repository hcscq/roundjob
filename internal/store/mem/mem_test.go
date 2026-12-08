package mem

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/roundjob/roundjob/internal/store"
)

func TestUpsertClusterKeepsConsoleEdit(t *testing.T) {
	s := New()
	ctx := context.Background()
	first, err := s.UpsertClusterByName(ctx, store.Cluster{
		Name: "default", KubeconfigPath: "/var/run/roundjob/kubeconfig", NamespaceAllowlist: "jobs",
	})
	if err != nil {
		t.Fatal(err)
	}
	edited := first
	edited.NamespaceAllowlist = "billing"
	edited.KubeconfigPath = "/var/run/roundjob/other"
	if _, err := s.UpdateCluster(ctx, edited); err != nil {
		t.Fatal(err)
	}
	again, err := s.UpsertClusterByName(ctx, store.Cluster{
		Name: "default", KubeconfigPath: "/tmp/evil", NamespaceAllowlist: "*", InCluster: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != first.ID || again.NamespaceAllowlist != "billing" || again.KubeconfigPath != "/var/run/roundjob/other" || again.InCluster {
		t.Fatalf("restart overwrote the row: %+v", again)
	}
}

func TestUpsertClusterIsAtomic(t *testing.T) {
	s := New()
	ctx := context.Background()
	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.UpsertClusterByName(ctx, store.Cluster{
				Name: "default", NamespaceAllowlist: "ns",
			})
			errCh <- err
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatal(err)
		}
	}
	items, err := s.ListClusters(ctx)
	if err != nil || len(items) != 1 || items[0].NamespaceAllowlist != "ns" {
		t.Fatalf("%+v %v", items, err)
	}
}

func TestMissingAppIsInvalidReference(t *testing.T) {
	s := New()
	_, err := s.CreateJob(context.Background(), store.Job{AppName: "missing", JobDesc: "x"})
	if !errors.Is(err, store.ErrInvalidReference) {
		t.Fatal(err)
	}
	if _, err := s.CreateApp(context.Background(), store.App{AppName: "billing", Title: "Billing"}); err != nil {
		t.Fatal(err)
	}
	job, err := s.CreateJob(context.Background(), store.Job{AppName: "billing", JobDesc: "x"})
	if err != nil {
		t.Fatal(err)
	}
	job.AppName = "missing"
	if _, err := s.UpdateJob(context.Background(), job); !errors.Is(err, store.ErrInvalidReference) {
		t.Fatal(err)
	}
	if err := s.DeleteApp(context.Background(), "billing"); !errors.Is(err, store.ErrInUse) {
		t.Fatal(err)
	}
}

func TestUpdateTriggerResultStoresAttempt(t *testing.T) {
	s := New()
	ctx := context.Background()
	row, err := s.InsertLog(ctx, store.JobLog{JobID: 1, TriggerTime: time.Now(), TriggerTimeMs: 1, Attempt: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateTriggerResult(ctx, row.ID, "http://10.0.0.1:9999", 500, "fail", 3); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetLog(ctx, row.ID)
	if err != nil || got.Attempt != 3 || got.TriggerCode != 500 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestMarkTimeoutsLeavesHandledRows(t *testing.T) {
	s := New()
	ctx := context.Background()
	now := time.Now()
	old := now.Add(-time.Hour)
	handled, err := s.InsertLog(ctx, store.JobLog{JobID: 1, TriggerTime: old, TriggerTimeMs: 1, TriggerCode: 0, HandleCode: 200})
	if err != nil {
		t.Fatal(err)
	}
	open, err := s.InsertLog(ctx, store.JobLog{JobID: 1, TriggerTime: old, TriggerTimeMs: 2, TriggerCode: 0, HandleCode: 0})
	if err != nil {
		t.Fatal(err)
	}
	running, err := s.InsertLog(ctx, store.JobLog{
		JobID: 1, TriggerTime: old, TriggerTimeMs: 3, TriggerCode: 200, HandleCode: 0, ExecutorTimeout: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	timedOut, stale, err := s.MarkTimeouts(ctx, now, now.Add(-time.Minute))
	if err != nil || len(timedOut) != 1 || len(stale) != 1 {
		t.Fatalf("timeouts %d stale %d %v", len(timedOut), len(stale), err)
	}
	got, err := s.GetLog(ctx, handled.ID)
	if err != nil || got.TriggerCode != 0 || got.HandleCode != 200 {
		t.Fatalf("handled row changed %+v", got)
	}
	got, err = s.GetLog(ctx, open.ID)
	if err != nil || got.TriggerCode != 500 || got.HandleCode != 0 {
		t.Fatalf("stale %+v", got)
	}
	got, err = s.GetLog(ctx, running.ID)
	if err != nil || got.HandleCode != 502 {
		t.Fatalf("timeout %+v", got)
	}
}

func TestPurgeLogsDeletesOldestFirst(t *testing.T) {
	prev := purgeBatch
	purgeBatch = 1
	t.Cleanup(func() { purgeBatch = prev })
	s := New()
	ctx := context.Background()
	older := time.Now().Add(-72 * time.Hour)
	newer := time.Now().Add(-48 * time.Hour)
	first, err := s.InsertLog(ctx, store.JobLog{JobID: 1, TriggerTime: older, TriggerTimeMs: 1})
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.InsertLog(ctx, store.JobLog{JobID: 1, TriggerTime: newer, TriggerTimeMs: 2})
	if err != nil {
		t.Fatal(err)
	}
	n, err := s.PurgeLogs(ctx, time.Now().Add(-24*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("purged %d %v", n, err)
	}
	if _, err := s.GetLog(ctx, first.ID); err == nil {
		t.Fatal("oldest row was kept")
	}
	if _, err := s.GetLog(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
}

func TestPurgeLogsDropsOnlyOldRows(t *testing.T) {
	s := New()
	ctx := context.Background()
	if _, err := s.CreateApp(ctx, store.App{AppName: "billing", Title: "Billing"}); err != nil {
		t.Fatal(err)
	}
	job, err := s.CreateJob(ctx, store.Job{AppName: "billing", JobDesc: "x"})
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	recent := time.Now()
	if _, err := s.InsertLog(ctx, store.JobLog{JobID: job.ID, TriggerTime: old, TriggerTimeMs: old.UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	kept, err := s.InsertLog(ctx, store.JobLog{JobID: job.ID, TriggerTime: recent, TriggerTimeMs: recent.UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	n, err := s.PurgeLogs(ctx, time.Now().Add(-24*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("purged %d %v", n, err)
	}
	if _, err := s.GetLog(ctx, kept.ID); err != nil {
		t.Fatal(err)
	}
	// The unique slot of the purged row can be inserted again.
	if _, err := s.InsertLog(ctx, store.JobLog{JobID: job.ID, TriggerTime: old, TriggerTimeMs: old.UnixMilli()}); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateHandleResultRefusesTerminalState(t *testing.T) {
	s := New()
	ctx := context.Background()
	row, err := s.InsertLog(ctx, store.JobLog{JobID: 1, TriggerTime: time.Now(), TriggerTimeMs: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateHandleResult(ctx, row.ID, 200, "done", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateHandleResult(ctx, row.ID, 500, "late", time.Now()); !errors.Is(err, store.ErrTerminal) {
		t.Fatalf("overwrite err %v", err)
	}
	got, err := s.GetLog(ctx, row.ID)
	if err != nil || got.HandleCode != 200 || got.HandleMsg != "done" {
		t.Fatalf("%+v %v", got, err)
	}
}
