package httpapi

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"
)

type API struct {
	jobs    job.Repository
	workers *worker.Registry
	ttl     time.Duration
}

func New(
	jobs job.Repository,
	workers *worker.Registry,
	ttl time.Duration,
) *gin.Engine {

	api := &API{
		jobs:    jobs,
		workers: workers,
		ttl:     ttl,
	}

	router := gin.New()

	router.Use(gin.Logger())
	router.Use(gin.Recovery())

	router.GET("/health", api.health)

	v1 := router.Group("/api/v1")

	v1.POST("/jobs", api.createJob)
	v1.GET("/jobs", api.listJobs)
	v1.GET("/jobs/:id", api.getJob)

	v1.GET("/workers", api.listWorkers)
	v1.GET("/workers/:id", api.getWorker)

	return router
}

func (a *API) health(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"status": "ok",
	})
}
