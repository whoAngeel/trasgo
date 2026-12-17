package httpapi

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/monitor"
	"github.com/whoAngeel/worker/internal/workercontrol"
)

const (
	defaultMonitorJobsLimit = 50
	maxMonitorJobsLimit     = 100

	monitorJobsCursorPrefix = "j1."
)

// monitorWorkerResponse mirrors monitor.MonitorWorker but allows missing
// timestamps to be serialized as null for workers whose in-memory state is
// unavailable after a coordinator restart.
type monitorWorkerResponse struct {
	ID           string                            `json:"id"`
	Hostname     string                            `json:"hostname"`
	GPUModel     string                            `json:"gpu_model"`
	VRAMBytes    uint64                            `json:"vram_bytes"`
	Capabilities []string                          `json:"capabilities"`
	State        string                            `json:"state"`
	RegisteredAt *time.Time                        `json:"registered_at"`
	LastSeen     *time.Time                        `json:"last_seen"`
	Availability monitor.WorkerAppliedAvailability `json:"availability"`
	Stale        bool                              `json:"stale,omitempty"`
	Unavailable  bool                              `json:"unavailable,omitempty"`
}

type monitorWorkersResponse struct {
	Items  []monitorWorkerResponse `json:"items"`
	Cursor string                  `json:"cursor"`
}

type monitorJobsResponse struct {
	Items      []monitor.MonitorJob `json:"items"`
	NextCursor string               `json:"next_cursor,omitempty"`
	Cursor     string               `json:"cursor"`
}

func (a *API) monitorEventCursor() string {
	if a.monitorEvents == nil {
		return "0"
	}
	return a.monitorEvents.Cursor()
}

func toMonitorWorkerResponse(w monitor.MonitorWorker) monitorWorkerResponse {
	response := monitorWorkerResponse{
		ID:           w.ID,
		Hostname:     w.Hostname,
		GPUModel:     w.GPUModel,
		VRAMBytes:    w.VRAMBytes,
		Capabilities: slices.Clone(w.Capabilities),
		State:        w.State,
		Availability: w.Availability,
		Stale:        w.Stale,
		Unavailable:  w.Unavailable,
	}
	if response.Capabilities == nil {
		response.Capabilities = []string{}
	}
	if !w.RegisteredAt.IsZero() {
		registeredAt := w.RegisteredAt
		response.RegisteredAt = &registeredAt
	}
	if !w.LastSeen.IsZero() {
		lastSeen := w.LastSeen
		response.LastSeen = &lastSeen
	}
	return response
}

// monitorWorkerProjections merges the in-memory worker registry with persisted
// desired availability rows. Persisted workers absent from memory (for example
// after a coordinator restart) are represented as unavailable until they report
// again.
func (a *API) monitorWorkerProjections(ctx context.Context, now time.Time) []monitor.MonitorWorker {
	projected := make([]monitor.MonitorWorker, 0)
	seen := make(map[string]struct{})

	if a.workers != nil {
		for _, w := range a.workers.List() {
			projected = append(projected, monitor.ProjectWorker(w, now, a.ttl))
			seen[w.ID] = struct{}{}
		}
	}

	if lister, ok := a.workerControl.(workercontrol.ListingRepository); ok {
		if desiredRows, err := lister.List(ctx); err == nil {
			for _, desired := range desiredRows {
				if _, exists := seen[desired.WorkerID]; exists {
					continue
				}
				seen[desired.WorkerID] = struct{}{}
				projected = append(projected, monitor.UnavailableWorker(desired.WorkerID))
			}
		}
	}

	slices.SortFunc(projected, func(a, b monitor.MonitorWorker) int {
		return cmp.Compare(a.ID, b.ID)
	})
	return projected
}

func (a *API) getMonitorOverview(c *gin.Context) {
	ctx := c.Request.Context()
	// Capture the event cursor before reading any snapshot data so events
	// published during those reads remain replayable after the snapshot.
	cursor := a.monitorEventCursor()

	health := a.monitorHealth.CheckWithCursor(ctx, cursor)
	if a.monitorEvents != nil {
		a.monitorEvents.PublishHealthIfChanged(health)
	}

	now := time.Now()
	workers := a.monitorWorkerProjections(ctx, now)

	jobs, err := a.jobs.List(ctx)
	if err != nil {
		writeJobError(c, err)
		return
	}

	c.JSON(http.StatusOK, monitor.OverviewSnapshot{
		CheckedAt:    health.CheckedAt,
		Cursor:       cursor,
		Coordinator:  health.Coordinator,
		Dependencies: health.Dependencies,
		Workers:      monitor.SummarizeWorkers(workers),
		Jobs:         monitor.SummarizeJobs(jobs),
	})
}

func (a *API) listMonitorWorkers(c *gin.Context) {
	ctx := c.Request.Context()
	cursor := a.monitorEventCursor()

	projected := a.monitorWorkerProjections(ctx, time.Now())
	items := make([]monitorWorkerResponse, 0, len(projected))
	for _, w := range projected {
		items = append(items, toMonitorWorkerResponse(w))
	}

	c.JSON(http.StatusOK, monitorWorkersResponse{
		Items:  items,
		Cursor: cursor,
	})
}

func (a *API) getMonitorWorker(c *gin.Context) {
	ctx := c.Request.Context()
	id := c.Param("id")

	if a.workers != nil {
		if w, exists := a.workers.Get(id); exists {
			c.JSON(
				http.StatusOK,
				toMonitorWorkerResponse(monitor.ProjectWorker(w, time.Now(), a.ttl)),
			)
			return
		}
	}

	if a.workerControl != nil && workercontrol.ValidWorkerID(id) {
		_, err := a.workerControl.Get(ctx, id)
		if err == nil {
			c.JSON(
				http.StatusOK,
				toMonitorWorkerResponse(monitor.UnavailableWorker(id)),
			)
			return
		}
		if !errors.Is(err, workercontrol.ErrNotFound) {
			c.JSON(http.StatusInternalServerError, gin.H{
				"error": "internal server error",
			})
			return
		}
	}

	c.JSON(http.StatusNotFound, gin.H{
		"error": "worker not found",
	})
}

type monitorJobsPageCursor struct {
	Version   int    `json:"v"`
	CreatedAt int64  `json:"t"`
	ID        string `json:"id"`
}

func encodeMonitorJobsCursor(j monitor.MonitorJob) string {
	payload, err := json.Marshal(monitorJobsPageCursor{
		Version:   1,
		CreatedAt: j.CreatedAt.UnixNano(),
		ID:        j.ID,
	})
	if err != nil {
		return ""
	}
	return monitorJobsCursorPrefix + base64.RawURLEncoding.EncodeToString(payload)
}

func decodeMonitorJobsCursor(raw string) (monitorJobsPageCursor, error) {
	encoded, ok := strings.CutPrefix(raw, monitorJobsCursorPrefix)
	if !ok || encoded == "" {
		return monitorJobsPageCursor{}, errors.New("invalid monitor jobs cursor")
	}
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return monitorJobsPageCursor{}, errors.New("invalid monitor jobs cursor")
	}
	var cursor monitorJobsPageCursor
	if err := json.Unmarshal(data, &cursor); err != nil {
		return monitorJobsPageCursor{}, errors.New("invalid monitor jobs cursor")
	}
	if cursor.Version != 1 || cursor.ID == "" {
		return monitorJobsPageCursor{}, errors.New("invalid monitor jobs cursor")
	}
	return cursor, nil
}

func parseMonitorJobsLimit(raw string) (int, bool) {
	if raw == "" {
		return defaultMonitorJobsLimit, true
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return 0, false
	}
	if value > maxMonitorJobsLimit {
		value = maxMonitorJobsLimit
	}
	return value, true
}

func (a *API) listMonitorJobs(c *gin.Context) {
	ctx := c.Request.Context()
	cursor := a.monitorEventCursor()

	var stateFilter job.State
	if stateParam := c.Query("state"); stateParam != "" {
		state, err := job.ParseState(stateParam)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid state"})
			return
		}
		stateFilter = state
	}

	var typeFilter job.Type
	if typeParam := c.Query("type"); typeParam != "" {
		jobType := job.Type(typeParam)
		if !job.IsKnownType(jobType) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid type"})
			return
		}
		typeFilter = jobType
	}

	limit, ok := parseMonitorJobsLimit(c.Query("limit"))
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid limit"})
		return
	}

	var pageCursor *monitorJobsPageCursor
	if rawCursor := c.Query("cursor"); rawCursor != "" {
		decoded, err := decodeMonitorJobsCursor(rawCursor)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid cursor"})
			return
		}
		pageCursor = &decoded
	}

	query := strings.ToLower(strings.TrimSpace(c.Query("q")))
	exactID := strings.TrimSpace(c.Query("id"))

	allJobs, err := a.jobs.List(ctx)
	if err != nil {
		writeJobError(c, err)
		return
	}

	sorted := slices.Clone(allJobs)
	// Stable newest-first order with the job identifier as deterministic
	// tie-breaker for jobs created in the same instant.
	slices.SortFunc(sorted, func(a, b job.Job) int {
		at := a.CreatedAt.UnixNano()
		bt := b.CreatedAt.UnixNano()
		if at != bt {
			return cmp.Compare(bt, at)
		}
		return cmp.Compare(b.ID, a.ID)
	})

	items := make([]monitor.MonitorJob, 0, min(limit+1, len(sorted)))
	for _, j := range sorted {
		if stateFilter != "" && j.State != stateFilter {
			continue
		}
		if typeFilter != "" && j.Type != typeFilter {
			continue
		}
		if exactID != "" && j.ID != exactID {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(j.ID), query) {
			continue
		}
		if pageCursor != nil {
			created := j.CreatedAt.UnixNano()
			afterCursor := created < pageCursor.CreatedAt ||
				(created == pageCursor.CreatedAt && j.ID < pageCursor.ID)
			if !afterCursor {
				continue
			}
		}
		items = append(items, monitor.ProjectJob(j))
	}

	var nextCursor string
	if len(items) > limit {
		items = items[:limit]
		nextCursor = encodeMonitorJobsCursor(items[limit-1])
	}

	c.JSON(http.StatusOK, monitorJobsResponse{
		Items:      items,
		NextCursor: nextCursor,
		Cursor:     cursor,
	})
}

func (a *API) getMonitorJob(c *gin.Context) {
	j, err := a.jobs.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeJobError(c, err)
		return
	}
	c.JSON(http.StatusOK, monitor.ProjectJob(j))
}
