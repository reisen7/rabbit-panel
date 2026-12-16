package container

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/gin-gonic/gin"

	model "rabbit-panel/model/container"
)

const (
	maxContainerUploadBodyBytes = 50 << 20 // 50 MiB JSON 请求体（Base64 解码后约 36 MiB）
	maxContainerWriteBodyBytes  = 10 << 20 // 10 MiB 文本编辑保存上限
)

func (r *handlers) handleContainerFilesList(c *gin.Context) {
	id := c.Query("id")
	path := c.DefaultQuery("path", "/")
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "container id is required"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()

	execConfig := types.ExecConfig{
		AttachStdout: true,
		AttachStderr: true,
		Cmd:          []string{"ls", "-la", path},
	}

	execID, err := r.app.DockerRepo.ContainerExecCreate(ctx, id, execConfig)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	resp, err := r.app.DockerRepo.ContainerExecAttach(ctx, execID.ID, types.ExecStartCheck{})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer resp.Close()

	var stdout, stderr bytes.Buffer
	_, _ = stdcopy.StdCopy(&stdout, &stderr, resp.Reader)
	if stderr.Len() > 0 && (strings.Contains(stderr.String(), "No such file") || strings.Contains(stderr.String(), "not found")) {
		c.JSON(http.StatusNotFound, gin.H{"error": "directory not found"})
		return
	}

	c.JSON(http.StatusOK, parseLsOutput(stdout.String(), path))
}

func (r *handlers) handleContainerFileMkdir(c *gin.Context) {
	var reqBody struct {
		ContainerID string `json:"container_id"`
		Path        string `json:"path"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	execID, err := r.app.DockerRepo.ContainerExecCreate(ctx, reqBody.ContainerID, types.ExecConfig{
		AttachStderr: true,
		Cmd:          []string{"mkdir", "-p", reqBody.Path},
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	resp, err := r.app.DockerRepo.ContainerExecAttach(ctx, execID.ID, types.ExecStartCheck{})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer resp.Close()
	var stderr bytes.Buffer
	_, _ = stdcopy.StdCopy(io.Discard, &stderr, resp.Reader)
	if stderr.Len() > 0 {
		c.JSON(http.StatusInternalServerError, gin.H{"error": strings.TrimSpace(stderr.String())})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *handlers) handleContainerFileDelete(c *gin.Context) {
	var reqBody struct {
		ContainerID string `json:"container_id"`
		Path        string `json:"path"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	cleanPath := path.Clean(reqBody.Path)
	for _, protected := range []string{"/", "/bin", "/sbin", "/usr", "/lib", "/lib64", "/etc", "/var", "/root", "/home"} {
		if cleanPath == protected {
			c.JSON(http.StatusForbidden, gin.H{"error": "cannot delete protected path"})
			return
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	execID, err := r.app.DockerRepo.ContainerExecCreate(ctx, reqBody.ContainerID, types.ExecConfig{
		AttachStderr: true,
		Cmd:          []string{"rm", "-rf", cleanPath},
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	resp, err := r.app.DockerRepo.ContainerExecAttach(ctx, execID.ID, types.ExecStartCheck{})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer resp.Close()
	var stderr bytes.Buffer
	_, _ = stdcopy.StdCopy(io.Discard, &stderr, resp.Reader)
	if stderr.Len() > 0 {
		c.JSON(http.StatusInternalServerError, gin.H{"error": strings.TrimSpace(stderr.String())})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *handlers) handleContainerFileUpload(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxContainerUploadBodyBytes)
	var reqBody struct {
		ContainerID string `json:"container_id"`
		Path        string `json:"path"`
		Filename    string `json:"filename"`
		Content     string `json:"content"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "上传文件超过体积限制（最大 50MB 请求体）"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	fileContent, err := base64.StdEncoding.DecodeString(reqBody.Content)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid base64 content"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	hdr := &tar.Header{
		Name: reqBody.Filename,
		Mode: 0644,
		Size: int64(len(fileContent)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if _, err := tw.Write(fileContent); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := tw.Close(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := r.app.DockerRepo.CopyToContainer(ctx, reqBody.ContainerID, reqBody.Path, &buf, types.CopyToContainerOptions{}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *handlers) handleContainerFileDownload(c *gin.Context) {
	id := c.Query("id")
	filePath := c.Query("path")
	if id == "" || filePath == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing id or path"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()
	reader, stat, err := r.app.DockerRepo.CopyFromContainer(ctx, id, filePath)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer reader.Close()

	fileName := path.Base(filePath)
	if fileName == "" || fileName == "/" || fileName == "." {
		fileName = "archive"
	}
	if stat.Mode.IsDir() {
		// CopyFromContainer 对目录返回的本身就是完整 tar 归档流，直接流式透传，避免只读首个 0 字节目录头。
		fileName += ".tar"
		c.Header("Content-Type", "application/x-tar")
		c.Header("Content-Disposition", formatAttachmentDisposition(fileName))
		_, _ = io.Copy(c.Writer, reader)
		return
	}

	tr := tar.NewReader(reader)
	hdr, err := tr.Next()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", formatAttachmentDisposition(fileName))
	c.Header("Content-Length", fmt.Sprintf("%d", hdr.Size))
	_, _ = io.Copy(c.Writer, tr)
}

func formatAttachmentDisposition(fileName string) string {
	disp := mime.FormatMediaType("attachment", map[string]string{"filename": fileName})
	if disp == "" {
		return `attachment; filename="download"`
	}
	return disp
}

func (r *handlers) handleContainerFileRead(c *gin.Context) {
	id := c.Query("id")
	filePath := c.Query("path")
	if id == "" || filePath == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing id or path"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	execID, err := r.app.DockerRepo.ContainerExecCreate(ctx, id, types.ExecConfig{
		AttachStdout: true,
		AttachStderr: true,
		Cmd:          []string{"head", "-c", "1048576", filePath},
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	resp, err := r.app.DockerRepo.ContainerExecAttach(ctx, execID.ID, types.ExecStartCheck{})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer resp.Close()
	var stdout, stderr bytes.Buffer
	_, _ = stdcopy.StdCopy(&stdout, &stderr, resp.Reader)
	if stderr.Len() > 0 && strings.Contains(stderr.String(), "No such file") {
		c.JSON(http.StatusNotFound, gin.H{"error": "file not found"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"content": stdout.String()})
}

func (r *handlers) handleContainerFileWrite(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxContainerWriteBodyBytes)
	var reqBody struct {
		ContainerID string `json:"container_id"`
		Path        string `json:"path"`
		Content     string `json:"content"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "文件内容超过体积限制（最大 10MB）"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	fileName := path.Base(reqBody.Path)
	dirPath := path.Dir(reqBody.Path)
	hdr := &tar.Header{
		Name: fileName,
		Mode: 0644,
		Size: int64(len(reqBody.Content)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if _, err := tw.Write([]byte(reqBody.Content)); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := tw.Close(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := r.app.DockerRepo.CopyToContainer(ctx, reqBody.ContainerID, dirPath, &buf, types.CopyToContainerOptions{}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func parseLsOutput(output string, basePath string) []model.FileInfo {
	files := make([]model.FileInfo, 0)
	lines := strings.Split(output, "\n")

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "total") {
			continue
		}

		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}

		mode := fields[0]
		var name string
		var modTime string
		var size int64

		for i := 3; i < len(fields) && i < 6; i++ {
			if n, err := fmt.Sscanf(fields[i], "%d", &size); n == 1 && err == nil {
				remaining := fields[i+1:]
				if len(remaining) >= 4 {
					modTime = strings.Join(remaining[:3], " ")
					name = strings.Join(remaining[3:], " ")
				} else if len(remaining) >= 3 {
					modTime = strings.Join(remaining[:2], " ")
					name = strings.Join(remaining[2:], " ")
				} else if len(remaining) >= 2 {
					modTime = remaining[0]
					name = strings.Join(remaining[1:], " ")
				} else if len(remaining) == 1 {
					name = remaining[0]
				}
				break
			}
		}

		if name == "" || name == "." || name == ".." {
			continue
		}

		if strings.Contains(name, " -> ") {
			parts := strings.SplitN(name, " -> ", 2)
			name = parts[0]
		}

		isDir := strings.HasPrefix(mode, "d") || strings.HasPrefix(mode, "l")
		filePath := path.Join(basePath, name)

		files = append(files, model.FileInfo{
			Name:    name,
			Path:    filePath,
			Size:    size,
			Mode:    mode,
			ModTime: modTime,
			IsDir:   isDir,
		})
	}

	return files
}
