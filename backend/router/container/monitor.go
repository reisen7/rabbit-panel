package container

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/gin-gonic/gin"

	model "rabbit-panel/model/container"
	"rabbit-panel/router/respond"
	"rabbit-panel/router/stream"
	containers "rabbit-panel/service/container"
)

func parseLogTimestamps(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "true", "1":
		return true, true
	case "false", "0":
		return false, true
	default:
		return false, false
	}
}

func (r *handlers) handleContainerLogs(c *gin.Context) {
	id := c.Query("id")
	tail := c.DefaultQuery("tail", "100")
	follow := c.Query("follow") != "false"
	timestamps, valid := parseLogTimestamps(c.Query("timestamps"))
	if !valid {
		respond.Error(c, http.StatusBadRequest, "invalid timestamps value")
		return
	}

	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()

	// 先探测容器是否启用 TTY：TTY 容器日志是原始字节流，非 TTY 容器带 8 字节多路复用帧头。
	isTTY := false
	inspectCtx, inspectCancel := context.WithTimeout(ctx, 3*time.Second)
	if info, err := r.app.DockerRepo.ContainerInspect(inspectCtx, id); err == nil && info.Config != nil {
		isTTY = info.Config.Tty
	}
	inspectCancel()

	reader, err := r.app.ContainerService.GetContainerLogs(ctx, id, containers.LogOptions{
		Tail:       tail,
		Follow:     follow,
		Timestamps: timestamps,
	})
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	defer reader.Close()

	c.Header("X-Log-Timestamps", strconv.FormatBool(timestamps))
	stream.SetSSEHeaders(c.Writer)

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return
	}

	// 无论 follow=true/false 均流式逐行输出，避免 tail=all 整段读入内存 OOM；
	// 非 TTY 使用 Docker 官方 stdcopy.StdCopy 解帧，彻底消除大帧 (>64KB) 错位。
	lineWriter := newSSEDataLineWriter(c.Writer, flusher, follow)
	if isTTY {
		_, _ = io.Copy(lineWriter, reader)
	} else {
		_, _ = stdcopy.StdCopy(lineWriter, lineWriter, reader)
	}
	lineWriter.FlushRemainder()
}

func (r *handlers) handleContainerStats(c *gin.Context) {
	id := c.Query("id")
	if id == "" {
		respond.Error(c, http.StatusBadRequest, "container id is required")
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()

	containerInfo, err := r.app.DockerRepo.ContainerInspect(ctx, id)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	configuredMemoryLimit := int64(0)
	if containerInfo.HostConfig != nil {
		configuredMemoryLimit = containerInfo.HostConfig.Memory
	}
	// stream=false 返回当前+上一帧(precpu_stats)快照，一次调用即可算 CPU 差值；
	// stream=true 需等 daemon 推两帧，每次调用要 ~1-2s，容器多时会把页面拖死
	statsResp, err := r.app.DockerRepo.ContainerStats(ctx, id, false)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	defer statsResp.Body.Close()

	var stats types.StatsJSON
	if err := json.NewDecoder(statsResp.Body).Decode(&stats); err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	onlineCPUs := stats.CPUStats.OnlineCPUs
	if onlineCPUs == 0 {
		onlineCPUs = uint32(len(stats.CPUStats.CPUUsage.PercpuUsage))
	}
	if onlineCPUs == 0 {
		onlineCPUs = 1
	}
	cpuPercent := 0.0
	// Guard before uint64 subtraction: Docker counters can regress on restart or
	// cgroup reset, which would otherwise underflow to ~1.84e19.
	if stats.CPUStats.CPUUsage.TotalUsage > stats.PreCPUStats.CPUUsage.TotalUsage &&
		stats.CPUStats.SystemUsage > stats.PreCPUStats.SystemUsage {
		cpuDelta := float64(stats.CPUStats.CPUUsage.TotalUsage - stats.PreCPUStats.CPUUsage.TotalUsage)
		systemDelta := float64(stats.CPUStats.SystemUsage - stats.PreCPUStats.SystemUsage)
		cpuPercent = (cpuDelta / systemDelta) * float64(onlineCPUs) * 100.0
	}

	memoryLimit := int64(stats.MemoryStats.Limit)
	hasMemoryLimit := configuredMemoryLimit > 0
	if hasMemoryLimit {
		memoryLimit = configuredMemoryLimit
	}

	memoryUsage := int64(stats.MemoryStats.Usage)
	if stats.MemoryStats.Stats != nil {
		if cache, ok := stats.MemoryStats.Stats["cache"]; ok {
			memoryUsage -= int64(cache)
		} else if totalInactiveFile, ok := stats.MemoryStats.Stats["total_inactive_file"]; ok {
			memoryUsage -= int64(totalInactiveFile)
		} else if inactiveFile, ok := stats.MemoryStats.Stats["inactive_file"]; ok {
			memoryUsage -= int64(inactiveFile)
		}
	}
	if memoryUsage < 0 {
		memoryUsage = int64(stats.MemoryStats.Usage)
	}

	memoryPercent := 0.0
	if memoryLimit > 0 {
		memoryPercent = float64(memoryUsage) / float64(memoryLimit) * 100.0
	}

	var networkRx, networkTx int64
	for _, netStats := range stats.Networks {
		networkRx += int64(netStats.RxBytes)
		networkTx += int64(netStats.TxBytes)
	}

	var blockRead, blockWrite int64
	for _, bioEntry := range stats.BlkioStats.IoServiceBytesRecursive {
		switch bioEntry.Op {
		case "read", "Read":
			blockRead += int64(bioEntry.Value)
		case "write", "Write":
			blockWrite += int64(bioEntry.Value)
		}
	}

	c.JSON(http.StatusOK, model.ContainerStats{
		CPUPercent:     cpuPercent,
		CPUCores:       int(onlineCPUs),
		MemoryUsage:    memoryUsage,
		MemoryLimit:    memoryLimit,
		MemoryPercent:  memoryPercent,
		HasMemoryLimit: hasMemoryLimit,
		NetworkRx:      networkRx,
		NetworkTx:      networkTx,
		BlockRead:      blockRead,
		BlockWrite:     blockWrite,
		PIDs:           stats.PidsStats.Current,
	})
}
