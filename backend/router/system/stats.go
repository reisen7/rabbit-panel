package system

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	model "rabbit-panel/model/node"
	systemsvc "rabbit-panel/service/system"
	"rabbit-panel/tool"
)

func (r *handlers) handleHealth(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	_, err := r.app.DockerRepo.Ping(ctx)
	if err != nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	c.String(http.StatusOK, "OK")
}

func (r *handlers) handleSystemStats(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	cpu, _ := tool.GetCPUUsage()
	mem, _ := tool.GetMemoryUsage()
	disk, _ := tool.GetDiskUsage()
	c.JSON(http.StatusOK, model.SystemStats{
		CPU:         cpu,
		Memory:      mem.Usage,
		MemoryUsed:  mem.Used,
		MemoryTotal: mem.Total,
		Disk:        disk.Usage,
		DiskUsed:    disk.Used,
		DiskTotal:   disk.Total,
		Time:        time.Now().Format("2006-01-02 15:04:05"),
	})
}

func (r *handlers) handleSystemStatsHistory(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	rangeKey := c.DefaultQuery("range", "1h")

	if r.app.MetricsService == nil {
		resp, err := systemsvc.EmptyMetricsHistory(rangeKey)
		if err != nil {
			writeMetricsHistoryError(c, err)
			return
		}
		c.JSON(http.StatusOK, resp)
		return
	}

	resp, err := r.app.MetricsService.History(rangeKey)
	if err != nil {
		writeMetricsHistoryError(c, err)
		return
	}
	c.JSON(http.StatusOK, resp)
}

func writeMetricsHistoryError(c *gin.Context, err error) {
	if errors.Is(err, systemsvc.ErrInvalidMetricsRange) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的时间范围"})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"error": "获取系统指标历史失败"})
}
