package update

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	updates "rabbit-panel/service/update"
)

type handlers struct{ service *updates.Service }

func Register(api *gin.RouterGroup, service *updates.Service) {
	r := handlers{service: service}
	api.GET("/system/update/check", r.handleUpdateCheck)
	api.GET("/system/update/status", r.handleUpdateStatus)
	api.POST("/system/update/run", r.handleUpdateRun)
	api.POST("/system/update/apply", r.handleUpdateApply)
	api.POST("/system/update/ignore", r.handleUpdateIgnore)
	api.POST("/system/update/clear-ignore", r.handleUpdateClearIgnore)
	api.POST("/system/update/clear-state", r.handleUpdateClearState)
}

func (r *handlers) handleUpdateCheck(c *gin.Context) {
	force := c.Query("force")
	result, err := r.service.Check(c.Request.Context(), force == "1" || force == "true")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, result)
}

func (r *handlers) handleUpdateRun(c *gin.Context) {
	log.Printf("system update requested by %s", c.GetString("username"))
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()

	if err := r.service.PrepareUpdate(ctx); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "update package downloaded"})
}

func (r *handlers) handleUpdateIgnore(c *gin.Context) {
	var reqBody struct {
		Version string `json:"version"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil || reqBody.Version == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid version"})
		return
	}

	if err := r.service.IgnoreVersion(reqBody.Version); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "ignored version saved"})
}

func (r *handlers) handleUpdateStatus(c *gin.Context) {
	status, err := r.service.GetTaskStatus()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, status)
}

func (r *handlers) handleUpdateApply(c *gin.Context) {
	log.Printf("apply update requested by %s", c.GetString("username"))
	if err := r.service.ApplyPreparedUpdate(); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "update apply started"})
}

func (r *handlers) handleUpdateClearIgnore(c *gin.Context) {
	if err := r.service.ClearIgnoredVersion(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "ignored version cleared"})
}

func (r *handlers) handleUpdateClearState(c *gin.Context) {
	if err := r.service.ClearUpdateState(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "update state cleared"})
}
