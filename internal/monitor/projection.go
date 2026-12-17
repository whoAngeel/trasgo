package monitor

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"
	"github.com/whoAngeel/worker/internal/workercontrol"
)

// MaxLastErrorRunes bounds the sanitized last_error field sent to dashboard
// clients. The raw job error may contain parameters, document content or
// credentials, so it never leaves the coordinator unchanged.
const MaxLastErrorRunes = 200

var (
	urlPattern         = regexp.MustCompile(`(?i)\bhttps?://[^\s]+`)
	bearerPattern      = regexp.MustCompile(`(?i)\b(bearer)\s+[^\s,;]+`)
	secretValuePattern = regexp.MustCompile(`(?i)\b(token|secret|password|passwd|api[_-]?key|authorization|lease_token|acquire_request_id|digest|credential|receipt_token)\s*[:=]\s*[^\s,;]+`)
	longTokenPattern   = regexp.MustCompile(`[A-Za-z0-9+/=_-]{32,}`)
	pathPattern        = regexp.MustCompile(`(?:\b[A-Za-z]:\\|/)(?:[^\s/\\]+[/\\])+[^\s,;]*`)
)

// MonitorJob is the safe operational projection of a job shared by monitor
// snapshots and job.updated SSE events. It never includes input, result,
// lease credentials or raw error text.
type MonitorJob struct {
	ID         string     `json:"id"`
	Type       string     `json:"type"`
	State      string     `json:"state"`
	WorkerID   string     `json:"worker_id,omitempty"`
	DocumentID string     `json:"document_id,omitempty"`
	Progress   uint32     `json:"progress"`
	Attempts   uint64     `json:"attempts"`
	LastError  string     `json:"last_error,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// ProjectJob converts a domain job into its safe monitor projection.
func ProjectJob(j job.Job) MonitorJob {
	lastError := SanitizeError(j.Error)
	if lastError != "" {
		// Defense in depth: if a worker error echoes a job input or result,
		// remove the known value as well before exposing operational text.
		for _, value := range []string{j.Input, j.Result} {
			if len(value) < 8 {
				continue
			}
			lastError = strings.ReplaceAll(lastError, value, "[redacted]")
			if collapsed := collapseWhitespace(value); len(collapsed) >= 8 {
				lastError = strings.ReplaceAll(lastError, collapsed, "[redacted]")
			}
		}
		// Replacing a value with "[redacted]" can grow the text, so enforce
		// the single-line length bound after every redaction pass.
		lastError = truncateMonitorError(lastError)
	}
	projected := MonitorJob{
		ID:         j.ID,
		Type:       string(j.Type),
		State:      string(j.State),
		WorkerID:   j.WorkerID,
		DocumentID: j.DocumentID,
		Progress:   j.Progress,
		Attempts:   j.Attempt,
		LastError:  lastError,
		CreatedAt:  j.CreatedAt,
		UpdatedAt:  j.UpdatedAt,
	}
	if !j.StartedAt.IsZero() {
		started := j.StartedAt
		projected.StartedAt = &started
	}
	if !j.FinishedAt.IsZero() {
		finished := j.FinishedAt
		projected.FinishedAt = &finished
	}
	return projected
}

func collapseWhitespace(raw string) string {
	return strings.Join(strings.Fields(raw), " ")
}

func truncateMonitorError(cleaned string) string {
	if utf8.RuneCountInString(cleaned) > MaxLastErrorRunes {
		runes := []rune(cleaned)
		cleaned = string(runes[:MaxLastErrorRunes-3]) + "..."
	}
	return cleaned
}

// SanitizeError turns an arbitrary operational error into a short, single-line
// message. URLs, credential-like values and path-like tokens are redacted and
// the result is bounded to MaxLastErrorRunes.
func SanitizeError(raw string) string {
	if raw == "" {
		return ""
	}

	cleaned := strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\r', '\t':
			return ' '
		default:
			if r < 0x20 || r == 0x7f {
				return ' '
			}
			return r
		}
	}, raw)
	cleaned = collapseWhitespace(cleaned)
	if cleaned == "" {
		return ""
	}

	cleaned = urlPattern.ReplaceAllString(cleaned, "[url]")
	cleaned = bearerPattern.ReplaceAllString(cleaned, "$1 [redacted]")
	cleaned = secretValuePattern.ReplaceAllString(cleaned, "[redacted]")
	cleaned = longTokenPattern.ReplaceAllString(cleaned, "[redacted]")
	cleaned = pathPattern.ReplaceAllString(cleaned, "[path]")

	return truncateMonitorError(cleaned)
}

// WorkerAppliedAvailability mirrors the availability reported by a worker in
// its heartbeats and acknowledges whether it matches the current connectivity.
type WorkerAppliedAvailability struct {
	AppliedMode     *string    `json:"applied_mode"`
	AppliedRevision uint64     `json:"applied_revision"`
	ReportedAt      *time.Time `json:"reported_at"`
	Current         bool       `json:"current"`
}

// MonitorWorker is the operational worker projection emitted by
// worker.updated. Its fields match the existing worker API projection, with
// optional data-quality markers used by the monitor snapshots.
type MonitorWorker struct {
	ID           string                    `json:"id"`
	Hostname     string                    `json:"hostname"`
	GPUModel     string                    `json:"gpu_model"`
	VRAMBytes    uint64                    `json:"vram_bytes"`
	Capabilities []string                  `json:"capabilities"`
	State        string                    `json:"state"`
	RegisteredAt time.Time                 `json:"registered_at"`
	LastSeen     time.Time                 `json:"last_seen"`
	Availability WorkerAppliedAvailability `json:"availability"`
	// Stale marks a worker whose last heartbeat exceeded the coordinator TTL,
	// so the reported state is kept only as old data.
	Stale bool `json:"stale,omitempty"`
	// Unavailable marks a worker whose effective state is unknown because the
	// in-memory state has not been reported since the coordinator started.
	Unavailable bool `json:"unavailable,omitempty"`
}

// ProjectWorker builds the operational worker projection using the worker's
// effective state at now.
func ProjectWorker(w worker.Worker, now time.Time, ttl time.Duration) MonitorWorker {
	state := w.EffectiveState(now, ttl)
	expired := now.Sub(w.LastSeen) >= ttl

	stateText := string(state)
	unavailable := false
	switch state {
	case worker.StateIdle, worker.StateBusy, worker.StatePaused, worker.StateOffline:
	default:
		// In-memory worker states are lost on a coordinator restart. Until the
		// worker reports again, render them as unavailable instead of inventing
		// an operational state.
		stateText = "unavailable"
		unavailable = true
	}

	availability := WorkerAppliedAvailability{
		AppliedRevision: w.AppliedRevision,
	}
	if w.AppliedMode != "" {
		mode := w.AppliedMode
		availability.AppliedMode = &mode
	}
	if !w.AppliedReportedAt.IsZero() {
		reportedAt := w.AppliedReportedAt.UTC()
		availability.ReportedAt = &reportedAt
	}
	availableState := state == worker.StateIdle ||
		state == worker.StateBusy ||
		state == worker.StatePaused
	availability.Current = availability.AppliedMode != nil &&
		availability.ReportedAt != nil &&
		availableState

	return MonitorWorker{
		ID:           w.ID,
		Hostname:     w.Hostname,
		GPUModel:     w.GPUModel,
		VRAMBytes:    w.VRAMBytes,
		Capabilities: slices.Clone(w.Capabilities),
		State:        stateText,
		RegisteredAt: w.RegisteredAt,
		LastSeen:     w.LastSeen,
		Availability: availability,
		Stale:        expired,
		Unavailable:  unavailable,
	}
}

// UnavailableWorker projects a worker identified by persisted coordinator data
// whose in-memory state is absent (for example after a coordinator restart).
func UnavailableWorker(id string) MonitorWorker {
	return MonitorWorker{
		ID:           id,
		Capabilities: []string{},
		State:        "unavailable",
		Availability: WorkerAppliedAvailability{},
		Stale:        true,
		Unavailable:  true,
	}
}

// AvailabilityUpdated is the payload of availability.updated events.
type AvailabilityUpdated struct {
	WorkerID    string    `json:"worker_id"`
	DesiredMode string    `json:"desired_mode"`
	Revision    uint64    `json:"revision"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ProjectAvailability converts a persisted desired availability into its
// public event payload.
func ProjectAvailability(desired workercontrol.Desired) AvailabilityUpdated {
	return AvailabilityUpdated{
		WorkerID:    desired.WorkerID,
		DesiredMode: string(desired.Mode),
		Revision:    desired.Revision,
		UpdatedAt:   desired.UpdatedAt.UTC(),
	}
}

// HealthUpdated is the payload of health.updated events. The event id carries
// the stream cursor, so the payload intentionally omits the snapshot cursor.
type HealthUpdated struct {
	CheckedAt    time.Time          `json:"checked_at"`
	Coordinator  CoordinatorHealth  `json:"coordinator"`
	Dependencies DependenciesHealth `json:"dependencies"`
}

// ProjectHealth converts a health snapshot into its public event payload.
func ProjectHealth(snapshot HealthResponse) HealthUpdated {
	return HealthUpdated{
		CheckedAt:    snapshot.CheckedAt,
		Coordinator:  snapshot.Coordinator,
		Dependencies: snapshot.Dependencies,
	}
}

// healthSignature ignores check timestamps and captures the observable state
// transitions that justify emitting health.updated.
func healthSignature(update HealthUpdated) string {
	return fmt.Sprintf(
		"%t|%q|%q|%q|%q|%q|%q|%q",
		update.Coordinator.Available,
		update.Coordinator.Version,
		update.Dependencies.NATS.Status,
		update.Dependencies.NATS.Error,
		update.Dependencies.SQLite.Status,
		update.Dependencies.SQLite.Error,
		update.Dependencies.ObjectStorage.Status,
		update.Dependencies.ObjectStorage.Error,
	)
}
