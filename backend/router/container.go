package router

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	execlib "rabbit-panel/exec"
	"rabbit-panel/model"
)

func (r *Router) handleContainersList(c *gin.Context) {
	containers, err := r.app.ContainerService.ListContainers(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, containers)
}

func (r *Router) handleContainerAction(c *gin.Context) {
	var reqBody struct {
		ContainerID string `json:"container_id"`
		Action      string `json:"action"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	ctx := c.Request.Context()
	var err error
	switch reqBody.Action {
	case "start":
		err = r.app.ContainerService.StartContainer(ctx, reqBody.ContainerID)
	case "stop":
		if r.app.NotifyService != nil {
			r.app.NotifyService.MarkExpectedStop(reqBody.ContainerID)
		}
		err = r.app.ContainerService.StopContainer(ctx, reqBody.ContainerID)
	case "restart":
		if r.app.NotifyService != nil {
			r.app.NotifyService.MarkExpectedStop(reqBody.ContainerID)
		}
		err = r.app.ContainerService.RestartContainer(ctx, reqBody.ContainerID)
	case "remove":
		if r.app.NotifyService != nil {
			r.app.NotifyService.MarkExpectedStop(reqBody.ContainerID)
		}
		err = r.app.ContainerService.RemoveContainer(ctx, reqBody.ContainerID, true)
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown action"})
		return
	}

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleContainerInspect(c *gin.Context) {
	id := c.Query("id")
	inspect, err := r.app.TerminalService.GetContainerInspect(c.Request.Context(), id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	ports := []map[string]string{}
	for containerPort, bindings := range inspect.HostConfig.PortBindings {
		for _, binding := range bindings {
			ports = append(ports, map[string]string{
				"host":      binding.HostPort,
				"container": string(containerPort),
				"hostIP":    binding.HostIP,
			})
		}
	}

	volumes := []map[string]string{}
	for _, bind := range inspect.HostConfig.Binds {
		parts := strings.SplitN(bind, ":", 3)
		vol := map[string]string{"host": "", "container": "", "mode": "rw"}
		if len(parts) >= 1 {
			vol["host"] = parts[0]
		}
		if len(parts) >= 2 {
			vol["container"] = parts[1]
		}
		if len(parts) >= 3 {
			vol["mode"] = parts[2]
		}
		volumes = append(volumes, vol)
	}

	envs := []map[string]string{}
	for _, env := range inspect.Config.Env {
		parts := strings.SplitN(env, "=", 2)
		if len(parts) == 2 {
			envs = append(envs, map[string]string{
				"key":   parts[0],
				"value": parts[1],
			})
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"id":              inspect.ID[:12],
		"fullId":          inspect.ID,
		"name":            strings.TrimPrefix(inspect.Name, "/"),
		"image":           inspect.Config.Image,
		"imageId":         inspect.Image,
		"created":         inspect.Created,
		"started":         inspect.State.StartedAt,
		"finished":        inspect.State.FinishedAt,
		"state":           inspect.State.Status,
		"running":         inspect.State.Running,
		"paused":          inspect.State.Paused,
		"pid":             inspect.State.Pid,
		"exitCode":        inspect.State.ExitCode,
		"platform":        inspect.Platform,
		"hostname":        inspect.Config.Hostname,
		"domainname":      inspect.Config.Domainname,
		"networkMode":     string(inspect.HostConfig.NetworkMode),
		"ports":           ports,
		"dns":             inspect.HostConfig.DNS,
		"dnsSearch":       inspect.HostConfig.DNSSearch,
		"extraHosts":      inspect.HostConfig.ExtraHosts,
		"macAddress":      inspect.NetworkSettings.MacAddress,
		"ipAddress":       inspect.NetworkSettings.IPAddress,
		"gateway":         inspect.NetworkSettings.Gateway,
		"volumes":         volumes,
		"workingDir":      inspect.Config.WorkingDir,
		"readOnly":        inspect.HostConfig.ReadonlyRootfs,
		"env":             envs,
		"cmd":             inspect.Config.Cmd,
		"entrypoint":      inspect.Config.Entrypoint,
		"user":            inspect.Config.User,
		"tty":             inspect.Config.Tty,
		"stdin":           inspect.Config.OpenStdin,
		"restart":         string(inspect.HostConfig.RestartPolicy.Name),
		"restartMaxRetry": inspect.HostConfig.RestartPolicy.MaximumRetryCount,
		"memory":          inspect.HostConfig.Memory / 1024 / 1024,
		"memorySwap":      inspect.HostConfig.MemorySwap / 1024 / 1024,
		"memoryRes":       inspect.HostConfig.MemoryReservation / 1024 / 1024,
		"cpus":            float64(inspect.HostConfig.NanoCPUs) / 1e9,
		"cpuShares":       inspect.HostConfig.CPUShares,
		"cpusetCpus":      inspect.HostConfig.CpusetCpus,
		"cpusetMems":      inspect.HostConfig.CpusetMems,
		"cpuPeriod":       inspect.HostConfig.CPUPeriod,
		"cpuQuota":        inspect.HostConfig.CPUQuota,
		"pidsLimit":       inspect.HostConfig.PidsLimit,
		"oomKillDisable":  inspect.HostConfig.OomKillDisable,
		"privileged":      inspect.HostConfig.Privileged,
		"capAdd":          inspect.HostConfig.CapAdd,
		"capDrop":         inspect.HostConfig.CapDrop,
		"securityOpt":     inspect.HostConfig.SecurityOpt,
		"labels":          inspect.Config.Labels,
		"logDriver":       inspect.HostConfig.LogConfig.Type,
		"logOptions":      inspect.HostConfig.LogConfig.Config,
	})
}

func (r *Router) handleContainerUpdate(c *gin.Context) {
	var reqBody struct {
		ContainerID string  `json:"container_id"`
		Memory      int64   `json:"memory"`
		CPUs        float64 `json:"cpus"`
		Restart     string  `json:"restart"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	err := r.app.TerminalService.UpdateContainer(c.Request.Context(), reqBody.ContainerID, reqBody.Memory, reqBody.CPUs, reqBody.Restart)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleContainerRename(c *gin.Context) {
	var reqBody struct {
		ContainerID string `json:"container_id"`
		NewName     string `json:"new_name"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	err := r.app.TerminalService.RenameContainer(c.Request.Context(), reqBody.ContainerID, reqBody.NewName)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleContainerRecreate(c *gin.Context) {
	var reqBody model.RecreateContainerRequest
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	execReq := &execlib.RecreateRequest{
		ContainerID: reqBody.ContainerID,
		Name:        reqBody.Name,
		Image:       reqBody.Image,
		Restart:     reqBody.Restart,
		Network:     reqBody.Network,
		Memory:      reqBody.Memory,
		CPUs:        reqBody.CPUs,
		Privileged:  reqBody.Privileged,
		TTY:         reqBody.TTY,
	}
	for _, port := range reqBody.Ports {
		execReq.Ports = append(execReq.Ports, execlib.PortMapping{
			Host:      port.Host,
			Container: port.Container,
		})
	}
	for _, volume := range reqBody.Volumes {
		execReq.Volumes = append(execReq.Volumes, execlib.VolumeMapping{
			Host:      volume.Host,
			Container: volume.Container,
		})
	}
	for _, env := range reqBody.Env {
		execReq.Env = append(execReq.Env, execlib.EnvVar{
			Key:   env.Key,
			Value: env.Value,
		})
	}
	newContainerID, err := r.app.TerminalService.RecreateContainer(c.Request.Context(), execReq)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success", "container_id": newContainerID})
}
