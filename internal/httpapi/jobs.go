package httpapi

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/whoAngeel/worker/internal/job"
)

func (a *API) createJob(c *gin.Context) {
	var req CreateJobRequest

	c.Request.Body = http.MaxBytesReader(
		c.Writer, c.Request.Body, 16*1024,
	)

	if err := c.ShouldBindJSON(&req); err != nil {
		var sizeErr *http.MaxBytesError

		if errors.As(err, &sizeErr) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{
				"error": "request body too large",
			})
			return
		}

		c.JSON(http.StatusBadRequest, gin.H{
			"error": "bad request",
		})
		return
	}

	// Admisión: un tipo conocido pero no habilitado se rechaza antes de
	// crear el job y su evento de outbox. Un tipo desconocido sigue el
	// contrato existente de job.New (400 "invalid job").
	if jobType := job.Type(req.Type); !a.isTypeEnabled(jobType) {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": fmt.Sprintf(
				"job type %q is not enabled in this deployment", jobType,
			),
		})
		return
	}

	j, err := job.New(
		job.Type(req.Type),
		req.Input,
	)

	if err != nil {
		writeJobError(c, err)
		return
	}

	if err := a.jobs.Create(c.Request.Context(), j); err != nil {
		writeJobError(c, err)
		return
	}

	c.Header("Location", "/api/v1/jobs/"+j.ID)

	c.JSON(
		http.StatusAccepted, toJobResponse(j),
	)
}

// isTypeEnabled indica si t puede admitirse. Solo devuelve false para tipos
// conocidos por el dominio que no están habilitados; los desconocidos se
// dejan pasar para que job.New los rechace con su error de siempre.
func (a *API) isTypeEnabled(t job.Type) bool {
	if a.enabledTypes == nil || !job.IsKnownType(t) {
		return true
	}

	_, ok := a.enabledTypes[t]

	return ok
}

func (a *API) getJob(c *gin.Context) {
	id := c.Param("id")

	j, err := a.jobs.Get(c.Request.Context(), id)
	if err != nil {
		writeJobError(c, err)
		return
	}

	if isReadOnlyRequest(c) {
		c.JSON(http.StatusOK, toMonitorJobResponse(j))
		return
	}
	c.JSON(http.StatusOK, toJobResponse(j))
}
func (a *API) listJobs(c *gin.Context) {
	linkedJobs, err := a.jobs.List(c.Request.Context())
	if err != nil {
		writeJobError(c, err)
		return
	}

	stateParam := c.Query("state")
	if stateParam != "" {
		state, err := job.ParseState(stateParam)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "invalid state",
			})
			return
		}

		filtered := make([]job.Job, 0, len(linkedJobs))
		for _, j := range linkedJobs {
			if j.State == state {
				filtered = append(filtered, j)
			}
		}
		linkedJobs = filtered
	}

	if isReadOnlyRequest(c) {
		response := make([]MonitorJobResponse, 0, len(linkedJobs))
		for _, j := range linkedJobs {
			response = append(response, toMonitorJobResponse(j))
		}
		c.JSON(http.StatusOK, response)
		return
	}

	response := make([]JobResponse, 0, len(linkedJobs))
	for _, j := range linkedJobs {
		response = append(response, toJobResponse(j))
	}

	c.JSON(http.StatusOK, response)
}

func writeJobError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, job.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{
			"error": "job not found",
		})

	case errors.Is(err, job.ErrInvalidJob):
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "invalid job",
		})

	case errors.Is(err, job.ErrDocumentNotFound):
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": "document not found",
		})

	case errors.Is(err, job.ErrDocumentNotReady):
		c.JSON(http.StatusConflict, gin.H{
			"error": "document is not ready",
		})

	case errors.Is(err, job.ErrAlreadyExists),
		errors.Is(err, job.ErrInvalidTransition):
		c.JSON(http.StatusConflict, gin.H{
			"error": err.Error(),
		})

	case errors.Is(err, job.ErrStorageUnavailable):
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": "storage unavailable",
		})

	default:
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": "internal server error",
		})
	}
}
