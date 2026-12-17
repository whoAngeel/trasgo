package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/whoAngeel/worker/internal/workercontrol"
)

const maxWorkerAvailabilityBodyBytes = 1 << 10

// WithWorkerControl enables the desired availability endpoints. Without it,
// both endpoints answer 503.
func WithWorkerControl(repo workercontrol.Repository) Option {
	return func(a *API) { a.workerControl = repo }
}

var (
	errWorkerControlUnavailable = gin.H{"error": "worker control unavailable"}
	errWorkerIDInvalid          = gin.H{"error": "invalid worker_id"}
	errDesiredModeInvalid       = gin.H{"error": "desired_mode must be enabled or paused"}
	errDesiredModeNotSet        = gin.H{"error": "desired mode not set"}
)

type WorkerAvailabilityResponse struct {
	WorkerID    string    `json:"worker_id"`
	DesiredMode string    `json:"desired_mode"`
	Revision    uint64    `json:"revision"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type setWorkerAvailabilityResponse struct {
	WorkerAvailabilityResponse
	Changed bool `json:"changed"`
}

type setWorkerAvailabilityRequest struct {
	DesiredMode string `json:"desired_mode"`
}

func toWorkerAvailabilityResponse(d workercontrol.Desired) WorkerAvailabilityResponse {
	return WorkerAvailabilityResponse{
		WorkerID:    d.WorkerID,
		DesiredMode: string(d.Mode),
		Revision:    d.Revision,
		UpdatedAt:   d.UpdatedAt.UTC(),
	}
}

func (a *API) getWorkerAvailability(c *gin.Context) {
	if a.workerControl == nil {
		c.JSON(http.StatusServiceUnavailable, errWorkerControlUnavailable)
		return
	}
	id := c.Param("id")
	if !workercontrol.ValidWorkerID(id) {
		c.JSON(http.StatusBadRequest, errWorkerIDInvalid)
		return
	}

	desired, err := a.workerControl.Get(c.Request.Context(), id)
	if errors.Is(err, workercontrol.ErrNotFound) {
		c.JSON(http.StatusNotFound, errDesiredModeNotSet)
		return
	}
	if err != nil {
		log.Printf("get worker availability: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return
	}
	c.JSON(http.StatusOK, toWorkerAvailabilityResponse(desired))
}

func (a *API) putWorkerAvailability(c *gin.Context) {
	if a.workerControl == nil {
		c.JSON(http.StatusServiceUnavailable, errWorkerControlUnavailable)
		return
	}
	id := c.Param("id")
	if !workercontrol.ValidWorkerID(id) {
		c.JSON(http.StatusBadRequest, errWorkerIDInvalid)
		return
	}

	mode, ok := decodeDesiredMode(c)
	if !ok {
		c.JSON(http.StatusBadRequest, errDesiredModeInvalid)
		return
	}

	desired, changed, err := a.workerControl.Set(c.Request.Context(), id, mode, time.Now())
	if err != nil {
		log.Printf("set worker availability: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return
	}
	if changed && a.monitorEvents != nil {
		a.monitorEvents.PublishAvailability(desired)
	}
	c.JSON(http.StatusOK, setWorkerAvailabilityResponse{
		WorkerAvailabilityResponse: toWorkerAvailabilityResponse(desired),
		Changed:                    changed,
	})
}

// decodeDesiredMode reads one strict JSON object with only desired_mode.
func decodeDesiredMode(c *gin.Context) (workercontrol.Mode, bool) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxWorkerAvailabilityBodyBytes)
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()

	var req setWorkerAvailabilityRequest
	if err := dec.Decode(&req); err != nil {
		return "", false
	}
	// Reject trailing data after the single object.
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return "", false
	}
	mode, err := workercontrol.ParseMode(req.DesiredMode)
	if err != nil {
		return "", false
	}
	return mode, true
}
