package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	maxAPIResponseBytes = 8 << 20 // 8 MiB for JSON snapshots
	maxSSELineBytes     = 1 << 20 // 1 MiB for one SSE line
	upstreamTimeout     = 15 * time.Second
	maxQueryValueLen    = 256
	maxSearchQueryLen   = 200
	maxPathIDLen        = 128
	maxLimitDigits      = 6
)

var (
	errLineTooLong      = errors.New("sse line exceeds limit")
	errResponseTooLarge = errors.New("upstream response exceeds limit")
)

// newJSONClient returns an upstream HTTP client for bounded JSON snapshots.
// It ignores ambient proxy environment variables so the coordinator credential
// only goes to the configured coordinator, and refuses redirects so the
// Authorization header is never replayed to another location.
func newJSONClient() *http.Client {
	transport := newUpstreamTransport(upstreamTimeout)
	return &http.Client{
		Transport:     transport,
		Timeout:       upstreamTimeout,
		CheckRedirect: refuseRedirects,
	}
}

// newSSEClient returns a separate client without an overall timeout for
// long-lived event streams; only connection and response-header timeouts apply.
func newSSEClient() *http.Client {
	transport := newUpstreamTransport(upstreamTimeout)
	return &http.Client{
		Transport:     transport,
		CheckRedirect: refuseRedirects,
	}
}

func newUpstreamTransport(responseHeaderTimeout time.Duration) *http.Transport {
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: responseHeaderTimeout,
		IdleConnTimeout:       60 * time.Second,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   8,
		DisableCompression:    true,
	}
}

func refuseRedirects(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// handleMonitorAPI dispatches only the explicitly allowed read-only monitor
// endpoints. Everything else under /api is rejected before any upstream call.
func (d *dashboard) handleMonitorAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if hasRequestBody(r) {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "request body not allowed")
		return
	}
	const prefix = "/api/v1/monitor/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		writeJSONError(w, http.StatusNotFound, "not found")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, prefix)
	segments := strings.Split(rest, "/")
	if len(segments) == 0 || len(segments) > 2 {
		writeJSONError(w, http.StatusNotFound, "not found")
		return
	}
	resource := segments[0]
	var id string
	if len(segments) == 2 {
		id = segments[1]
		if !validPathID(id) {
			writeJSONError(w, http.StatusNotFound, "not found")
			return
		}
	}

	switch {
	case len(segments) == 1 && resource == "health":
		if !rejectUnexpectedQuery(w, r) {
			return
		}
		d.proxyJSON(w, r, "/api/v1/monitor/health", nil)
	case len(segments) == 1 && resource == "overview":
		if !rejectUnexpectedQuery(w, r) {
			return
		}
		d.proxyJSON(w, r, "/api/v1/monitor/overview", nil)
	case len(segments) == 1 && resource == "workers":
		if !rejectUnexpectedQuery(w, r) {
			return
		}
		d.proxyJSON(w, r, "/api/v1/monitor/workers", nil)
	case len(segments) == 2 && resource == "workers":
		if !rejectUnexpectedQuery(w, r) {
			return
		}
		d.proxyJSON(w, r, "/api/v1/monitor/workers/"+url.PathEscape(id), nil)
	case len(segments) == 1 && resource == "jobs":
		query, ok := parseJobsQuery(r)
		if !ok {
			writeJSONError(w, http.StatusBadRequest, "invalid query")
			return
		}
		d.proxyJSON(w, r, "/api/v1/monitor/jobs", query)
	case len(segments) == 2 && resource == "jobs":
		if !rejectUnexpectedQuery(w, r) {
			return
		}
		d.proxyJSON(w, r, "/api/v1/monitor/jobs/"+url.PathEscape(id), nil)
	case len(segments) == 1 && resource == "events":
		d.proxyEvents(w, r)
	default:
		writeJSONError(w, http.StatusNotFound, "not found")
	}
}

func hasRequestBody(r *http.Request) bool {
	if r.ContentLength > 0 || len(r.TransferEncoding) > 0 {
		return true
	}
	return false
}

// rejectUnexpectedQuery returns false after writing an error when a snapshot
// endpoint received query parameters.
func rejectUnexpectedQuery(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.RawQuery != "" {
		writeJSONError(w, http.StatusBadRequest, "invalid query")
		return false
	}
	return true
}

func validPathID(id string) bool {
	if id == "" || len(id) > maxPathIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		switch {
		case c >= 'a' && c <= 'z',
			c >= 'A' && c <= 'Z',
			c >= '0' && c <= '9',
			c == '-', c == '_', c == '.', c == ':':
		default:
			return false
		}
	}
	return id != "." && id != ".."
}

// parseJobsQuery accepts only the documented job snapshot filters. Each
// parameter must appear once and stay within a small length bound.
func parseJobsQuery(r *http.Request) (url.Values, bool) {
	out := url.Values{}
	if r.URL.RawQuery == "" {
		return out, true
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, false
	}
	for key, list := range values {
		if len(list) != 1 {
			return nil, false
		}
		value := list[0]
		if containsControl(value) {
			return nil, false
		}
		switch key {
		case "cursor":
			if len(value) == 0 || len(value) > maxQueryValueLen || !validCursorChars(value) {
				return nil, false
			}
		case "limit":
			if len(value) == 0 || len(value) > maxLimitDigits || !allDigits(value) {
				return nil, false
			}
		case "state", "type":
			if len(value) == 0 || len(value) > 64 || !validPathID(value) {
				return nil, false
			}
		case "q":
			if len(value) > maxSearchQueryLen {
				return nil, false
			}
		default:
			return nil, false
		}
		out.Set(key, value)
	}
	return out, true
}

func containsControl(value string) bool {
	return strings.ContainsFunc(value, func(r rune) bool { return r < ' ' || r == 0x7f })
}

func validCursorChars(value string) bool {
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case c >= 'a' && c <= 'z',
			c >= 'A' && c <= 'Z',
			c >= '0' && c <= '9',
			c == '.', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

func allDigits(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

func (d *dashboard) proxyJSON(w http.ResponseWriter, r *http.Request, upstreamPath string, query url.Values) {
	target := *d.cfg.CoordinatorURL
	target.Path = strings.TrimRight(target.Path, "/") + upstreamPath
	target.RawPath = ""
	if len(query) > 0 {
		target.RawQuery = query.Encode()
	} else {
		target.RawQuery = ""
	}
	target.Fragment = ""

	ctx, cancel := context.WithTimeout(r.Context(), upstreamTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "upstream request failed")
		return
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+d.cfg.CoordinatorToken)
	req.Header.Set("User-Agent", "trasgo-dashboard")

	resp, err := d.jsonClient.Do(req)
	if err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, "coordinator unavailable")
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// Drain a bounded amount so the upstream connection can be reused,
		// but never relay unsanitized upstream error bodies.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		writeUpstreamStatus(w, resp.StatusCode)
		return
	}

	body, err := readLimited(resp.Body, maxAPIResponseBytes)
	if err != nil {
		if errors.Is(err, errResponseTooLarge) {
			writeJSONError(w, http.StatusBadGateway, "upstream response too large")
			return
		}
		writeJSONError(w, http.StatusBadGateway, "upstream read failed")
		return
	}
	if !json.Valid(body) {
		writeJSONError(w, http.StatusBadGateway, "invalid upstream response")
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func readLimited(reader io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errResponseTooLarge
	}
	return data, nil
}

// writeUpstreamStatus maps coordinator failures to fixed messages so no
// upstream error details, paths, SQL or authentication hints leak.
func writeUpstreamStatus(w http.ResponseWriter, status int) {
	switch status {
	case http.StatusBadRequest:
		writeJSONError(w, http.StatusBadRequest, "bad request")
	case http.StatusNotFound:
		writeJSONError(w, http.StatusNotFound, "not found")
	case http.StatusUnauthorized, http.StatusForbidden:
		writeJSONError(w, http.StatusBadGateway, "upstream authorization failed")
	default:
		writeJSONError(w, http.StatusServiceUnavailable, "coordinator unavailable")
	}
}

// proxyEvents relays the coordinator SSE stream to the browser. It validates
// both the after query and Last-Event-ID header, forwards the opaque cursor
// untouched, flushes every line immediately and closes the downstream stream
// when upstream ends so the browser can mark data stale and reconnect.
func (d *dashboard) proxyEvents(w http.ResponseWriter, r *http.Request) {
	query, ok := parseEventsQuery(r)
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "invalid query")
		return
	}
	lastEventID, ok := singleHeader(r.Header, "Last-Event-ID")
	if !ok || (lastEventID != "" && (!validCursorChars(lastEventID) || len(lastEventID) > maxQueryValueLen)) {
		writeJSONError(w, http.StatusBadRequest, "invalid event cursor")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	select {
	case d.sseSlots <- struct{}{}:
		defer func() { <-d.sseSlots }()
	default:
		writeJSONError(w, http.StatusServiceUnavailable, "too many event streams")
		return
	}

	target := *d.cfg.CoordinatorURL
	target.Path = strings.TrimRight(target.Path, "/") + "/api/v1/monitor/events"
	target.RawPath = ""
	target.RawQuery = query.Encode()
	target.Fragment = ""

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "upstream request failed")
		return
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Authorization", "Bearer "+d.cfg.CoordinatorToken)
	req.Header.Set("User-Agent", "trasgo-dashboard")
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}

	resp, err := d.sseClient.Do(req)
	if err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, "coordinator unavailable")
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		writeUpstreamStatus(w, resp.StatusCode)
		return
	}
	if mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type")); err != nil || !strings.EqualFold(mediaType, "text/event-stream") {
		writeJSONError(w, http.StatusBadGateway, "invalid upstream stream")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	// An initial comment forces a body byte out immediately. Some
	// intermediaries (for example the Vite dev proxy) hold the response
	// headers until the first body byte, which keeps EventSource from ever
	// reaching "open" while the stream is idle. Clients ignore SSE comments.
	if _, err := io.WriteString(w, ": connected\n\n"); err != nil {
		return
	}
	flusher.Flush()

	reader := bufio.NewReaderSize(resp.Body, 32*1024)
	for {
		line, err := readLimitedLine(reader, maxSSELineBytes)
		if len(line) > 0 {
			if _, writeErr := w.Write(line); writeErr != nil {
				return
			}
			flusher.Flush()
		}
		if err != nil {
			return
		}
	}
}

func parseEventsQuery(r *http.Request) (url.Values, bool) {
	out := url.Values{}
	if r.URL.RawQuery == "" {
		return out, true
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, false
	}
	for key, list := range values {
		if key != "after" || len(list) != 1 {
			return nil, false
		}
		value := list[0]
		if value == "" || len(value) > maxQueryValueLen || !validCursorChars(value) {
			return nil, false
		}
		out.Set("after", value)
	}
	return out, true
}

func singleHeader(header http.Header, name string) (string, bool) {
	values := header.Values(name)
	if len(values) == 0 {
		return "", true
	}
	if len(values) > 1 {
		return "", false
	}
	value := values[0]
	if containsControl(value) || len(value) > maxQueryValueLen {
		return "", false
	}
	return value, true
}

// readLimitedLine reads one newline-terminated SSE line with a bounded
// accumulator so a malicious or broken upstream cannot cause unbounded memory
// growth. A final line without a newline is returned together with io.EOF.
func readLimitedLine(reader *bufio.Reader, limit int) ([]byte, error) {
	var buf []byte
	for {
		fragment, err := reader.ReadSlice('\n')
		if len(buf)+len(fragment) > limit {
			return nil, errLineTooLong
		}
		buf = append(buf, fragment...)
		if err == nil {
			return buf, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return buf, err
	}
}

// writeJSONError writes a fixed, secret-free JSON error.
func writeJSONError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(struct {
		Error string `json:"error"`
	}{Error: message})
}
