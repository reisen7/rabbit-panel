package notify

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"rabbit-panel/service/notify"
)

func (r *handlers) handleNotifySettings(c *gin.Context) {
	if r.service == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "通知服务不可用"})
		return
	}
	if c.Request.Method == http.MethodGet {
		c.JSON(http.StatusOK, r.service.Settings())
		return
	}
	var req notify.NotifyConfig
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	saved, err := r.service.Save(req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, saved)
}

func (r *handlers) handleNotifyTest(c *gin.Context) {
	if r.service == nil {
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
	if err := r.service.Test(c.Request.Context(), req.Token); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *handlers) handleNotifyHistory(c *gin.Context) {
	if r.service == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "通知服务不可用"})
		return
	}
	limit := 50
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	records, err := r.service.History(limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, records)
}

func (r *handlers) handleNotifyHistoryClear(c *gin.Context) {
	if r.service == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "通知服务不可用"})
		return
	}
	if err := r.service.ClearHistory(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}
