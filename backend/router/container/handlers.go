package container

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/docker/docker/api/types"
	"github.com/gin-gonic/gin"

	model "rabbit-panel/model/container"
	"rabbit-panel/router/respond"
	containers "rabbit-panel/service/container"
)

func (r *handlers) handleContainersList(c *gin.Context) {
	list := r.app.ContainerService.ListContainers
	if c.Query("refresh") == "true" {
		list = r.app.ContainerService.ListContainersForce
	}
	containers, err := list(c.Request.Context())
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, containers)
}

func (r *handlers) handleContainerAction(c *gin.Context) {
	var reqBody struct {
		ContainerID string `json:"container_id"`
		Action      string `json:"action"`
		Source      string `json:"source"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}

	ctx := c.Request.Context()
	targetID := reqBody.ContainerID
	if reqBody.Source == "batch" {
		verifiedID, err := r.app.ContainerService.VerifyBatchActionTarget(ctx, reqBody.ContainerID, reqBody.Action)
		if err != nil {
			switch {
			case errors.Is(err, containers.ErrPanelContainerProtected):
				c.JSON(http.StatusConflict, gin.H{
					"code":  "panel_container_protected",
					"error": containers.ErrPanelContainerProtected.Error(),
				})
			case errors.Is(err, containers.ErrContainerIdentityMismatch):
				c.JSON(http.StatusConflict, gin.H{
					"code":  "container_identity_mismatch",
					"error": containers.ErrContainerIdentityMismatch.Error(),
				})
			default:
				respond.Error(c, http.StatusInternalServerError, err.Error())
			}
			return
		}
		targetID = verifiedID
	}

	var err error
	switch reqBody.Action {
	case "start":
		err = r.app.ContainerService.StartContainer(ctx, targetID)
	case "stop":
		r.markExpectedStop(targetID)
		err = r.app.ContainerService.StopContainer(ctx, targetID)
	case "restart":
		r.markExpectedStop(targetID)
		err = r.app.ContainerService.RestartContainer(ctx, targetID)
	case "remove":
		r.markExpectedStop(targetID)
		err = r.app.ContainerService.RemoveContainer(ctx, targetID, true)
	default:
		respond.Error(c, http.StatusBadRequest, "unknown action")
		return
	}

	if err != nil {
		respondMutationError(c, err)
		return
	}

	respond.OK(c)
}

func respondMutationError(c *gin.Context, err error) {
	status := http.StatusInternalServerError
	if errors.Is(err, containers.ErrContainerRecreating) || errors.Is(err, containers.ErrContainerIdentityMismatch) {
		status = http.StatusConflict
	}
	respond.Error(c, status, err.Error())
}

func (r *handlers) markExpectedStop(containerRef string) {
	if r.markExpectedStopFn != nil {
		r.markExpectedStopFn(containerRef)
		return
	}
	if r.app.NotifyService != nil {
		r.app.NotifyService.MarkExpectedStop(containerRef)
	}
}

func (r *handlers) handleContainersPrune(c *gin.Context) {
	var req *model.PruneRequest
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil || req == nil || decoder.Decode(new(any)) != io.EOF {
		respond.Error(c, http.StatusBadRequest, "清理参数无效，请刷新页面后重试")
		return
	}
	result, err := r.app.ContainerService.PruneContainers(c.Request.Context())
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, result)
}

func (r *handlers) handleContainerInspect(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	id := c.Query("id")
	inspect, err := r.app.TerminalService.GetContainerInspect(c.Request.Context(), id)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	if inspect.ContainerJSONBase == nil || inspect.HostConfig == nil || inspect.Config == nil || inspect.State == nil {
		respond.Error(c, http.StatusConflict, "容器配置不完整")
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

	volumes, err := containers.ConfigVolumes(inspect)
	if err != nil {
		respond.Error(c, http.StatusConflict, err.Error())
		return
	}
	if inspect.NetworkSettings == nil {
		inspect.NetworkSettings = &types.NetworkSettings{}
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
		"id":              inspect.ID[:min(12, len(inspect.ID))],
		"revision":        containers.ConfigRevision(inspect),
		"isSelf":          containers.IsPanel(inspect),
		"autoRemove":      inspect.HostConfig.AutoRemove,
		"fullId":          inspect.ID,
		"name":            strings.TrimPrefix(inspect.Name, "/"),
		"image":           inspect.Config.Image,
		"imageId":         inspect.Image,
		"created":         inspect.Created,
		"started":         inspect.State.StartedAt,
		"finished":        inspect.State.FinishedAt,
		"state":           inspect.State.Status,
		"running":         inspect.State.Running,
		"has_healthcheck": containers.HasHealthcheck(inspect.Config),
		"paused":          inspect.State.Paused,
		"pid":             inspect.State.Pid,
		"exitCode":        inspect.State.ExitCode,
		"oomKilled":       inspect.State.OOMKilled,
		"restartCount":    inspect.RestartCount,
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
		"memory":          float64(inspect.HostConfig.Memory) / (1 << 20),
		"memorySwap":      inspect.HostConfig.MemorySwap / 1024 / 1024,
		"memoryRes":       inspect.HostConfig.MemoryReservation / 1024 / 1024,
		"cpus":            containers.ConfigCPUs(inspect.HostConfig),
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
		"labels":          containers.ConfigLabels(inspect.Config.Labels),
		"logDriver":       inspect.HostConfig.LogConfig.Type,
		"logOptions":      inspect.HostConfig.LogConfig.Config,
		"exportDetails":   containers.BuildExportDetails(inspect),
	})
}

func (r *handlers) handleContainerUpdate(c *gin.Context) {
	var reqBody struct {
		ContainerID string  `json:"container_id"`
		Memory      int64   `json:"memory"`
		CPUs        float64 `json:"cpus"`
		Restart     string  `json:"restart"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	err := r.app.ContainerService.UpdateContainer(c.Request.Context(), reqBody.ContainerID, reqBody.Memory, reqBody.CPUs, reqBody.Restart)
	if err != nil {
		respondMutationError(c, err)
		return
	}
	respond.OK(c)
}

func (r *handlers) handleContainerRename(c *gin.Context) {
	var reqBody struct {
		ContainerID string `json:"container_id"`
		NewName     string `json:"new_name"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	err := r.app.ContainerService.RenameContainer(c.Request.Context(), reqBody.ContainerID, reqBody.NewName)
	if err != nil {
		respondMutationError(c, err)
		return
	}
	respond.OK(c)
}

func (r *handlers) handleContainerConfig(c *gin.Context) {
	var req model.ContainerConfigRequest
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&req) != nil || req.ContainerID == "" || req.Revision == "" {
		respond.Error(c, http.StatusBadRequest, "配置无效，请刷新后重试")
		return
	}
	r.saveContainerConfig(c, req, containers.SaveChanges)
}

// Older clients post a flat request directly to /recreate.
func (r *handlers) handleContainerRecreate(c *gin.Context) {
	var legacy struct {
		ContainerID string `json:"container_id"`
		model.ContainerChanges
		model.RecreationChecks
	}
	if err := c.ShouldBindJSON(&legacy); err != nil || legacy.ContainerID == "" {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	req := model.ContainerConfigRequest{
		ContainerID:      legacy.ContainerID,
		Changes:          legacyRecreateChanges(legacy.ContainerChanges),
		ConfirmRecreate:  true,
		RecreationChecks: legacy.RecreationChecks,
	}
	r.saveContainerConfig(c, req, containers.LegacyRecreate)
}

// Unlike PATCH-style edits, the old form sent zero values for omitted fields.
func legacyRecreateChanges(p model.ContainerChanges) model.ContainerChanges {
	if p.Memory != nil && *p.Memory == 0 {
		p.Memory = nil
	}
	if p.CPUs != nil && *p.CPUs == 0 {
		p.CPUs = nil
	}
	for _, field := range []**string{&p.Name, &p.Image, &p.Network, &p.Restart} {
		if *field != nil && **field == "" {
			*field = nil
		}
	}
	if len(p.Ports) == 0 {
		p.Ports = nil
	}
	if len(p.Volumes) == 0 {
		p.Volumes = nil
	}
	if len(p.Env) == 0 {
		p.Env = nil
	}
	return p
}

func (r *handlers) saveContainerConfig(c *gin.Context, req model.ContainerConfigRequest, mode containers.ConfigSaveMode) {
	if err := req.RecreationChecks.Validate(); err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	result, err := r.app.ContainerService.SaveConfig(c.Request.Context(), req, mode, r.app.NotifyService.MarkExpectedStop)
	if err != nil {
		respond.Error(c, http.StatusConflict, err.Error())
		return
	}
	c.JSON(http.StatusOK, result)
}
