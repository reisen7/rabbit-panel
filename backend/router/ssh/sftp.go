package ssh

import (
	"encoding/base64"
	"errors"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"rabbit-panel/router/respond"
	sshservice "rabbit-panel/service/ssh"
)

// sshSftpRequest SFTP 请求体：连接参数（凭证ID或明文参数）+ 操作字段
type sshSftpRequest struct {
	CredentialID int64  `json:"credential_id"`
	Host         string `json:"host"`
	Port         int    `json:"port"`
	Username     string `json:"username"`
	Password     string `json:"password"`
	Path         string `json:"path"`
	NewPath      string `json:"new_path"`
	Name         string `json:"name"`
	Overwrite    bool   `json:"overwrite"`
	Content      string `json:"content"`
}

// openSftp 解析请求体与连接参数，建立 SSH+SFTP 会话。
// 失败时已写出错误响应，返回 ok=false；成功时调用方负责 defer 关闭两个 client。
func (r *handlers) openSftp(c *gin.Context) (cl *sftp.Client, conn *ssh.Client, req *sshSftpRequest, ok bool) {
	var body sshSftpRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		respond.Error(c, http.StatusBadRequest, "参数不完整")
		return nil, nil, nil, false
	}
	host, port, user, password, err := r.resolveSshConnParams(body.CredentialID, body.Host, body.Port, body.Username, body.Password)
	if err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return nil, nil, nil, false
	}
	cl, conn, err = r.app.SshService.NewSftpClient(host, port, user, password)
	if err != nil {
		if writeSftpConnectError(c, err) {
			return nil, nil, nil, false
		}
		return nil, nil, nil, false
	}
	return cl, conn, &body, true
}

// writeSftpConnectError keeps the host-key signal structured so arbitrary
// remote SFTP error text can never trigger a client-side TOFU reset.
func writeSftpConnectError(c *gin.Context, err error) bool {
	var mismatch *sshservice.HostKeyMismatchError
	if errors.As(err, &mismatch) {
		c.JSON(http.StatusConflict, gin.H{
			"error":    sshFriendlyError(err),
			"code":     "SSH_HOST_KEY_MISMATCH",
			"host":     mismatch.Host,
			"port":     mismatch.Port,
			"expected": mismatch.Expected,
			"got":      mismatch.Got,
		})
		return true
	}
	respond.Error(c, http.StatusInternalServerError, sshFriendlyError(err))
	return false
}

func sftpErr(c *gin.Context, err error) {
	respond.Error(c, http.StatusInternalServerError, err.Error())
}

// handleSshSftpList POST /api/ssh/sftp/list  列目录
func (r *handlers) handleSshSftpList(c *gin.Context) {
	cl, conn, req, ok := r.openSftp(c)
	if !ok {
		return
	}
	defer conn.Close()
	defer cl.Close()
	entries, err := r.app.SshService.SftpList(cl, req.Path)
	if err != nil {
		sftpErr(c, err)
		return
	}
	c.JSON(http.StatusOK, entries)
}

// handleSshSftpRead POST /api/ssh/sftp/read  读文本文件（限 2MB）
func (r *handlers) handleSshSftpRead(c *gin.Context) {
	cl, conn, req, ok := r.openSftp(c)
	if !ok {
		return
	}
	defer conn.Close()
	defer cl.Close()
	content, err := r.app.SshService.SftpRead(cl, req.Path)
	if err != nil {
		sftpErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"content": content})
}

// handleSshSftpWrite POST /api/ssh/sftp/write  覆盖写文本文件
func (r *handlers) handleSshSftpWrite(c *gin.Context) {
	cl, conn, req, ok := r.openSftp(c)
	if !ok {
		return
	}
	defer conn.Close()
	defer cl.Close()
	if req.Path == "" {
		respond.Error(c, http.StatusBadRequest, "path 不能为空")
		return
	}
	if err := r.app.SshService.SftpWrite(cl, req.Path, req.Content); err != nil {
		sftpErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已保存"})
}

// handleSshSftpMkdir POST /api/ssh/sftp/mkdir  递归创建目录
func (r *handlers) handleSshSftpMkdir(c *gin.Context) {
	cl, conn, req, ok := r.openSftp(c)
	if !ok {
		return
	}
	defer conn.Close()
	defer cl.Close()
	if req.Path == "" {
		respond.Error(c, http.StatusBadRequest, "path 不能为空")
		return
	}
	if err := r.app.SshService.SftpMkdir(cl, req.Path); err != nil {
		sftpErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已创建"})
}

func normalizeSftpDeletePath(raw string) (string, bool) {
	if raw == "" || strings.TrimSpace(raw) == "" || strings.ContainsRune(raw, '\x00') || !path.IsAbs(raw) {
		return "", false
	}
	clean := path.Clean(raw)
	if clean == "/" || clean == "." || clean == ".." {
		return "", false
	}
	return clean, true
}

func formatSftpAttachmentDisposition(fileName string) string {
	if fileName == "" || fileName == "/" || fileName == "." {
		fileName = "download"
	}
	disp := mime.FormatMediaType("attachment", map[string]string{"filename": fileName})
	if disp == "" {
		return `attachment; filename="download"`
	}
	return disp
}

// handleSshSftpDelete POST /api/ssh/sftp/delete  删除文件/目录（目录递归）
func (r *handlers) handleSshSftpDelete(c *gin.Context) {
	cl, conn, req, ok := r.openSftp(c)
	if !ok {
		return
	}
	defer conn.Close()
	defer cl.Close()
	cleanPath, valid := normalizeSftpDeletePath(req.Path)
	if !valid {
		respond.Error(c, http.StatusBadRequest, "path 无效")
		return
	}
	if err := r.app.SshService.SftpDelete(cl, cleanPath); err != nil {
		sftpErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已删除"})
}

// handleSshSftpRename POST /api/ssh/sftp/rename  重命名/移动
func (r *handlers) handleSshSftpRename(c *gin.Context) {
	cl, conn, req, ok := r.openSftp(c)
	if !ok {
		return
	}
	defer conn.Close()
	defer cl.Close()
	if req.Path == "" || req.NewPath == "" {
		respond.Error(c, http.StatusBadRequest, "path 与 new_path 不能为空")
		return
	}
	if err := r.app.SshService.SftpRename(cl, req.Path, req.NewPath); err != nil {
		sftpErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已重命名"})
}

// handleSshSftpDownload POST /api/ssh/sftp/download  流式下载文件
func (r *handlers) handleSshSftpDownload(c *gin.Context) {
	cl, conn, req, ok := r.openSftp(c)
	if !ok {
		return
	}
	defer conn.Close()
	defer cl.Close()
	f, size, err := r.app.SshService.SftpOpen(cl, req.Path)
	if err != nil {
		sftpErr(c, err)
		return
	}
	defer f.Close()
	filename := path.Base(path.Clean(req.Path))
	c.Header("Content-Disposition", formatSftpAttachmentDisposition(filename))
	c.Header("Content-Length", strconv.FormatInt(size, 10))
	c.DataFromReader(http.StatusOK, size, "application/octet-stream", f, nil)
}

// handleSshSftpUpload POST /api/ssh/sftp/upload  上传文件（body content 为 base64）
func (r *handlers) handleSshSftpUpload(c *gin.Context) {
	cl, conn, req, ok := r.openSftp(c)
	if !ok {
		return
	}
	defer conn.Close()
	defer cl.Close()
	if req.Path == "" || req.Name == "" || req.Name == "." || req.Name == ".." || path.Base(req.Name) != req.Name || strings.ContainsRune(req.Name, 0) {
		respond.Error(c, http.StatusBadRequest, "path 或 name 无效")
		return
	}
	data, err := base64.StdEncoding.DecodeString(req.Content)
	if err != nil {
		respond.Error(c, http.StatusBadRequest, "文件内容解码失败")
		return
	}
	err = r.app.SshService.SftpUpload(cl, req.Path, req.Name, data, req.Overwrite)
	switch {
	case errors.Is(err, sshservice.ErrFileExists):
		c.JSON(http.StatusConflict, gin.H{"error": sshservice.ErrFileExists.Error(), "code": "file_exists", "exists": true, "path": path.Join(req.Path, req.Name)})
		return
	case errors.Is(err, sshservice.ErrNotRegularFile):
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	case err != nil:
		sftpErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已上传"})
}
