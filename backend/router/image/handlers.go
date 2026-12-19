package image

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"

	"github.com/gin-gonic/gin"

	model "rabbit-panel/model/docker"
	dockerrepo "rabbit-panel/repository/docker"
	"rabbit-panel/router/stream"
)

func (r *handlers) handleImagesList(c *gin.Context) {
	list := r.app.ImageService.ListImages
	if c.Query("refresh") == "true" {
		list = r.app.ImageService.ListImagesForce
	}
	images, err := list(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, images)
}

func (r *handlers) handleImagesBuild(c *gin.Context) {
	var reqBody struct {
		ImageName  string `json:"image_name"`
		Tag        string `json:"tag"`
		Dockerfile string `json:"dockerfile"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	if reqBody.ImageName == "" || reqBody.Dockerfile == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "镜像名称和 Dockerfile 不能为空"})
		return
	}
	if reqBody.Tag == "" {
		reqBody.Tag = "latest"
	}
	imageTag := reqBody.ImageName + ":" + reqBody.Tag

	cmd := exec.CommandContext(c.Request.Context(), "docker", "build", "-t", imageTag, "-")
	cmd.Stdin = strings.NewReader(reqBody.Dockerfile)

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.Status(http.StatusInternalServerError)
		return
	}

	stream.WriteJSON(c.Writer, flusher, gin.H{"type": "start", "message": fmt.Sprintf("开始构建镜像 %s", imageTag)})
	flusher.Flush()

	output, err := cmd.CombinedOutput()
	for _, line := range strings.Split(string(output), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			stream.WriteJSON(c.Writer, flusher, gin.H{"type": "log", "message": line})
		}
	}

	r.app.CacheRepo.InvalidateImages()
	if err != nil {
		stream.WriteJSON(c.Writer, flusher, gin.H{"type": "error", "message": fmt.Sprintf("构建失败: %v", err)})
	} else {
		stream.WriteJSON(c.Writer, flusher, gin.H{"type": "success", "message": fmt.Sprintf("镜像 %s 构建成功！", imageTag)})
	}
	flusher.Flush()
}

func (r *handlers) handleImagesPull(c *gin.Context) {
	var reqBody struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	err := r.app.ImageService.PullImage(c.Request.Context(), reqBody.Name, r.app.RegistryService.PullOptions(reqBody.Name))
	if errors.Is(err, dockerrepo.ErrPullUnconfirmed) {
		c.JSON(http.StatusBadGateway, gin.H{"code": "pull_unconfirmed", "error": err.Error()})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *handlers) handleImagesRemove(c *gin.Context) {
	var reqBody struct {
		ID string `json:"id"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	err := r.app.ImageService.RemoveImage(c.Request.Context(), reqBody.ID, false)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *handlers) handleImagesPrune(c *gin.Context) {
	// 拒绝空请求或未知字段，避免旧客户端误触发全量删除。
	var req *model.ImagePruneRequest
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil || req == nil || decoder.Decode(new(any)) != io.EOF {
		c.JSON(http.StatusBadRequest, gin.H{"error": "清理范围无效，请刷新页面后重试"})
		return
	}
	result, err := r.app.ImageService.PruneImages(c.Request.Context(), *req)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, result)
}
