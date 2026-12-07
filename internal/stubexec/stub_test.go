package stubexec

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/roundjob/roundjob/internal/protocol/xxl"
)

func TestIdleBeatHonorsStickyAndInflight(t *testing.T) {
	ex := New("", "")
	h := ex.Handler()
	if code, _ := postIdle(t, h, 4); code != xxl.CodeSuccess {
		t.Fatalf("idle code %d", code)
	}
	ex.SetBusy(4, true)
	code, msg := postIdle(t, h, 4)
	if code != xxl.CodeFail || !strings.Contains(msg, "running") {
		t.Fatalf("sticky %d %s", code, msg)
	}
	ex.SetBusy(4, false)
	if code, _ := postIdle(t, h, 4); code != xxl.CodeSuccess {
		t.Fatalf("cleared code %d", code)
	}

	ex.mu.Lock()
	ex.inflight = map[int64]int{9: 1}
	ex.mu.Unlock()
	code, msg = postIdle(t, h, 9)
	if code != xxl.CodeFail {
		t.Fatalf("inflight idle %d %s", code, msg)
	}
	ex.markDone(9)
	if code, _ := postIdle(t, h, 9); code != xxl.CodeSuccess {
		t.Fatalf("markDone code %d", code)
	}
}

func postIdle(t *testing.T, h http.Handler, jobID int64) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/idleBeat", strings.NewReader(fmt.Sprintf(`{"jobId":%d}`, jobID)))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var env xxl.ReturnT
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	msg := ""
	if env.Msg != nil {
		msg = *env.Msg
	}
	return env.Code, msg
}
