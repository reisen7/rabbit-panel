package container

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"hash/maphash"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/errdefs"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	model "rabbit-panel/model/container"
	"rabbit-panel/router/respond"
)

const (
	maxContainerReadBytes       = 1048576  // 1 MiB 文本编辑预览上限
	maxContainerUploadBodyBytes = 50 << 20 // 50 MiB JSON 请求体（Base64 解码后约 36 MiB）
	maxContainerWriteBodyBytes  = 10 << 20 // 10 MiB 文本编辑保存上限
)

func isValidContainerFileName(name string) bool {
	if strings.TrimSpace(name) == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, "/\\\x00") {
		return false
	}
	return path.Clean(name) == name && path.Base(name) == name
}

func normalizeContainerAbsPath(raw string) (string, bool) {
	if raw == "" || strings.TrimSpace(raw) == "" || strings.ContainsRune(raw, '\x00') || !path.IsAbs(raw) {
		return "", false
	}
	return path.Clean(raw), true
}

func (r *handlers) handleContainerFilesList(c *gin.Context) {
	id := strings.TrimSpace(c.Query("id"))
	rawPath := c.Query("path")
	if rawPath == "" {
		rawPath = "/"
	}
	if id == "" {
		respond.Error(c, http.StatusBadRequest, "container id is required")
		return
	}
	dirPath, ok := normalizeContainerAbsPath(rawPath)
	if !ok {
		respond.Error(c, http.StatusBadRequest, "invalid path")
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()

	execConfig := types.ExecConfig{
		AttachStdout: true,
		AttachStderr: true,
		Cmd:          []string{"ls", "-la", "--", dirPath},
	}

	execID, err := r.app.DockerRepo.ContainerExecCreate(ctx, id, execConfig)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	resp, err := r.app.DockerRepo.ContainerExecAttach(ctx, execID.ID, types.ExecStartCheck{})
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	defer resp.Close()

	var stdout, stderr bytes.Buffer
	_, _ = stdcopy.StdCopy(&stdout, &stderr, resp.Reader)
	if stderr.Len() > 0 && (strings.Contains(stderr.String(), "No such file") || strings.Contains(stderr.String(), "not found")) {
		respond.Error(c, http.StatusNotFound, "directory not found")
		return
	}

	c.JSON(http.StatusOK, parseLsOutput(stdout.String(), dirPath))
}

func (r *handlers) handleContainerFileMkdir(c *gin.Context) {
	var reqBody struct {
		ContainerID string `json:"container_id"`
		Path        string `json:"path"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	containerID := strings.TrimSpace(reqBody.ContainerID)
	dirPath, ok := normalizeContainerAbsPath(reqBody.Path)
	if containerID == "" || !ok {
		respond.Error(c, http.StatusBadRequest, "invalid container_id or path")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	execID, err := r.app.DockerRepo.ContainerExecCreate(ctx, containerID, types.ExecConfig{
		AttachStderr: true,
		Cmd:          []string{"mkdir", "-p", "--", dirPath},
	})
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	resp, err := r.app.DockerRepo.ContainerExecAttach(ctx, execID.ID, types.ExecStartCheck{})
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	defer resp.Close()
	var stderr bytes.Buffer
	_, _ = stdcopy.StdCopy(io.Discard, &stderr, resp.Reader)
	if stderr.Len() > 0 {
		respond.Error(c, http.StatusInternalServerError, strings.TrimSpace(stderr.String()))
		return
	}
	respond.OK(c)
}

func (r *handlers) handleContainerFileDelete(c *gin.Context) {
	var reqBody struct {
		ContainerID string `json:"container_id"`
		Path        string `json:"path"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	containerID := strings.TrimSpace(reqBody.ContainerID)
	cleanPath, ok := normalizeContainerAbsPath(reqBody.Path)
	if containerID == "" || !ok {
		respond.Error(c, http.StatusBadRequest, "invalid container_id or path")
		return
	}
	for _, protected := range []string{"/", "/bin", "/sbin", "/usr", "/lib", "/lib64", "/etc", "/var", "/root", "/home"} {
		if cleanPath == protected {
			respond.Error(c, http.StatusForbidden, "cannot delete protected path")
			return
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	execID, err := r.app.DockerRepo.ContainerExecCreate(ctx, containerID, types.ExecConfig{
		AttachStderr: true,
		Cmd:          []string{"rm", "-rf", "--", cleanPath},
	})
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	resp, err := r.app.DockerRepo.ContainerExecAttach(ctx, execID.ID, types.ExecStartCheck{})
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	defer resp.Close()
	var stderr bytes.Buffer
	_, _ = stdcopy.StdCopy(io.Discard, &stderr, resp.Reader)
	if stderr.Len() > 0 {
		respond.Error(c, http.StatusInternalServerError, strings.TrimSpace(stderr.String()))
		return
	}
	respond.OK(c)
}

func (r *handlers) handleContainerFileUpload(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxContainerUploadBodyBytes)
	var reqBody struct {
		ContainerID string `json:"container_id"`
		Path        string `json:"path"`
		Filename    string `json:"filename"`
		Overwrite   bool   `json:"overwrite"`
		Content     string `json:"content"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			respond.Error(c, http.StatusRequestEntityTooLarge, "上传文件超过体积限制（最大 50MB 请求体）")
			return
		}
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	containerID := strings.TrimSpace(reqBody.ContainerID)
	dirPath, ok := normalizeContainerAbsPath(reqBody.Path)
	if containerID == "" || !ok || !isValidContainerFileName(reqBody.Filename) {
		respond.Error(c, http.StatusBadRequest, "invalid container_id, path, or filename")
		return
	}
	fileContent, err := base64.StdEncoding.DecodeString(reqBody.Content)
	if err != nil {
		respond.Error(c, http.StatusBadRequest, "invalid base64 content")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()
	policy := createOnly
	if reqBody.Overwrite {
		policy = replaceUpload
	}
	r.writeContainerFile(c, ctx, containerFileWrite{id: containerID, target: path.Join(dirPath, reqBody.Filename), data: fileContent, policy: policy})
}

func (r *handlers) handleContainerFileDownload(c *gin.Context) {
	id := c.Query("id")
	filePath := c.Query("path")
	if id == "" || filePath == "" {
		respond.Error(c, http.StatusBadRequest, "missing id or path")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()
	reader, stat, err := r.app.DockerRepo.CopyFromContainer(ctx, id, filePath)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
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
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", formatAttachmentDisposition(fileName))
	c.Header("Content-Length", fmt.Sprintf("%d", hdr.Size))
	_, _ = io.Copy(c.Writer, tr)
}

func isBinaryPreview(data []byte, truncated bool) bool {
	if bytes.IndexByte(data, 0) >= 0 {
		return true
	}
	check := data
	if truncated {
		// A byte-limited cut can split a multi-byte UTF-8 sequence; ignore only that
		// genuine incomplete tail, not arbitrary invalid bytes.
		check = trimIncompleteTrailingUTF8(check)
	}
	return !utf8.Valid(check)
}

// trimIncompleteTrailingUTF8 removes at most one trailing incomplete UTF-8
// sequence caused by a byte-length cut. Invalid bytes are left intact so the
// caller's utf8.Valid check still classifies them as binary.
func trimIncompleteTrailingUTF8(data []byte) []byte {
	for back := 1; back <= 3 && back <= len(data); back++ {
		start := len(data) - back
		b := data[start]
		if b&0xC0 == 0x80 {
			continue
		}
		seqLen := utf8LeadSequenceLength(b)
		if seqLen <= back || !isValidUTF8Prefix(b, data[start+1:]) {
			return data
		}
		return data[:start]
	}
	return data
}

func utf8LeadSequenceLength(b byte) int {
	switch {
	case b < 0x80:
		return 1
	case b >= 0xC2 && b <= 0xDF:
		return 2
	case b >= 0xE0 && b <= 0xEF:
		return 3
	case b >= 0xF0 && b <= 0xF4:
		return 4
	default:
		return 0
	}
}

func isValidUTF8Prefix(lead byte, tail []byte) bool {
	if len(tail) == 0 {
		return true
	}
	for _, b := range tail {
		if b&0xC0 != 0x80 {
			return false
		}
	}
	switch lead {
	case 0xE0:
		return tail[0] >= 0xA0 && tail[0] <= 0xBF
	case 0xED:
		return tail[0] >= 0x80 && tail[0] <= 0x9F
	case 0xF0:
		return tail[0] >= 0x90 && tail[0] <= 0xBF
	case 0xF4:
		return tail[0] >= 0x80 && tail[0] <= 0x8F
	default:
		return true
	}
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
		respond.Error(c, http.StatusBadRequest, "missing id or path")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	execID, err := r.app.DockerRepo.ContainerExecCreate(ctx, id, types.ExecConfig{
		AttachStdout: true,
		AttachStderr: true,
		Cmd:          []string{"head", "-c", strconv.Itoa(maxContainerReadBytes + 1), "--", filePath},
	})
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	resp, err := r.app.DockerRepo.ContainerExecAttach(ctx, execID.ID, types.ExecStartCheck{})
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	defer resp.Close()
	var stdout, stderr bytes.Buffer
	if _, err := stdcopy.StdCopy(&stdout, &stderr, resp.Reader); err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	execState, err := r.app.DockerRepo.ContainerExecInspect(ctx, execID.ID)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	if execState.Running {
		respond.Error(c, http.StatusBadGateway, "file read did not finish")
		return
	}
	if execState.ExitCode != 0 {
		message := strings.TrimSpace(stderr.String())
		status := http.StatusInternalServerError
		if execState.ExitCode == 1 && (strings.Contains(message, "No such file") || strings.Contains(message, "not found")) {
			status = http.StatusNotFound
		}
		if message == "" {
			message = fmt.Sprintf("file read failed (exit code %d)", execState.ExitCode)
		}
		respond.Error(c, status, message)
		return
	}

	truncated := stdout.Len() > maxContainerReadBytes
	if truncated {
		stdout.Truncate(maxContainerReadBytes)
	}
	b := stdout.Bytes()
	binary := isBinaryPreview(b, truncated)
	content := ""
	if !binary {
		if truncated {
			b = trimIncompleteTrailingUTF8(b)
		}
		content = string(b)
	}
	c.JSON(http.StatusOK, gin.H{
		"content":   content,
		"truncated": truncated,
		"binary":    binary,
		"max_bytes": maxContainerReadBytes,
	})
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
			respond.Error(c, http.StatusRequestEntityTooLarge, "文件内容超过体积限制（最大 10MB）")
			return
		}
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	containerID := strings.TrimSpace(reqBody.ContainerID)
	rawPath := reqBody.Path
	cleanPath, ok := normalizeContainerAbsPath(rawPath)
	if containerID == "" || !ok || strings.HasSuffix(rawPath, "/") || strings.HasSuffix(rawPath, "/.") || strings.HasSuffix(rawPath, "/..") || cleanPath == "/" {
		respond.Error(c, http.StatusBadRequest, "invalid container_id or path")
		return
	}
	fileName := path.Base(cleanPath)
	if !isValidContainerFileName(fileName) {
		respond.Error(c, http.StatusBadRequest, "invalid path")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	r.writeContainerFile(c, ctx, containerFileWrite{id: containerID, target: cleanPath, data: []byte(reqBody.Content), policy: editText})
}

type fileWritePolicy uint8

const (
	createOnly fileWritePolicy = iota
	replaceUpload
	editText
)

type containerFileWrite struct {
	id, target string
	data       []byte
	policy     fileWritePolicy
}

var (
	errContainerFileExists = errors.New("目标文件已存在")
	errNonRegularTarget    = errors.New("目标不是普通文件")
	errEditTooLarge        = errors.New("目标文件过大，无法备份原文")
	// Serialize edits by immutable container ID and path. Shared volumes
	// still require filesystem-level exclusion for create-only uploads.
	writeSeed  = maphash.MakeSeed()
	writeLocks [64]sync.Mutex
)

func (r *handlers) writeContainerFile(c *gin.Context, ctx context.Context, req containerFileWrite) {
	info, err := r.app.DockerRepo.ContainerInspect(ctx, req.id)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	if info.ContainerJSONBase == nil || info.ID == "" {
		respond.Error(c, http.StatusBadGateway, "容器身份缺失")
		return
	}
	req.id = info.ID
	lock := &writeLocks[maphash.String(writeSeed, req.id+"\x00"+req.target)%uint64(len(writeLocks))]
	lock.Lock()
	defer lock.Unlock()

	hdr, original, err := r.inspectContainerFile(ctx, req)
	if err == nil {
		switch {
		case req.policy != createOnly:
			err = r.replaceContainerFile(ctx, req, hdr, original)
		case info.State == nil || !info.State.Running || info.State.Paused || info.State.Restarting:
			err = errors.New("容器未正常运行，无法保证上传不覆盖已有文件")
		default:
			err = r.createContainerFile(ctx, req, hdr)
		}
	}
	switch {
	case errors.Is(err, errContainerFileExists):
		c.JSON(http.StatusConflict, gin.H{"error": errContainerFileExists.Error(), "code": "file_exists", "exists": true, "path": req.target})
	case errors.Is(err, errNonRegularTarget):
		respond.Error(c, http.StatusBadRequest, err.Error())
	case errors.Is(err, errEditTooLarge):
		respond.Error(c, http.StatusRequestEntityTooLarge, err.Error())
	case err != nil:
		respond.Error(c, http.StatusInternalServerError, err.Error())
	default:
		respond.OK(c)
	}
}

func (r *handlers) replaceContainerFile(ctx context.Context, req containerFileWrite, hdr tar.Header, original *bytes.Buffer) error {
	archive, err := containerFileArchive(hdr, req.data)
	if err != nil {
		return err
	}
	// In Docker v25 CopyUIDGID can force the configured container user
	// instead of the archive owner. Keep the default header-based mapping.
	dir := path.Dir(req.target)
	err = r.app.DockerRepo.CopyToContainer(ctx, req.id, dir, archive, types.CopyToContainerOptions{})
	if err == nil || original == nil {
		return err
	}
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if restoreErr := r.app.DockerRepo.CopyToContainer(restoreCtx, req.id, dir, original, types.CopyToContainerOptions{}); restoreErr != nil {
		return errors.Join(err, fmt.Errorf("恢复原文件失败: %w", restoreErr))
	}
	return err
}

func (r *handlers) createContainerFile(ctx context.Context, req containerFileWrite, hdr tar.Header) error {
	dir := path.Dir(req.target)
	// Check exec and cleanup support before extracting anything into a minimal image.
	const check = `command -v ln >/dev/null && command -v rm >/dev/null && test -w "$1"`
	if _, err := r.runUploadCommand(ctx, req.id, "sh", "-c", check, "upload", dir); err != nil {
		return fmt.Errorf("检查容器无覆盖上传能力失败: %w", err)
	}
	hdr.Name = ".rabbit-upload-" + uuid.NewString()
	archive, err := containerFileArchive(hdr, req.data)
	if err != nil {
		return err
	}
	stage := path.Join(dir, hdr.Name)
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if _, err := r.runUploadCommand(cleanup, req.id, "rm", "-f", "--", stage); err != nil {
			log.Printf("[Upload] 清理容器 %s 临时文件 %q 失败: %v", req.id, stage, err)
		}
	}()
	if err := r.app.DockerRepo.CopyToContainer(ctx, req.id, dir, archive, types.CopyToContainerOptions{}); err != nil {
		return fmt.Errorf("暂存上传文件失败: %w", err)
	}

	// A hard link installs the complete file without replacing any directory
	// entry. -T also prevents following a newly created directory or symlink.
	exit, err := r.runUploadCommand(ctx, req.id, "ln", "-T", "--", stage, req.target)
	if err == nil {
		return nil
	}
	if exit > 0 {
		// Distinguish EEXIST from unsupported hard links without parsing localized stderr.
		_, _, statErr := r.inspectContainerFile(ctx, req)
		if statErr != nil {
			return errors.Join(err, statErr)
		}
	}
	return fmt.Errorf("无覆盖安装上传文件失败: %w", err)
}

func (r *handlers) runUploadCommand(ctx context.Context, id string, cmd ...string) (int, error) {
	execID, err := r.app.DockerRepo.ContainerExecCreate(ctx, id, types.ExecConfig{Cmd: cmd, AttachStderr: true})
	if err != nil {
		return -1, err
	}
	resp, err := r.app.DockerRepo.ContainerExecAttach(ctx, execID.ID, types.ExecStartCheck{})
	if err != nil {
		return -1, err
	}
	defer resp.Close()
	stop := context.AfterFunc(ctx, resp.Close)
	defer stop()
	if _, err := io.Copy(io.Discard, resp.Reader); err != nil {
		return -1, err
	}
	state, err := r.app.DockerRepo.ContainerExecInspect(ctx, execID.ID)
	if err != nil {
		return -1, err
	}
	if state.Running {
		return -1, fmt.Errorf("%s 未执行完毕", cmd[0])
	}
	if state.ExitCode != 0 {
		return state.ExitCode, fmt.Errorf("%s 执行失败（退出码 %d）", cmd[0], state.ExitCode)
	}
	return 0, nil
}

func (r *handlers) inspectContainerFile(ctx context.Context, req containerFileWrite) (tar.Header, *bytes.Buffer, error) {
	hdr := tar.Header{Name: path.Base(req.target), Mode: 0o644, Typeflag: tar.TypeReg}
	// The repository exposes archive stat metadata but not the HEAD method.
	// Use HEAD for create-only requests when the native client is available.
	if req.policy == createOnly && r.app.Docker != nil {
		_, err := r.app.Docker.ContainerStatPath(ctx, req.id, req.target)
		switch {
		case err == nil:
			return hdr, nil, errContainerFileExists
		case errdefs.IsNotFound(err):
			return hdr, nil, nil
		default:
			return hdr, nil, err
		}
	}
	reader, stat, err := r.app.DockerRepo.CopyFromContainer(ctx, req.id, req.target)
	if errdefs.IsNotFound(err) || errors.Is(err, os.ErrNotExist) {
		return hdr, nil, nil
	}
	if err != nil {
		return hdr, nil, err
	}
	defer reader.Close()
	if req.policy == createOnly {
		return hdr, nil, errContainerFileExists
	}
	if !stat.Mode.IsRegular() || stat.LinkTarget != "" {
		return hdr, nil, errNonRegularTarget
	}
	tr := tar.NewReader(reader)
	old, err := tr.Next()
	if err != nil {
		return hdr, nil, fmt.Errorf("读取目标文件元数据失败: %w", err)
	}
	if old.Typeflag != tar.TypeReg || old.Linkname != "" {
		return hdr, nil, errNonRegularTarget
	}
	hdr.Mode, hdr.Uid, hdr.Gid, hdr.Uname, hdr.Gname = old.Mode, old.Uid, old.Gid, old.Uname, old.Gname
	if req.policy != editText {
		return hdr, nil, nil
	}
	if old.Size > maxContainerWriteBodyBytes {
		return hdr, nil, errEditTooLarge
	}
	original, err := io.ReadAll(tr)
	if err != nil {
		return hdr, nil, fmt.Errorf("备份原文件失败: %w", err)
	}
	backup, err := containerFileArchive(hdr, original)
	return hdr, backup, err
}

func containerFileArchive(hdr tar.Header, content []byte) (*bytes.Buffer, error) {
	hdr.Size = int64(len(content))
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&hdr); err != nil {
		return nil, err
	}
	if _, err := tw.Write(content); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return &buf, nil
}

type lsFieldSpan struct {
	text  string
	start int
	end   int
}

func scanLsFieldSpans(line string) []lsFieldSpan {
	spans := make([]lsFieldSpan, 0, 12)
	i := 0
	for i < len(line) {
		for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		if i >= len(line) {
			break
		}
		start := i
		for i < len(line) && line[i] != ' ' && line[i] != '\t' {
			i++
		}
		spans = append(spans, lsFieldSpan{text: line[start:i], start: start, end: i})
	}
	return spans
}

func parseLsOutput(output string, basePath string) []model.FileInfo {
	files := make([]model.FileInfo, 0)
	lines := strings.Split(output, "\n")

	for _, line := range lines {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "total") {
			continue
		}

		spans := scanLsFieldSpans(line)
		if len(spans) < 6 {
			continue
		}

		mode := spans[0].text
		var name string
		var modTime string
		var size int64

		for i := 3; i < len(spans) && i < 6; i++ {
			if n, err := fmt.Sscanf(spans[i].text, "%d", &size); n == 1 && err == nil {
				remStart := i + 1
				remCount := len(spans) - remStart
				nameIdx := -1
				switch {
				case remCount >= 4:
					modTime = spans[remStart].text + " " + spans[remStart+1].text + " " + spans[remStart+2].text
					nameIdx = remStart + 3
				case remCount >= 3:
					modTime = spans[remStart].text + " " + spans[remStart+1].text
					nameIdx = remStart + 2
				case remCount >= 2:
					modTime = spans[remStart].text
					nameIdx = remStart + 1
				case remCount == 1:
					nameIdx = remStart
				}
				if nameIdx > 0 {
					// Preserve exact leading, interior repeated, and trailing spaces in the filename.
					nameStart := spans[nameIdx-1].end + 1
					if nameStart <= len(line) {
						name = line[nameStart:]
					}
				}
				break
			}
		}

		if name == "" || name == "." || name == ".." {
			continue
		}

		if strings.HasPrefix(mode, "l") && strings.Contains(name, " -> ") {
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
