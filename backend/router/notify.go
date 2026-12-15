package router

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"rabbit-panel/service"
)

func (r *Router) handleNotifySettings(c *gin.Context) {
	if r.app.NotifyService == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "通知服务不可用"})
		return
	}
	if c.Request.Method == http.MethodGet {
		c.JSON(http.StatusOK, r.app.NotifyService.Settings())
		return
	}
	var req service.NotifyConfig
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	saved, err := r.app.NotifyService.Save(req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, saved)
}

func (r *Router) handleNotifyTest(c *gin.Context) {
	if r.app.NotifyService == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "通知服务不可用"})
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	if err := r.app.NotifyService.Test(c.Request.Context(), req.Token); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleNotifyHistory(c *gin.Context) {
	if r.app.NotifyService == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "通知服务不可用"})
		return
	}
	limit := 50
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	records, err := r.app.NotifyService.History(limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, records)
}

func (r *Router) handleNotifyHistoryClear(c *gin.Context) {
	if r.app.NotifyService == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "通知服务不可用"})
		return
	}
	if err := r.app.NotifyService.ClearHistory(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}
