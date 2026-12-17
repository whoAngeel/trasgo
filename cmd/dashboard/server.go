package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const contentSecurityPolicy = "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'"

// dashboard is the independent read-only dashboard HTTP service.
type dashboard struct {
	cfg        config
	indexHTML  []byte
	jsonClient *http.Client
	sseClient  *http.Client
	sseSlots   chan struct{}
}

func newDashboard(cfg config) (*dashboard, error) {
	indexPath := filepath.Join(cfg.StaticDir, "index.html")
	index, err := os.ReadFile(indexPath)
	if err != nil {
		return nil, fmt.Errorf("read dashboard frontend index %q: %w", indexPath, err)
	}
	injected, err := injectRuntimeConfig(index, cfg)
	if err != nil {
		return nil, err
	}
	return &dashboard{
		cfg:        cfg,
		indexHTML:  injected,
		jsonClient: newJSONClient(),
		sseClient:  newSSEClient(),
		sseSlots:   make(chan struct{}, cfg.MaxSSEClients),
	}, nil
}

// injectRuntimeConfig adds a small browser-visible config object containing
// only the environment label and monitor API base path. The coordinator token
// and upstream URL are intentionally absent.
func injectRuntimeConfig(index []byte, cfg config) ([]byte, error) {
	payload, err := json.Marshal(struct {
		Environment    string `json:"environment"`
		MonitorAPIBase string `json:"monitorApiBase"`
	}{
		Environment:    cfg.Environment,
		MonitorAPIBase: "/api/v1/monitor",
	})
	if err != nil {
		return nil, fmt.Errorf("encode dashboard runtime config: %w", err)
	}
	script := []byte(`<script>window.__TRASGO_DASHBOARD_CONFIG__=` + string(payload) + `;</script>`)
	lower := strings.ToLower(string(index))
	if idx := strings.Index(lower, "<head>"); idx >= 0 {
		insertAt := idx + len("<head>")
		out := make([]byte, 0, len(index)+len(script))
		out = append(out, index[:insertAt]...)
		out = append(out, script...)
		out = append(out, index[insertAt:]...)
		return out, nil
	}
	out := make([]byte, 0, len(script)+len(index))
	out = append(out, script...)
	out = append(out, index...)
	return out, nil
}

// ServeHTTP enforces loopback Host/Origin checks, security headers and fixed
// route boundaries. It never accepts write methods.
func (d *dashboard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setSecurityHeaders(w)
	if !isLoopbackHostHeader(r.Host) || !validOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "forbidden origin")
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/") {
		writeJSONError(w, http.StatusBadRequest, "invalid path")
		return
	}

	if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" {
		d.handleMonitorAPI(w, r)
		return
	}
	d.serveStatic(w, r)
}

func setSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", contentSecurityPolicy)
}

func isLoopbackHostHeader(rawHost string) bool {
	if rawHost == "" {
		return false
	}
	host := rawHost
	if h, _, err := net.SplitHostPort(rawHost); err == nil {
		host = h
	} else if strings.HasPrefix(rawHost, "[") && strings.HasSuffix(rawHost, "]") {
		host = strings.TrimSuffix(strings.TrimPrefix(rawHost, "["), "]")
	}
	return host == "127.0.0.1" || strings.EqualFold(host, "localhost")
}

func validOrigin(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return true
	}
	if len(origins) != 1 || origins[0] == "" || origins[0] == "null" {
		return false
	}
	parsed, err := url.Parse(origins[0])
	if err != nil {
		return false
	}
	if !strings.EqualFold(parsed.Scheme, expectedOriginScheme(r)) {
		return false
	}
	if parsed.User != nil || parsed.Host == "" {
		return false
	}
	if parsed.Path != "" || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return false
	}
	if !strings.EqualFold(parsed.Host, r.Host) {
		return false
	}
	return isLoopbackHostHeader(parsed.Host)
}

func expectedOriginScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

func (d *dashboard) serveStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if hasRequestBody(r) {
		http.Error(w, "request body not allowed", http.StatusRequestEntityTooLarge)
		return
	}
	if strings.ContainsRune(r.URL.Path, 0) {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	for _, segment := range strings.Split(r.URL.Path, "/") {
		if segment == ".." || (segment != "." && strings.HasPrefix(segment, ".")) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
	}
	clean := path.Clean("/" + r.URL.Path)
	rel := strings.TrimPrefix(clean, "/")
	if rel == "" || rel == "index.html" {
		d.serveIndex(w, r)
		return
	}

	root := filepath.Clean(d.cfg.StaticDir)
	full := filepath.Join(root, filepath.FromSlash(rel))
	relative, err := filepath.Rel(root, full)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	info, statErr := os.Stat(full)
	if statErr == nil && info.Mode().IsRegular() {
		file, openErr := os.Open(full)
		if openErr != nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		defer file.Close()
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeContent(w, r, filepath.Base(full), info.ModTime(), file)
		return
	}
	if shouldFallbackToIndex(rel) {
		d.serveIndex(w, r)
		return
	}
	http.Error(w, "not found", http.StatusNotFound)
}

func shouldFallbackToIndex(rel string) bool {
	// Client-side detail routes can contain dots in worker identifiers, so
	// route prefixes always fall back to the SPA index before the asset
	// extension heuristic.
	if rel == "workers" || strings.HasPrefix(rel, "workers/") ||
		rel == "jobs" || strings.HasPrefix(rel, "jobs/") {
		return true
	}
	last := path.Base(rel)
	return !strings.Contains(last, ".")
}

func (d *dashboard) serveIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(d.indexHTML)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(d.indexHTML)
}
