package router

import (
	"fmt"
	"net/http"
	"os/exec"
	"strings"

	"github.com/gin-gonic/gin"
)

func (r *Router) handleImagesList(c *gin.Context) {
	images, err := r.app.ImageService.ListImages(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, images)
}

func (r *Router) handleImagesBuild(c *gin.Context) {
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

	sseWriteJSON(c.Writer, flusher, gin.H{"type": "start", "message": fmt.Sprintf("开始构建镜像 %s", imageTag)})
	flusher.Flush()

	output, err := cmd.CombinedOutput()
	for _, line := range strings.Split(string(output), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			sseWriteJSON(c.Writer, flusher, gin.H{"type": "log", "message": line})
		}
	}

	r.app.CacheRepo.InvalidateImages()
	if err != nil {
		sseWriteJSON(c.Writer, flusher, gin.H{"type": "error", "message": fmt.Sprintf("构建失败: %v", err)})
	} else {
		sseWriteJSON(c.Writer, flusher, gin.H{"type": "success", "message": fmt.Sprintf("镜像 %s 构建成功！", imageTag)})
	}
	flusher.Flush()
}

func (r *Router) handleImagesPull(c *gin.Context) {
	var reqBody struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	err := r.app.ImageService.PullImage(c.Request.Context(), reqBody.Name, r.app.RegistryService.PullOptions(reqBody.Name))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleImagesRemove(c *gin.Context) {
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
