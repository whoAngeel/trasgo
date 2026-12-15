package httpapi

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/whoAngeel/worker/internal/document"
	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"
	"github.com/whoAngeel/worker/internal/workercontrol"
)

type API struct {
	jobs    job.Repository
	workers *worker.Registry
	ttl     time.Duration

	// enabledTypes son los tipos de job habilitados en este despliegue.
	// nil significa que no se configuró: se aceptan todos los tipos
	// conocidos por el dominio.
	enabledTypes map[job.Type]struct{}

	// documents is nil when the document endpoints are not wired.
	documents *document.Service

	// authToken protects /api/v1 when set (see WithAuthToken).
	authToken []byte

	// workerControl is nil when the desired availability endpoints are not wired.
	workerControl workercontrol.Repository
}

// Option configura opcionalmente el API HTTP.
type Option func(*API)

// WithEnabledJobTypes restringe la admisión de jobs a los tipos indicados.
//
// Un tipo conocido por el dominio pero ausente de types se rechaza con
// HTTP 422 antes de crear el job y su evento de outbox. La decisión no
// consulta la disponibilidad actual de workers.
func WithEnabledJobTypes(types []job.Type) Option {
	return func(a *API) {
		a.enabledTypes = make(map[job.Type]struct{}, len(types))
		for _, t := range types {
			a.enabledTypes[t] = struct{}{}
		}
	}
}

func New(
	jobs job.Repository,
	workers *worker.Registry,
	ttl time.Duration,
	opts ...Option,
) *gin.Engine {

	api := &API{
		jobs:    jobs,
		workers: workers,
		ttl:     ttl,
	}

	for _, opt := range opts {
		opt(api)
	}

	router := gin.New()
	// The coordinator listens on loopback and no reverse proxy is configured
	// yet: forwarded headers (X-Forwarded-For, X-Real-IP) are never trusted
	// for the client IP.
	_ = router.SetTrustedProxies(nil)

	router.Use(gin.Logger())
	router.Use(gin.Recovery())

	router.GET("/health", api.health)

	v1 := router.Group("/api/v1")
	if len(api.authToken) > 0 {
		v1.Use(requireBearerToken(api.authToken))
	}

	v1.POST("/jobs", api.createJob)
	v1.GET("/jobs", api.listJobs)
	v1.GET("/jobs/:id", api.getJob)

	v1.POST("/documents", api.createDocument)
	v1.GET("/documents/:id", api.getDocument)

	v1.GET("/workers", api.listWorkers)
	v1.GET("/workers/:id", api.getWorker)
	v1.GET("/workers/:id/availability", api.getWorkerAvailability)
	v1.PUT("/workers/:id/availability", api.putWorkerAvailability)

	return router
}

func (a *API) health(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"status": "ok",
	})
}
