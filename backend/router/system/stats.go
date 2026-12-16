package system

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	model "rabbit-panel/model/node"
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
