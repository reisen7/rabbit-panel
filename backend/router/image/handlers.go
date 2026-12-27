package image

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os/exec"
	"strings"

	"github.com/gin-gonic/gin"

	model "rabbit-panel/model/docker"
	dockerrepo "rabbit-panel/repository/docker"
	"rabbit-panel/router/respond"
	"rabbit-panel/router/stream"
)

func (r *handlers) handleImagesList(c *gin.Context) {
	list := r.app.ImageService.ListImages
	if c.Query("refresh") == "true" {
		list = r.app.ImageService.ListImagesForce
	}
	images, err := list(c.Request.Context())
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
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
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}

	if reqBody.ImageName == "" || reqBody.Dockerfile == "" {
		respond.Error(c, http.StatusBadRequest, "镜像名称和 Dockerfile 不能为空")
		return
	}
	if reqBody.Tag == "" {
		reqBody.Tag = "latest"
	}
	imageTag := reqBody.ImageName + ":" + reqBody.Tag

	cmd := exec.CommandContext(c.Request.Context(), "docker", "build", "-t", imageTag, "-")
	cmd.Stdin = strings.NewReader(reqBody.Dockerfile)

	stream.SetSSEHeaders(c.Writer)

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
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	err := r.app.ImageService.PullImage(c.Request.Context(), reqBody.Name, r.app.RegistryService.PullOptions(reqBody.Name))
	if errors.Is(err, dockerrepo.ErrPullUnconfirmed) {
		c.JSON(http.StatusBadGateway, gin.H{"code": "pull_unconfirmed", "error": err.Error()})
		return
	}
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	respond.OK(c)
}

func (r *handlers) handleImagesRemove(c *gin.Context) {
	var reqBody struct {
		ID string `json:"id"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}

	err := r.app.ImageService.RemoveImage(c.Request.Context(), reqBody.ID, false)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	respond.OK(c)
}

func (r *handlers) handleImagesPrune(c *gin.Context) {
	// 拒绝空请求或未知字段，避免旧客户端误触发全量删除。
	var req *model.ImagePruneRequest
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil || req == nil || decoder.Decode(new(any)) != io.EOF {
		respond.Error(c, http.StatusBadRequest, "清理范围无效，请刷新页面后重试")
		return
	}
	result, err := r.app.ImageService.PruneImages(c.Request.Context(), *req)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, result)
}

const (
	maxImageImportBytes    int64 = 2 << 30
	maxImageArchiveNameLen       = 96
)

// sanitizeImageArchiveName 生成安全的 .tar 下载文件名，避免路径分隔符与路径穿越。
func sanitizeImageArchiveName(displayName, fallbackID string) string {
	source := strings.TrimSpace(displayName)
	if source == "" {
		source = strings.TrimSpace(fallbackID)
	}
	sanitized := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, source)
	sanitized = strings.Trim(sanitized, "_.")
	if sanitized == "" {
		sanitized = "image"
	}
	maxBaseLen := maxImageArchiveNameLen - len(".tar")
	if len(sanitized) > maxBaseLen {
		sanitized = strings.Trim(sanitized[:maxBaseLen], "_.")
		if sanitized == "" {
			sanitized = "image"
		}
	}
	return sanitized + ".tar"
}

func (r *handlers) handleImagesExport(c *gin.Context) {
	var reqBody struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	id := strings.TrimSpace(reqBody.ID)
	if id == "" {
		respond.Error(c, http.StatusBadRequest, "镜像名称或 ID 不能为空")
		return
	}

	reader, err := r.app.ImageService.ExportImage(c.Request.Context(), id)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	if reader == nil {
		respond.Error(c, http.StatusInternalServerError, "镜像导出流不可用")
		return
	}
	defer reader.Close()

	buffered := bufio.NewReader(reader)
	if _, peekErr := buffered.Peek(1); peekErr != nil {
		respond.Error(c, http.StatusInternalServerError, fmt.Sprintf("镜像导出流读取失败: %v", peekErr))
		return
	}

	fileName := sanitizeImageArchiveName(reqBody.Name, id)
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": fileName})
	if disposition == "" {
		disposition = `attachment; filename="image.tar"`
	}
	c.Header("Cache-Control", "private, no-store")
	c.Header("Content-Type", "application/x-tar")
	c.Header("Content-Disposition", disposition)
	c.Status(http.StatusOK)
	if _, copyErr := io.Copy(c.Writer, buffered); copyErr != nil && c.Request.Context().Err() == nil {
		log.Printf("[ImageExport] stream interrupted for %s: %v", id, copyErr)
		// Abort the chunked response so HTTP clients detect truncation instead of saving a corrupt tar.
		if hj, ok := c.Writer.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_ = conn.Close()
			}
		}
	}
}

func (r *handlers) handleImagesImport(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxImageImportBytes)
	mr, err := c.Request.MultipartReader()
	if err != nil {
		respond.Error(c, http.StatusBadRequest, "请上传有效的镜像 tar 文件")
		return
	}

	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			respond.Error(c, http.StatusBadRequest, "缺少镜像文件")
			return
		}
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				respond.Error(c, http.StatusRequestEntityTooLarge, "镜像文件超过体积限制（最大 2GB）")
				return
			}
			respond.Error(c, http.StatusBadRequest, "请上传有效的镜像 tar 文件")
			return
		}
		if part.FormName() != "file" {
			_ = part.Close()
			continue
		}

		messages, importErr := r.app.ImageService.ImportImage(c.Request.Context(), part)
		_ = part.Close()
		if importErr != nil {
			var maxErr *http.MaxBytesError
			if errors.As(importErr, &maxErr) {
				respond.Error(c, http.StatusRequestEntityTooLarge, "镜像文件超过体积限制（最大 2GB）")
				return
			}
			respond.Error(c, http.StatusInternalServerError, importErr.Error())
			return
		}
		if messages == nil {
			messages = []string{}
		}
		c.JSON(http.StatusOK, gin.H{"status": "success", "messages": messages})
		return
	}
}
