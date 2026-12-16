package ssh

import (
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"rabbit-panel/repository/sqlite"
)

// handleSshCredentialsList GET /api/ssh/credentials?node_id=
// 返回某节点已保存的 SSH 用户列表（绝不含密码）
func (r *handlers) handleSshCredentialsList(c *gin.Context) {
	nodeID := c.Query("node_id")
	if nodeID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "node_id 不能为空"})
		return
	}
	list, err := r.app.SshService.ListCredentials(nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if list == nil {
		list = []*sqlite.SshCredentialRecord{}
	}
	c.JSON(http.StatusOK, list)
}

type sshCredentialCreateRequest struct {
	NodeID   string `json:"node_id" binding:"required"`
	Host     string `json:"host" binding:"required"`
	Port     int    `json:"port"`
	Username string `json:"username" binding:"required"`
	Password string `json:"password" binding:"required"`
}

// handleSshCredentialCreate POST /api/ssh/credentials
// 保存一条 SSH 用户名/密码凭证（密码加密存储）
func (r *handlers) handleSshCredentialCreate(c *gin.Context) {
	var req sshCredentialCreateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数不完整"})
		return
	}
	if req.Port <= 0 || req.Port > 65535 {
		req.Port = 22
	}
	rec, err := r.app.SshService.SaveCredential(req.NodeID, strings.TrimSpace(req.Host), req.Port, req.Username, req.Password)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, rec)
}

// handleSshCredentialDelete DELETE /api/ssh/credentials?id=
func (r *handlers) handleSshCredentialDelete(c *gin.Context) {
	id, err := strconv.ParseInt(c.Query("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "id 无效"})
		return
	}
	if err := r.app.SshService.DeleteCredential(id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已删除"})
}

// handleSshKnownHostsList GET /api/ssh/known-hosts
func (r *handlers) handleSshKnownHostsList(c *gin.Context) {
	list, err := r.app.SshService.ListKnownHosts()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if list == nil {
		list = []*sqlite.SshHostKeyRecord{}
	}
	c.JSON(http.StatusOK, list)
}

// handleSshKnownHostDelete DELETE /api/ssh/known-hosts?host=&port=
func (r *handlers) handleSshKnownHostDelete(c *gin.Context) {
	host := strings.TrimSpace(c.Query("host"))
	if host == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "host 不能为空"})
		return
	}
	port := 22
	if rawPort := strings.TrimSpace(c.Query("port")); rawPort != "" {
		p, err := strconv.Atoi(rawPort)
		if err != nil || p <= 0 || p > 65535 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "port 无效"})
			return
		}
		port = p
	}
	if err := r.app.SshService.DeleteKnownHost(host, port); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已重置主机密钥指纹"})
}

// resolveSshConnParams 统一解析 SSH 连接参数：
// credential_id > 0 时读已保存凭证并解密密码；否则校验 host/user 并规范化端口。
// WS 终端与 SFTP 接口共用。
func (r *handlers) resolveSshConnParams(credID int64, host string, port int, user, password string) (string, int, string, string, error) {
	if credID > 0 {
		rec, plain, err := r.app.SshService.CredentialForConnect(credID)
		if err != nil {
			return "", 0, "", "", err
		}
		return rec.Host, rec.Port, rec.Username, plain, nil
	}
	host = strings.TrimSpace(host)
	if host == "" || user == "" {
		return "", 0, "", "", fmt.Errorf("主机与用户名不能为空")
	}
	// host 自带 "host:port" 时拆开，避免 JoinHostPort 歧义
	if h, p, err := net.SplitHostPort(host); err == nil && p != "" {
		if pp, perr := strconv.Atoi(p); perr == nil && pp > 0 && pp <= 65535 {
			host, port = h, pp
		} else {
			host = h
		}
	}
	if port <= 0 || port > 65535 {
		port = 22
	}
	return host, port, user, password, nil
}

func sshFriendlyError(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "unable to authenticate"):
		return "认证失败：用户名或密码错误"
	case strings.Contains(msg, "connection refused"):
		return "连接被拒绝：请确认目标主机的 SSH 服务已启动且端口正确"
	case strings.Contains(msg, "i/o timeout"), strings.Contains(msg, "timed out"):
		return "连接超时：目标主机不可达或端口不通"
	case strings.Contains(msg, "no route to host"):
		return "无法到达目标主机（no route to host）"
	default:
		return msg
	}
}
