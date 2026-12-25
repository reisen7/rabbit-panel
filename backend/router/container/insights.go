package container

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"rabbit-panel/router/respond"
)

const (
	defaultTopContainersLimit = 20
	maxTopContainersLimit     = 50
)

func (r *handlers) handleContainersTop(c *gin.Context) {
	refresh := c.Query("refresh") == "true" || c.Query("refresh") == "1"
	limit := defaultTopContainersLimit
	if raw := c.Query("limit"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	if limit > maxTopContainersLimit {
		limit = maxTopContainersLimit
	}

	resp, err := r.app.ContainerService.GetTopContainers(c.Request.Context(), refresh)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	if len(resp.Items) > limit {
		trimmed := *resp
		trimmed.Items = resp.Items[:limit]
		c.JSON(http.StatusOK, trimmed)
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (r *handlers) handleContainersAudit(c *gin.Context) {
	resp, err := r.app.ContainerService.RunHealthAudit(c.Request.Context())
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, resp)
}
