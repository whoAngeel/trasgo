package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/whoAngeel/worker/internal/monitor"
)

// WithMonitorEvents wires the coordinator event hub used by the SSE endpoint
// and by the real-time publishers for jobs, workers and availability.
func WithMonitorEvents(hub *monitor.EventHub) Option {
	return func(a *API) {
		if hub != nil {
			a.monitorEvents = hub
		}
	}
}

// getMonitorEvents streams coordinator changes using Server-Sent Events. A
// client recovers coherently by reading a cursor from a REST snapshot first
// and reconnecting with ?after=<cursor> or Last-Event-ID.
func (a *API) getMonitorEvents(c *gin.Context) {
	hub := a.monitorEvents
	if hub == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "event stream unavailable"})
		return
	}

	// Long-lived SSE responses must not inherit the server-wide write/read
	// deadlines configured for short REST requests.
	controller := http.NewResponseController(c.Writer)
	_ = controller.SetWriteDeadline(time.Time{})
	_ = controller.SetReadDeadline(time.Time{})

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
	flushResponse(c, controller)

	after, hasAfter := eventCursorFromRequest(c)
	subscription, err := hub.Subscribe(after, hasAfter)
	if err != nil {
		reason, _ := monitor.IsResync(err)
		if reason == "" {
			reason = monitor.ResyncStreamRestarted
		}
		_ = writeResync(c.Writer, hub.Cursor(), reason)
		flushResponse(c, controller)
		return
	}

	for {
		event, err := subscription.Next(c.Request.Context())
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return
			}
			if reason, ok := monitor.IsResync(err); ok {
				_ = writeResync(c.Writer, hub.Cursor(), reason)
				flushResponse(c, controller)
				return
			}
			return
		}
		if err := writeEvent(c.Writer, event.ID, event.Name, event.Data); err != nil {
			return
		}
		flushResponse(c, controller)
	}
}

func eventCursorFromRequest(c *gin.Context) (string, bool) {
	if after := strings.TrimSpace(c.Query("after")); after != "" {
		return after, true
	}
	if after := strings.TrimSpace(c.GetHeader("Last-Event-ID")); after != "" {
		return after, true
	}
	return "", false
}

func writeEvent(w io.Writer, id, name string, data []byte) error {
	_, err := fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", id, name, data)
	return err
}

func writeResync(w io.Writer, cursor, reason string) error {
	payload, err := json.Marshal(struct {
		Reason string `json:"reason"`
	}{Reason: reason})
	if err != nil {
		return err
	}
	return writeEvent(w, cursor, monitor.EventResync, payload)
}

func flushResponse(c *gin.Context, controller *http.ResponseController) {
	if flusher, ok := c.Writer.(http.Flusher); ok {
		flusher.Flush()
		return
	}
	_ = controller.Flush()
}
