package httpapi

import (
	"errors"
	"log"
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

	// Create y PublishJob son operaciones independientes: si la publicación
	// falla, el job ya quedó persistido como pending. El Transactional Outbox
	// eliminará esta ventana; el 503 no revierte el Create.
	if a.publisher != nil {
		if err := a.publisher.PublishJob(
			c.Request.Context(),
			j.ID,
		); err != nil {
			log.Printf(
				"httpapi: publish job %s: %v",
				j.ID,
				err,
			)
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"error": "job queue unavailable",
			})
			return
		}
	}

	c.Header("Location", "/api/v1/jobs/"+j.ID)

	c.JSON(
		http.StatusAccepted, toJobResponse(j),
	)
}

func (a *API) getJob(c *gin.Context) {
	id := c.Param("id")

	j, err := a.jobs.Get(c.Request.Context(), id)
	if err != nil {
		writeJobError(c, err)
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
