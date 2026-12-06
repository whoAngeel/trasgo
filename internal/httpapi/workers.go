package httpapi

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

func (a *API) getWorker(c *gin.Context) {
	id := c.Param("id")

	w, exists := a.workers.Get(id)
	if !exists {
		c.JSON(http.StatusNotFound, gin.H{
			"error": "worker not found",
		})
		return
	}

	state := w.EffectiveState(time.Now(), a.ttl)

	c.JSON(http.StatusOK, toWorkerResponse(w, state))
}

func (a *API) listWorkers(c *gin.Context) {
	now := time.Now()
	workers := a.workers.List()

	response := make([]WorkerResponse, 0, len(workers))

	for _, w := range workers {
		state := w.EffectiveState(now, a.ttl)
		response = append(response, toWorkerResponse(w, state))
	}

	c.JSON(http.StatusOK, response)
}
