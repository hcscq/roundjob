package alert

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/roundjob/roundjob/internal/job"
)

func TestWebhookPostsJSONAndRefusesMetadata(t *testing.T) {
	var got Event
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/hook" {
			t.Errorf("path %s", r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &got); err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	policy, err := job.ParseAddressPolicy("", false)
	if err != nil {
		t.Fatal(err)
	}
	hook, err := New(srv.URL+"/hook", time.Second, policy, nil)
	if err != nil {
		t.Fatal(err)
	}
	hook.SetSync(true)
	ev := Event{JobID: 7, AppName: "billing", LogID: 9, AlarmEmail: "a@b.c", Author: "ada", Code: 500, Msg: "no live executor"}
	hook.Notify(ev)
	if got != ev {
		t.Fatalf("%+v", got)
	}
	if _, err := New("http://169.254.169.254/latest", time.Second, policy, nil); err == nil {
		t.Fatal("metadata webhook was accepted")
	}
	policy.Lookup = func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("169.254.169.254")}, nil
	}
	hook.url = "http://evil.test:9999/hook"
	hook.policy = policy
	hook.client.Transport = hook.transport()
	if err := hook.Send(context.Background(), ev); err == nil {
		t.Fatal("rebinding dial succeeded")
	}
}

func TestEmptyWebhookIsNoop(t *testing.T) {
	hook, err := New("", time.Second, job.AddressPolicy{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	hook.Notify(Event{Code: 500})
}
