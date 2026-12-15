package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"
	"github.com/whoAngeel/worker/internal/workercontrol"
)

type fakeWorkerControl struct {
	mu   sync.Mutex
	rows map[string]workercontrol.Desired
}

func newFakeWorkerControl() *fakeWorkerControl {
	return &fakeWorkerControl{rows: make(map[string]workercontrol.Desired)}
}

func (f *fakeWorkerControl) Get(_ context.Context, workerID string) (workercontrol.Desired, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.rows[workerID]
	if !ok {
		return workercontrol.Desired{}, workercontrol.ErrNotFound
	}
	return d, nil
}

func (f *fakeWorkerControl) Set(_ context.Context, workerID string, mode workercontrol.Mode, at time.Time) (workercontrol.Desired, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	at = at.UTC().Truncate(time.Millisecond)
	prev, ok := f.rows[workerID]
	if ok && prev.Mode == mode {
		return prev, false, nil
	}
	rev := prev.Revision + 1
	if !ok {
		rev = 1
	}
	d := workercontrol.Desired{WorkerID: workerID, Mode: mode, Revision: rev, UpdatedAt: at}
	f.rows[workerID] = d
	return d, true, nil
}

func (f *fakeWorkerControl) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.rows)
}

const testAuthToken = "secret-token"

func newWorkerControlRouter(t *testing.T, withControl bool, auth bool) (*gin.Engine, *fakeWorkerControl) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	repo := newFakeWorkerControl()
	opts := []Option{}
	if withControl {
		opts = append(opts, WithWorkerControl(repo))
	}
	if auth {
		opts = append(opts, WithAuthToken(testAuthToken))
	}
	router := New(job.NewMemoryRepository(job.NewStore()), worker.NewRegistry(), 30*time.Second, opts...)
	return router, repo
}

func availabilityRequest(router http.Handler, method, target, body string, token bool) *httptest.ResponseRecorder {
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, target, nil)
	} else {
		req = httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	if token {
		req.Header.Set("Authorization", "Bearer "+testAuthToken)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestWorkerAvailabilityPutGetRevisions(t *testing.T) {
	router, repo := newWorkerControlRouter(t, true, true)
	target := "/api/v1/workers/desktop-01/availability"

	put := func(mode string) setWorkerAvailabilityResponse {
		t.Helper()
		rec := availabilityRequest(router, http.MethodPut, target, `{"desired_mode":"`+mode+`"}`, true)
		if rec.Code != http.StatusOK {
			t.Fatalf("PUT %s status = %d, body %s", mode, rec.Code, rec.Body)
		}
		return decode[setWorkerAvailabilityResponse](t, rec)
	}

	first := put("enabled")
	if !first.Changed || first.DesiredMode != "enabled" || first.Revision != 1 || first.WorkerID != "desktop-01" {
		t.Fatalf("first PUT = %+v", first)
	}
	if first.UpdatedAt.Location() != time.UTC {
		t.Fatalf("updated_at location = %v, want UTC", first.UpdatedAt.Location())
	}

	getRec := availabilityRequest(router, http.MethodGet, target, "", true)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body %s", getRec.Code, getRec.Body)
	}
	got := decode[WorkerAvailabilityResponse](t, getRec)
	if got.WorkerID != "desktop-01" || got.DesiredMode != "enabled" || got.Revision != 1 {
		t.Fatalf("GET = %+v", got)
	}

	second := put("paused")
	if !second.Changed || second.DesiredMode != "paused" || second.Revision != 2 {
		t.Fatalf("second PUT = %+v", second)
	}
	third := put("enabled")
	if !third.Changed || third.DesiredMode != "enabled" || third.Revision != 3 {
		t.Fatalf("third PUT = %+v", third)
	}
	repeat := put("enabled")
	if repeat.Changed || repeat.DesiredMode != "enabled" || repeat.Revision != 3 ||
		!repeat.UpdatedAt.Equal(third.UpdatedAt) {
		t.Fatalf("repeat PUT = %+v", repeat)
	}
	if repo.count() != 1 {
		t.Fatalf("rows = %d, want 1", repo.count())
	}
}

func TestWorkerAvailabilityUnknownWorkerWorks(t *testing.T) {
	router, _ := newWorkerControlRouter(t, true, true)
	target := "/api/v1/workers/never-registered/availability"

	rec := availabilityRequest(router, http.MethodPut, target, `{"desired_mode":"paused"}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT unknown worker status = %d, body %s", rec.Code, rec.Body)
	}
	getRec := availabilityRequest(router, http.MethodGet, target, "", true)
	if getRec.Code != http.StatusOK || decode[WorkerAvailabilityResponse](t, getRec).DesiredMode != "paused" {
		t.Fatalf("GET unknown worker = %d %s", getRec.Code, getRec.Body)
	}
}

func TestWorkerAvailabilityValidation(t *testing.T) {
	router, repo := newWorkerControlRouter(t, true, true)

	badIDs := []string{
		"a%20b",
		"a:b",
		strings.Repeat("a", 65),
		"-leading",
	}
	for _, id := range badIDs {
		for _, method := range []string{http.MethodGet, http.MethodPut} {
			body := ""
			if method == http.MethodPut {
				body = `{"desired_mode":"paused"}`
			}
			rec := availabilityRequest(router, method, "/api/v1/workers/"+id+"/availability", body, true)
			if rec.Code != http.StatusBadRequest || decode[map[string]string](t, rec)["error"] != "invalid worker_id" {
				t.Fatalf("%s id %q = %d %s", method, id, rec.Code, rec.Body)
			}
		}
	}

	// An encoded slash splits the path segment: the route does not match,
	// so the request ends in 404 without reaching the repository.
	rec := availabilityRequest(router, http.MethodPut, "/api/v1/workers/a%2Fb/availability", `{"desired_mode":"paused"}`, true)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("PUT encoded slash = %d, want 404", rec.Code)
	}

	bodies := map[string]string{
		"unknown mode":  `{"desired_mode":"disabled"}`,
		"unknown field": `{"desired_mode":"paused","extra":true}`,
		"extra data":    `{"desired_mode":"paused"}{"desired_mode":"enabled"}`,
		"empty body":    ``,
	}
	for name, body := range bodies {
		rec := availabilityRequest(router, http.MethodPut, "/api/v1/workers/desktop-01/availability", body, true)
		if rec.Code != http.StatusBadRequest || decode[map[string]string](t, rec)["error"] != "desired_mode must be enabled or paused" {
			t.Fatalf("%s = %d %s", name, rec.Code, rec.Body)
		}
	}
	if repo.count() != 0 {
		t.Fatalf("rows persisted by invalid requests = %d", repo.count())
	}
}

func TestWorkerAvailabilityGetNotSet(t *testing.T) {
	router, repo := newWorkerControlRouter(t, true, true)

	rec := availabilityRequest(router, http.MethodGet, "/api/v1/workers/desktop-01/availability", "", true)
	if rec.Code != http.StatusNotFound || decode[map[string]string](t, rec)["error"] != "desired mode not set" {
		t.Fatalf("GET unset = %d %s", rec.Code, rec.Body)
	}
	if repo.count() != 0 {
		t.Fatalf("rows = %d, want 0", repo.count())
	}
}

func TestWorkerAvailabilityRequiresToken(t *testing.T) {
	router, repo := newWorkerControlRouter(t, true, true)
	target := "/api/v1/workers/desktop-01/availability"

	getRec := availabilityRequest(router, http.MethodGet, target, "", false)
	if getRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET without token = %d", getRec.Code)
	}
	putRec := availabilityRequest(router, http.MethodPut, target, `{"desired_mode":"paused"}`, false)
	if putRec.Code != http.StatusUnauthorized {
		t.Fatalf("PUT without token = %d", putRec.Code)
	}
	if repo.count() != 0 {
		t.Fatalf("rows persisted without token = %d", repo.count())
	}
}

func TestWorkerAvailabilityUnavailableWithoutOption(t *testing.T) {
	router, _ := newWorkerControlRouter(t, false, true)
	target := "/api/v1/workers/desktop-01/availability"

	for _, method := range []string{http.MethodGet, http.MethodPut} {
		body := ""
		if method == http.MethodPut {
			body = `{"desired_mode":"paused"}`
		}
		rec := availabilityRequest(router, method, target, body, true)
		if rec.Code != http.StatusServiceUnavailable || decode[map[string]string](t, rec)["error"] != "worker control unavailable" {
			t.Fatalf("%s without option = %d %s", method, rec.Code, rec.Body)
		}
	}
}
