package docker

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	model "rabbit-panel/model/docker"
)

func (r *handlers) handleVolumesList(c *gin.Context) {
	volumes, err := r.app.VolumeService.ListVolumes(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, volumes)
}

func (r *handlers) handleVolumesCreate(c *gin.Context) {
	var reqBody struct {
		Name       string            `json:"name"`
		Driver     string            `json:"driver"`
		DriverOpts map[string]string `json:"driverOpts"`
		Labels     map[string]string `json:"labels"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	driver := reqBody.Driver
	if driver == "" {
		driver = "local"
	}
	err := r.app.VolumeService.CreateVolume(c.Request.Context(), &model.CreateVolumeRequest{
		Name:       reqBody.Name,
		Driver:     driver,
		DriverOpts: reqBody.DriverOpts,
		Labels:     reqBody.Labels,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"name": reqBody.Name, "driver": driver, "status": "success"})
}

func (r *handlers) handleVolumesRemove(c *gin.Context) {
	var reqBody struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	err := r.app.VolumeService.RemoveVolume(c.Request.Context(), reqBody.Name)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *handlers) handleVolumesPrune(c *gin.Context) {
	// 旧面板发送空请求，不能将其静默升级为实际删除操作。
	var req *model.VolumePruneRequest
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil || req == nil || decoder.Decode(new(any)) != io.EOF {
		c.JSON(http.StatusBadRequest, gin.H{"error": "清理范围无效，请刷新页面后重试"})
		return
	}
	result, err := r.app.VolumeService.PruneVolumes(c.Request.Context(), *req)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, result)
}
