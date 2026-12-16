package docker

import (
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/gin-gonic/gin"

	model "rabbit-panel/model/docker"
	daemon "rabbit-panel/service/docker"
)

func (r *handlers) handleDockerInfo(c *gin.Context) {
	ctx := c.Request.Context()

	info, err := r.app.DockerRepo.Info(ctx)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	version, err := r.app.DockerRepo.ServerVersion(ctx)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, model.DockerInfo{
		ServerVersion:      version.Version,
		APIVersion:         version.APIVersion,
		OS:                 info.OSType,
		Arch:               info.Architecture,
		KernelVersion:      info.KernelVersion,
		OperatingSystem:    info.OperatingSystem,
		Containers:         info.Containers,
		ContainersRunning:  info.ContainersRunning,
		ContainersPaused:   info.ContainersPaused,
		ContainersStopped:  info.ContainersStopped,
		Images:             info.Images,
		Driver:             info.Driver,
		MemoryLimit:        info.MemoryLimit,
		SwapLimit:          info.SwapLimit,
		CPUCfsPeriod:       info.CPUCfsPeriod,
		CPUCfsQuota:        info.CPUCfsQuota,
		IPv4Forwarding:     info.IPv4Forwarding,
		DockerRootDir:      info.DockerRootDir,
		IndexServerAddress: info.IndexServerAddress,
	})
}

func (r *handlers) handleDockerConfigGet(c *gin.Context) {
	dc, err := daemon.LoadDaemonConfig()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, dc.ToPublicConfig())
}

func (r *handlers) handleDockerConfigUpdate(c *gin.Context) {
	var cfg model.DockerConfig
	if err := c.ShouldBindJSON(&cfg); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	dc := daemon.FromPublicConfig(&cfg)
	err := daemon.SaveDaemonConfig(dc)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success", "message": "配置已保存，需要重启 Docker 服务生效"})
}

func (r *handlers) handleDockerRestart(c *gin.Context) {
	// 面板自身常以容器方式部署，容器内既没有 systemd 也没有 sudo，
	// 重启 Docker 注定失败——如实返回错误而不是永远报告成功。
	if _, err := os.Stat("/.dockerenv"); err == nil && runtime.GOOS != "windows" {
		c.JSON(http.StatusConflict, gin.H{"error": "面板运行在容器内，无法从容器内重启宿主机 Docker，请在宿主机上执行 systemctl restart docker"})
		return
	}
	var output []byte
	var err error
	if runtime.GOOS == "windows" {
		_, _ = exec.Command("net", "stop", "com.docker.service").CombinedOutput()
		output, err = exec.Command("net", "start", "com.docker.service").CombinedOutput()
	} else {
		output, err = exec.Command("sudo", "systemctl", "restart", "docker").CombinedOutput()
	}
	if err != nil {
		msg := strings.TrimSpace(string(output))
		if msg == "" {
			msg = err.Error()
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "重启 Docker 失败: " + msg})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}
