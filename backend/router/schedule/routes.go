package schedule

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	model "rabbit-panel/model/schedule"
	response "rabbit-panel/router/respond"
	"rabbit-panel/service/schedule"
)

type handlers struct{ service *schedule.Service }

func Register(api *gin.RouterGroup, service *schedule.Service) {
	h := handlers{service}
	group := api.Group("/schedules", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8192)
		c.Next()
	})
	group.GET("", h.list)
	group.POST("", h.save)
	group.POST("/preview", preview)
	task := group.Group("/:id", requireTaskID)
	task.PUT("", h.save)
	task.PATCH("", h.toggle)
	task.DELETE("", h.remove)
	task.POST("/run", h.run)
	task.GET("/history", h.history)
}

func requireTaskID(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "无效的任务 ID"})
		return
	}
	c.Set("scheduleID", id)
	c.Next()
}

func respond(c *gin.Context, status int, data any, err error) {
	if err == nil {
		c.JSON(status, data)
		return
	}
	switch {
	case errors.Is(err, model.ErrInvalid):
		status = http.StatusBadRequest
	case errors.Is(err, model.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, model.ErrConflict), errors.Is(err, model.ErrBusy):
		status = http.StatusConflict
	default:
		log.Printf("定时任务 %s: %v", c.FullPath(), err)
		response.Error(c, http.StatusInternalServerError, "定时任务操作失败")
		return
	}
	response.Error(c, status, err.Error())
}

func (h handlers) list(c *gin.Context) {
	data, err := h.service.List()
	respond(c, http.StatusOK, data, err)
}

func preview(c *gin.Context) {
	var rule model.Timing
	if c.ShouldBindJSON(&rule) != nil {
		respond(c, 0, nil, model.ErrInvalid)
		return
	}
	next, err := schedule.NextAt(rule, time.Now())
	respond(c, http.StatusOK, gin.H{"nextAt": next}, err)
}

func (h handlers) save(c *gin.Context) {
	var req struct {
		model.Spec
		Revision int64 `json:"revision"`
	}
	if c.ShouldBindJSON(&req) != nil {
		respond(c, 0, nil, model.ErrInvalid)
		return
	}
	id, err := h.service.Save(c.Request.Context(), c.GetInt64("scheduleID"), req.Revision, req.Spec)
	respond(c, http.StatusOK, gin.H{"id": id}, err)
}

func (h handlers) toggle(c *gin.Context) {
	var req struct {
		Enabled  *bool `json:"enabled"`
		Revision int64 `json:"revision"`
	}
	if c.ShouldBindJSON(&req) != nil || req.Enabled == nil {
		respond(c, 0, nil, model.ErrInvalid)
		return
	}
	err := h.service.SetEnabled(c.GetInt64("scheduleID"), req.Revision, *req.Enabled)
	respond(c, http.StatusOK, gin.H{"status": "success"}, err)
}

func (h handlers) run(c *gin.Context) {
	var req struct {
		Revision int64 `json:"revision"`
	}
	if c.ShouldBindJSON(&req) != nil {
		respond(c, 0, nil, model.ErrInvalid)
		return
	}
	err := h.service.RunNow(c.GetInt64("scheduleID"), req.Revision)
	respond(c, http.StatusAccepted, gin.H{"status": "accepted"}, err)
}

func (h handlers) remove(c *gin.Context) {
	rev, err := strconv.ParseInt(c.Query("revision"), 10, 64)
	if err != nil || rev <= 0 {
		respond(c, 0, nil, model.ErrInvalid)
		return
	}
	err = h.service.Delete(c.GetInt64("scheduleID"), rev)
	respond(c, http.StatusOK, gin.H{"status": "success"}, err)
}

func (h handlers) history(c *gin.Context) {
	data, err := h.service.History(c.GetInt64("scheduleID"))
	respond(c, http.StatusOK, data, err)
}
