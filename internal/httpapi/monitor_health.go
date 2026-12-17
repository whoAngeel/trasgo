package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// getMonitorHealth exposes the coordinator and dependency health snapshot.
// It is registered under /api/v1, so the existing bearer middleware protects
// it and the read-only token authorizes the GET.
func (a *API) getMonitorHealth(c *gin.Context) {
	// Health.Check captures the configured event cursor before probing
	// dependencies so events published during the snapshot stay replayable.
	snapshot := a.monitorHealth.Check(c.Request.Context())
	if a.monitorEvents != nil {
		a.monitorEvents.PublishHealthIfChanged(snapshot)
	}
	c.JSON(http.StatusOK, snapshot)
}
