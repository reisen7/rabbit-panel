package notify

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"rabbit-panel/router/respond"
	"rabbit-panel/service/notify"
)

func (r *handlers) handleNotifySettings(c *gin.Context) {
	if r.service == nil {
		respond.Error(c, http.StatusServiceUnavailable, "通知服务不可用")
		return
	}
	if c.Request.Method == http.MethodGet {
		c.JSON(http.StatusOK, r.service.Settings())
		return
	}
	var req notify.NotifyConfig
	if err := c.ShouldBindJSON(&req); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	saved, err := r.service.Save(req)
	if err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	c.JSON(http.StatusOK, saved)
}

func (r *handlers) handleNotifyTest(c *gin.Context) {
	if r.service == nil {
		respond.Error(c, http.StatusServiceUnavailable, "通知服务不可用")
		return
	}
	var req notify.TestRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	if err := r.service.TestChannels(c.Request.Context(), req); err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	respond.OK(c)
}

func (r *handlers) handleNotifyHistory(c *gin.Context) {
	if r.service == nil {
		respond.Error(c, http.StatusServiceUnavailable, "通知服务不可用")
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
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, records)
}

func (r *handlers) handleNotifyHistoryClear(c *gin.Context) {
	if r.service == nil {
		respond.Error(c, http.StatusServiceUnavailable, "通知服务不可用")
		return
	}
	if err := r.service.ClearHistory(); err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	respond.OK(c)
}
