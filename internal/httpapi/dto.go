package httpapi

import (
	"slices"
	"time"

	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"
)

type CreateJobRequest struct {
	Type  string `json:"type" binding:"required"`
	Input string `json:"input" binding:"required,max=4096"`
}

// JobResponse es el DTO público de Gin. Deliberadamente no incluye
// LeaseToken, LeaseExpiresAt, AcquireRequestID ni Completion: son
// credenciales internas y no deben salir por HTTP ni por logs.
type JobResponse struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	State    string `json:"state"`
	WorkerID string `json:"worker_id,omitempty"`

	DocumentID string `json:"document_id,omitempty"`

	Input    string `json:"input"`
	Progress uint32 `json:"progress"`
	Result   string `json:"result,omitempty"`
	Error    string `json:"error,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

func toJobResponse(j job.Job) JobResponse {
	response := JobResponse{
		ID:         j.ID,
		Type:       string(j.Type),
		State:      string(j.State),
		WorkerID:   j.WorkerID,
		DocumentID: j.DocumentID,
		Input:      j.Input,
		Progress:   j.Progress,
		Result:     j.Result,
		Error:      j.Error,
		CreatedAt:  j.CreatedAt,
		UpdatedAt:  j.UpdatedAt,
	}

	if !j.StartedAt.IsZero() {
		response.StartedAt = &j.StartedAt
	}

	if !j.FinishedAt.IsZero() {
		response.FinishedAt = &j.FinishedAt
	}

	return response
}

// MonitorJobResponse is the safe read-only projection of a job. It omits the
// job input, result and error text, which may contain sensitive parameters or
// document content, and exposes only operational fields.
type MonitorJobResponse struct {
	ID         string     `json:"id"`
	Type       string     `json:"type"`
	State      string     `json:"state"`
	WorkerID   string     `json:"worker_id,omitempty"`
	DocumentID string     `json:"document_id,omitempty"`
	Progress   uint32     `json:"progress"`
	Attempts   uint64     `json:"attempts"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

func toMonitorJobResponse(j job.Job) MonitorJobResponse {
	response := MonitorJobResponse{
		ID:         j.ID,
		Type:       string(j.Type),
		State:      string(j.State),
		WorkerID:   j.WorkerID,
		DocumentID: j.DocumentID,
		Progress:   j.Progress,
		Attempts:   j.Attempt,
		CreatedAt:  j.CreatedAt,
		UpdatedAt:  j.UpdatedAt,
	}

	if !j.StartedAt.IsZero() {
		response.StartedAt = &j.StartedAt
	}

	if !j.FinishedAt.IsZero() {
		response.FinishedAt = &j.FinishedAt
	}

	return response
}

type WorkerAppliedAvailability struct {
	AppliedMode     *string    `json:"applied_mode"`
	AppliedRevision uint64     `json:"applied_revision"`
	ReportedAt      *time.Time `json:"reported_at"`
	Current         bool       `json:"current"`
}

type WorkerResponse struct {
	ID           string                    `json:"id"`
	Hostname     string                    `json:"hostname"`
	GPUModel     string                    `json:"gpu_model"`
	VRAMBytes    uint64                    `json:"vram_bytes"`
	Capabilities []string                  `json:"capabilities"`
	State        string                    `json:"state"`
	RegisteredAt time.Time                 `json:"registered_at"`
	LastSeen     time.Time                 `json:"last_seen"`
	Availability WorkerAppliedAvailability `json:"availability"`
}

func toWorkerResponse(w worker.Worker, state worker.State) WorkerResponse {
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
	availability.Current = availability.AppliedMode != nil &&
		availability.ReportedAt != nil &&
		state != worker.StateOffline

	return WorkerResponse{
		ID:           w.ID,
		Hostname:     w.Hostname,
		GPUModel:     w.GPUModel,
		VRAMBytes:    w.VRAMBytes,
		Capabilities: slices.Clone(w.Capabilities),
		State:        string(state),
		RegisteredAt: w.RegisteredAt,
		LastSeen:     w.LastSeen,
		Availability: availability,
	}
}
