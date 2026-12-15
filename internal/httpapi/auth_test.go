package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/whoAngeel/worker/internal/document"
	"github.com/whoAngeel/worker/internal/document/documenttest"
	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"
)

const testToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

type authFixture struct {
	router  *gin.Engine
	jobs    *job.Store
	objects *documenttest.Store
}

func newAuthRouter(t *testing.T) authFixture {
	t.Helper()
	jobs := job.NewStore()
	objects := documenttest.NewStore()
	service := document.NewService(documenttest.NewRepository(), objects)
	service.TempDir = t.TempDir()
	router := New(
		job.NewMemoryRepository(jobs), worker.NewRegistry(), 30*time.Second,
		WithDocuments(service), WithAuthToken(testToken),
	)
	return authFixture{router: router, jobs: jobs, objects: objects}
}

func serve(router *gin.Engine, method, path, body, authorization string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestAuthValidTokenAllowsAccess(t *testing.T) {
	f := newAuthRouter(t)
	for _, header := range []string{"Bearer " + testToken, "bearer " + testToken} {
		rec := serve(f.router, http.MethodGet, "/api/v1/jobs", "", header)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/jobs with %q... = %d, want 200", header[:7], rec.Code)
		}
	}
}

func TestAuthRejectsMissingWrongAndMalformedCredentials(t *testing.T) {
	f := newAuthRouter(t)
	headers := map[string]string{
		"missing":        "",
		"wrong token":    "Bearer " + strings.Repeat("f", len(testToken)),
		"token prefix":   "Bearer " + testToken[:32],
		"basic scheme":   "Basic " + testToken,
		"no scheme":      testToken,
		"empty token":    "Bearer ",
		"double space":   "Bearer  " + testToken,
		"trailing value": "Bearer " + testToken + " extra",
	}
	routes := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/jobs"},
		{http.MethodGet, "/api/v1/jobs/some-id"},
		{http.MethodPost, "/api/v1/jobs"},
		{http.MethodGet, "/api/v1/workers"},
		{http.MethodGet, "/api/v1/workers/w1"},
		{http.MethodPost, "/api/v1/documents"},
		{http.MethodGet, "/api/v1/documents/some-id"},
	}
	for name, header := range headers {
		for _, route := range routes {
			rec := serve(f.router, route.method, route.path, "", header)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s %s (%s) = %d, want 401", route.method, route.path, name, rec.Code)
			}
			if !strings.HasPrefix(rec.Header().Get("WWW-Authenticate"), "Bearer") {
				t.Fatalf("%s %s (%s): missing WWW-Authenticate Bearer", route.method, route.path, name)
			}
			if strings.Contains(rec.Body.String(), testToken) {
				t.Fatalf("%s %s (%s): response echoes the token", route.method, route.path, name)
			}
		}
	}
}

func TestAuthUnauthorizedRequestsHaveNoSideEffects(t *testing.T) {
	f := newAuthRouter(t)
	body := `{"type":"simulation","input":"{}"}`

	rec := serve(f.router, http.MethodPost, "/api/v1/jobs", body, "Bearer wrong")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("POST /api/v1/jobs = %d, want 401", rec.Code)
	}
	if n := len(f.jobs.List()); n != 0 {
		t.Fatalf("jobs after unauthorized POST = %d, want 0", n)
	}

	rec = serve(f.router, http.MethodPost, "/api/v1/documents", "not-a-form", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("POST /api/v1/documents = %d, want 401", rec.Code)
	}
	if f.objects.Puts != 0 {
		t.Fatalf("object store Puts after unauthorized upload = %d, want 0", f.objects.Puts)
	}

	// The same job request with the token is accepted: the 401 above came
	// from the middleware, not from the request itself.
	rec = serve(f.router, http.MethodPost, "/api/v1/jobs", body, "Bearer "+testToken)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("authorized POST /api/v1/jobs = %d, want 202 (body %s)", rec.Code, rec.Body.String())
	}
}

func TestAuthHealthStaysPublic(t *testing.T) {
	f := newAuthRouter(t)
	rec := serve(f.router, http.MethodGet, "/health", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /health = %d, want 200", rec.Code)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"status":"ok"}` {
		t.Fatalf("GET /health body = %s, want minimal status", got)
	}
}

func TestForwardedHeadersAreNotTrusted(t *testing.T) {
	f := newAuthRouter(t)
	var clientIP string
	f.router.GET("/test-client-ip", func(c *gin.Context) { clientIP = c.ClientIP() })

	req := httptest.NewRequest(http.MethodGet, "/test-client-ip", nil)
	req.RemoteAddr = "127.0.0.1:40000"
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	req.Header.Set("X-Real-IP", "203.0.113.8")
	f.router.ServeHTTP(httptest.NewRecorder(), req)

	if clientIP != "127.0.0.1" {
		t.Fatalf("ClientIP() = %q, want the socket peer 127.0.0.1", clientIP)
	}
}
