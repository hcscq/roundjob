package mem

import (
	"context"
	"errors"
	"sync"
	"testing"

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
