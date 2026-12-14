package router

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/docker/go-connections/nat"
	"github.com/gin-gonic/gin"
	ws "github.com/gorilla/websocket"
	config2 "rabbit-panel/config"
	execlib "rabbit-panel/exec"
	"rabbit-panel/middleware"
	"rabbit-panel/model"
	"rabbit-panel/repository"
	"rabbit-panel/service"
	"rabbit-panel/tool"
)

// Router Gin 路由注册器
type Router struct {
	app *config2.App
}

// NewRouter 创建路由注册器
func NewRouter(app *config2.App) *Router {
	return &Router{app: app}
}

// Register 注册所有路由到 Gin engine
func (r *Router) Register() {
	app := r.app
	engine := app.Engine
	if app.Mode == "master" {
		engine.Use(r.containerNodeProxy())
	}

	// Middleware
	authMW := middleware.AuthMiddleware(app.JWTSecret, "/api/auth/login", "/api/health")
	nodeAuthMW := middleware.NodeAuthMiddleware(app.NodeSecret)
	authOrNodeMW := middleware.AuthOrNodeMiddleware(app.JWTSecret, app.NodeSecret, "/api/auth/login", "/api/health")

	// Public routes (no auth, with rate limiting on login)
	engine.GET("/api/auth/captcha", middleware.RateLimitMiddlewareWithContext(app.Context(), 30, time.Minute), r.handleCaptcha)
	engine.POST("/api/auth/login", middleware.RateLimitMiddlewareWithContext(app.Context(), 5, time.Minute), r.handleLogin)
	engine.GET("/api/health", r.handleHealth)

	// 容器/镜像/系统只读端点：仅在 worker 模式下接受来自 Master 的节点认证；
	// master/standalone 模式下仅限管理员用户认证，避免被攻破的 Worker 反向读取 Master 容器与文件。
	readMW := authMW
	if app.Mode == "worker" {
		readMW = authOrNodeMW
	}
	api := engine.Group("/api")
	api.Use(readMW)
	{
		api.GET("/containers", r.handleContainersList)
		api.GET("/containers/logs", r.handleContainerLogs)
		api.GET("/containers/stats", r.handleContainerStats)
		api.GET("/containers/files", r.handleContainerFilesList)
		api.GET("/containers/files/download", r.handleContainerFileDownload)
		api.GET("/containers/files/read", r.handleContainerFileRead)

		// Image routes (supports node auth)
		api.GET("/images", r.handleImagesList)

		// System stats (supports node auth)
		api.GET("/system/stats", r.handleSystemStats)
	}
	// 运维端点（容器/镜像/网络/存储卷/Compose/仓库）：与只读路由组平级挂在 /api 下，
	// 避免嵌套路由组在同一请求上重复执行 authOrNodeMW 导致一次性 v2 nonce 被二次校验误拒。
	// Worker 模式下接受 Master 的节点认证；master/standalone 上仅限用户认证。
	writeMW := authMW
	if app.Mode == "worker" {
		writeMW = authOrNodeMW
	}
	apiOps := engine.Group("/api")
	apiOps.Use(writeMW)
	{
		// Container actions
		apiOps.POST("/containers/action", r.handleContainerAction)
		apiOps.POST("/containers/run", r.handleContainerRun)
		apiOps.POST("/containers/run/stream", r.handleContainerRunStream)
		apiOps.POST("/containers/run/raw", r.handleContainerRunRaw)
		apiOps.POST("/containers/exec", r.handleContainerExec)
		apiOps.GET("/containers/inspect", r.handleContainerInspect)
		apiOps.POST("/containers/update", r.handleContainerUpdate)
		apiOps.POST("/containers/rename", r.handleContainerRename)
		apiOps.POST("/containers/recreate", r.handleContainerRecreate)
		apiOps.POST("/containers/files/mkdir", r.handleContainerFileMkdir)
		apiOps.POST("/containers/files/delete", r.handleContainerFileDelete)
		apiOps.POST("/containers/files/upload", r.handleContainerFileUpload)
		apiOps.POST("/containers/files/write", r.handleContainerFileWrite)
		apiOps.GET("/containers/terminal", r.handleContainerTerminalWS)

		// Image routes (user-only)
		apiOps.POST("/images/build", r.handleImagesBuild)
		apiOps.POST("/images/pull", r.handleImagesPull)
		apiOps.POST("/images/remove", r.handleImagesRemove)

		// Network routes
		apiOps.GET("/networks", r.handleNetworksList)
		apiOps.POST("/networks/create", r.handleNetworksCreate)
		apiOps.POST("/networks/remove", r.handleNetworksRemove)
		apiOps.GET("/networks/inspect", r.handleNetworksInspect)
		apiOps.POST("/networks/connect", r.handleNetworksConnect)
		apiOps.POST("/networks/disconnect", r.handleNetworksDisconnect)

		// Volume routes
		apiOps.GET("/volumes", r.handleVolumesList)
		apiOps.POST("/volumes/create", r.handleVolumesCreate)
		apiOps.POST("/volumes/remove", r.handleVolumesRemove)
		apiOps.POST("/volumes/prune", r.handleVolumesPrune)

		// Compose routes
		apiOps.GET("/compose/list", r.handleComposeList)
		apiOps.POST("/compose/create", r.handleComposeCreate)
		apiOps.GET("/compose/file", r.handleComposeFile)
		apiOps.POST("/compose/file", r.handleComposeFile)
		apiOps.POST("/compose/action", r.handleComposeAction)
		apiOps.POST("/compose/delete", r.handleComposeDelete)
		apiOps.GET("/compose/status", r.handleComposeStatus)
		apiOps.POST("/compose/save", r.handleComposeSaveFile)

		// Registry routes
		apiOps.GET("/registries", r.handleRegistriesList)
		apiOps.POST("/registries/create", r.handleRegistriesCreate)
		apiOps.POST("/registries/remove", r.handleRegistriesRemove)
		apiOps.POST("/registries/test", r.handleRegistriesTest)

	}

	// 面板端点（认证/SSH/智能体/设置/更新）：与只读路由组平级挂在 /api 下，任何节点上都仅限用户认证，
	// 节点认证绝不能读取 SSH 凭证、LLM API Key 或改写面板配置。
	apiAuth := engine.Group("/api")
	apiAuth.Use(authMW)
	{
		// Docker config routes
		apiAuth.GET("/docker/info", r.handleDockerInfo)
		apiAuth.GET("/docker/config", r.handleDockerConfigGet)
		apiAuth.POST("/docker/config/update", r.handleDockerConfigUpdate)
		apiAuth.POST("/docker/restart", r.handleDockerRestart)

		// Auth routes
		apiAuth.POST("/auth/change-password", r.handleChangePassword)
		apiAuth.POST("/auth/logout", r.handleLogout)
		apiAuth.GET("/auth/me", r.handleGetCurrentUser)

		// SSH 凭证、主机指纹与终端（用户名/密码登录节点）
		apiAuth.GET("/ssh/credentials", r.handleSshCredentialsList)
		apiAuth.POST("/ssh/credentials", r.handleSshCredentialCreate)
		apiAuth.DELETE("/ssh/credentials", r.handleSshCredentialDelete)
		apiAuth.GET("/ssh/known-hosts", r.handleSshKnownHostsList)
		apiAuth.DELETE("/ssh/known-hosts", r.handleSshKnownHostDelete)
		apiAuth.GET("/ssh/terminal", r.handleSshTerminalWS)
		// SFTP 文件管理（每次请求独立拨号；连接参数与终端同一套）
		apiAuth.POST("/ssh/sftp/list", r.handleSshSftpList)
		apiAuth.POST("/ssh/sftp/read", r.handleSshSftpRead)
		apiAuth.POST("/ssh/sftp/write", r.handleSshSftpWrite)
		apiAuth.POST("/ssh/sftp/mkdir", r.handleSshSftpMkdir)
		apiAuth.POST("/ssh/sftp/delete", r.handleSshSftpDelete)
		apiAuth.POST("/ssh/sftp/rename", r.handleSshSftpRename)
		apiAuth.POST("/ssh/sftp/download", r.handleSshSftpDownload)
		apiAuth.POST("/ssh/sftp/upload", r.handleSshSftpUpload)

		// 镜像收藏（面板级数据，不经节点代理）
		apiAuth.GET("/image-favorites", r.handleImageFavoritesList)
		apiAuth.POST("/image-favorites", r.handleImageFavoriteUpsert)
		apiAuth.DELETE("/image-favorites", r.handleImageFavoriteDelete)

		// Agent routes
		apiAuth.POST("/agent/chat", r.handleAgentChat)
		apiAuth.POST("/agent/confirm", r.handleAgentConfirm)
		apiAuth.GET("/agent/history", r.handleAgentHistory)
		apiAuth.POST("/agent/history", r.handleAgentHistory)
		apiAuth.DELETE("/agent/history", r.handleAgentHistory)
		apiAuth.GET("/settings/agent", r.handleAgentConfig)
		apiAuth.POST("/settings/agent", r.handleAgentConfig)
		apiAuth.POST("/settings/agent/models", r.handleAgentModels)
		apiAuth.POST("/settings/agent/test", r.handleAgentTest)
		apiAuth.GET("/settings/notify", r.handleNotifySettings)
		apiAuth.POST("/settings/notify", r.handleNotifySettings)
		apiAuth.POST("/settings/notify/test", r.handleNotifyTest)
		apiAuth.GET("/settings/notify/history", r.handleNotifyHistory)
		apiAuth.DELETE("/settings/notify/history", r.handleNotifyHistoryClear)
		apiAuth.GET("/channels/wechat", r.handleWeChatStatus)
		apiAuth.POST("/channels/wechat/qrcode", r.handleWeChatQRCode)
		apiAuth.GET("/channels/wechat/qrcode/status", r.handleWeChatQRStatus)
		apiAuth.POST("/channels/wechat/verify", r.handleWeChatVerify)
		apiAuth.DELETE("/channels/wechat", r.handleWeChatUnbind)

		apiAuth.GET("/system/update/check", r.handleUpdateCheck)
		apiAuth.GET("/system/update/status", r.handleUpdateStatus)
		apiAuth.POST("/system/update/run", r.handleUpdateRun)
		apiAuth.POST("/system/update/apply", r.handleUpdateApply)
		apiAuth.POST("/system/update/ignore", r.handleUpdateIgnore)
		apiAuth.POST("/system/update/clear-ignore", r.handleUpdateClearIgnore)
		apiAuth.POST("/system/update/clear-state", r.handleUpdateClearState)
	}

	// Master-only routes
	if app.Mode == "master" {
		apiAuth.GET("/nodes", r.handleNodesList)
		apiAuth.DELETE("/nodes", r.handleNodeDelete)

		// Node auth routes (separate group)
		nodeGroup := engine.Group("/api")
		nodeGroup.Use(nodeAuthMW)
		{
			nodeGroup.POST("/nodes/register", r.handleNodeRegister)
			nodeGroup.POST("/nodes/heartbeat", r.handleNodeHeartbeat)
			nodeGroup.POST("/nodes/events", r.handleNodeEvent)
		}

		apiAuth.POST("/containers/schedule", r.handleContainerSchedule)
		apiAuth.GET("/containers/all", r.handleAllContainers)
	}

	// SPA fallback - serve static files. Worker 只提供接口，不提供面板页面。
	engine.NoRoute(func(c *gin.Context) {
		path := c.Request.URL.Path
		// Skip API routes
		if strings.HasPrefix(path, "/api/") {
			c.Status(http.StatusNotFound)
			return
		}
		if app.Mode != "master" {
			c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(workerOnlyPage()))
			return
		}
		// Handle static asset prefixes
		if strings.HasPrefix(path, "/static/") {
			path = strings.TrimPrefix(path, "/static")
		}
		if path == "/" {
			path = "/index.html"
		}
		serveEmbeddedFile(c, r.app.StaticFS, path)
	})
}

func workerOnlyPage() string {
	masterURL := strings.TrimSpace(os.Getenv("MASTER_URL"))
	hint := "请通过 Master 面板查看和操作。"
	if masterURL != "" {
		hint = "请打开 Master 面板：" + masterURL
	}
	return `<!DOCTYPE html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Rabbit Panel Worker</title>
</head>
<body style="margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#111;color:#eee;font-family:sans-serif">
  <div style="max-width:520px;padding:32px">
    <h1 style="margin:0 0 12px;font-size:28px">这是 Worker 节点</h1>
    <p style="margin:0;line-height:1.6;color:#bbb">此节点不提供管理界面。容器、日志和终端都在 Master 上查看和操作。</p>
    <p style="margin:16px 0 0;line-height:1.6">` + hint + `</p>
  </div>
</body>
</html>`
}

func serveEmbeddedFile(c *gin.Context, embeddedFS fs.FS, path string) {
	cleanPath := strings.TrimPrefix(path, "/")
	if cleanPath == "" {
		cleanPath = "index.html"
	}

	fileData, err := fs.ReadFile(embeddedFS, ".dist/"+cleanPath)
	if err != nil {
		if strings.HasPrefix(cleanPath, "assets/") {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		fileData, err = fs.ReadFile(embeddedFS, ".dist/index.html")
		if err != nil {
			c.Status(http.StatusNotFound)
			return
		}
		writeEmbedded(c, "index.html", fileData)
		return
	}

	writeEmbedded(c, cleanPath, fileData)
}

// staticGzipCache 缓存嵌入文件的 gzip 结果。文件打进二进制后不会变，同一路径只压缩一次。
var staticGzipCache sync.Map

// writeEmbedded 写出前端静态文件。
// Vite 产物在 assets/ 下且文件名带内容哈希，可以长期缓存。
// index.html 不缓存，这样升级后浏览器会拿到新的文件名。
func writeEmbedded(c *gin.Context, path string, data []byte) {
	if strings.HasPrefix(path, "assets/") {
		c.Header("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		c.Header("Cache-Control", "no-cache")
	}

	contentType := detectContentType(path)
	if acceptsGzip(c.Request) && compressibleStatic(path) && len(data) >= 1024 {
		c.Header("Vary", "Accept-Encoding")
		compressed := gzipStatic(path, data)
		if len(compressed) > 0 && len(compressed) < len(data) {
			c.Header("Content-Encoding", "gzip")
			c.Data(http.StatusOK, contentType, compressed)
			return
		}
	}
	c.Data(http.StatusOK, contentType, data)
}

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		token := strings.TrimSpace(part)
		if i := strings.Index(token, ";"); i >= 0 {
			token = strings.TrimSpace(token[:i])
		}
		if token == "gzip" {
			return true
		}
	}
	return false
}

func compressibleStatic(path string) bool {
	switch {
	case strings.HasSuffix(path, ".js"),
		strings.HasSuffix(path, ".css"),
		strings.HasSuffix(path, ".html"),
		strings.HasSuffix(path, ".svg"),
		strings.HasSuffix(path, ".json"):
		return true
	default:
		return false
	}
}

func gzipStatic(path string, data []byte) []byte {
	if v, ok := staticGzipCache.Load(path); ok {
		return v.([]byte)
	}
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.DefaultCompression)
	if err != nil {
		return nil
	}
	if _, err := zw.Write(data); err != nil {
		return nil
	}
	if err := zw.Close(); err != nil {
		return nil
	}
	compressed := buf.Bytes()
	actual, _ := staticGzipCache.LoadOrStore(path, compressed)
	return actual.([]byte)
}

func detectContentType(path string) string {
	switch {
	case strings.HasSuffix(path, ".html"):
		return "text/html; charset=utf-8"
	case strings.HasSuffix(path, ".js"):
		return "application/javascript; charset=utf-8"
	case strings.HasSuffix(path, ".css"):
		return "text/css; charset=utf-8"
	case strings.HasSuffix(path, ".svg"):
		return "image/svg+xml"
	case strings.HasSuffix(path, ".json"):
		return "application/json; charset=utf-8"
	case strings.HasSuffix(path, ".png"):
		return "image/png"
	case strings.HasSuffix(path, ".jpg"), strings.HasSuffix(path, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(path, ".webp"):
		return "image/webp"
	default:
		return "application/octet-stream"
	}
}

// === Auth Handlers ===

func (r *Router) handleCaptcha(c *gin.Context) {
	captchaID, imgBase64, err := middleware.GetCaptchaManager().Generate()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "生成验证码失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"captcha_id": captchaID,
		"image":      "data:image/png;base64," + imgBase64,
	})
}

func (r *Router) handleLogin(c *gin.Context) {
	var reqBody struct {
		Username  string `json:"username"`
		Password  string `json:"password"`
		CaptchaID string `json:"captcha_id"`
		Captcha   string `json:"captcha"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	// 验证验证码
	if !middleware.GetCaptchaManager().Verify(reqBody.CaptchaID, reqBody.Captcha) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "验证码错误或已过期"})
		return
	}

	user, err := r.app.SQLiteRepo.GetUser(reqBody.Username)
	if err != nil || user == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "用户名或密码错误"})
		return
	}

	err = r.app.SQLiteRepo.VerifyPassword(user.ID, reqBody.Password)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "用户名或密码错误"})
		return
	}

	token, _ := middleware.GenerateToken(user.Username, user.NeedChangePassword, r.app.JWTSecret)

	r.setAuthCookie(c, token, 86400)
	c.JSON(http.StatusOK, gin.H{
		"token":                token,
		"need_change_password": user.NeedChangePassword,
		"message":              "登录成功",
	})
}

func (r *Router) handleHealth(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	_, err := r.app.DockerRepo.Ping(ctx)
	if err != nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	c.String(http.StatusOK, "OK")
}

func (r *Router) handleChangePassword(c *gin.Context) {
	var reqBody struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	username, _ := c.Get("username")
	usernameStr, ok := username.(string)
	if !ok || usernameStr == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "未授权"})
		return
	}

	err := r.app.SQLiteRepo.ChangePassword(usernameStr, reqBody.OldPassword, reqBody.NewPassword)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	token, _ := middleware.GenerateToken(usernameStr, false, r.app.JWTSecret)
	r.setAuthCookie(c, token, 86400)
	c.JSON(http.StatusOK, gin.H{"message": "密码修改成功", "token": token})
}

// setAuthCookie 写入登录态 Cookie。
//
// Secure 标志随实际连接协议自动决定：原生 HTTPS、TLS 终止于反向代理
// （X-Forwarded-Proto: https）或请求本身是 TLS 时置为 true，避免明文链路携带 token。
func (r *Router) setAuthCookie(c *gin.Context, value string, maxAge int) {
	secure := r.app.TLS.Enabled ||
		c.Request.TLS != nil ||
		strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
	// SameSite=Lax：跨站子请求不携带登录态，CSRF 纵深防御（面板 API 均为同源）
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie("token", value, maxAge, "/", "", secure, true)
}

func (r *Router) handleLogout(c *gin.Context) {
	r.setAuthCookie(c, "", -1)
	c.JSON(http.StatusOK, gin.H{"message": "登出成功"})
}

func (r *Router) handleGetCurrentUser(c *gin.Context) {
	username, _ := c.Get("username")
	needChangePassword, _ := c.Get("need_change_password")
	c.JSON(http.StatusOK, gin.H{
		"username":             username,
		"need_change_password": needChangePassword == true,
	})
}

// === Container Handlers ===

func (r *Router) handleContainersList(c *gin.Context) {
	containers, err := r.app.ContainerService.ListContainers(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, containers)
}

func (r *Router) handleContainerAction(c *gin.Context) {
	var reqBody struct {
		ContainerID string `json:"container_id"`
		Action      string `json:"action"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	ctx := c.Request.Context()
	var err error
	switch reqBody.Action {
	case "start":
		err = r.app.ContainerService.StartContainer(ctx, reqBody.ContainerID)
	case "stop":
		if r.app.NotifyService != nil {
			r.app.NotifyService.MarkExpectedStop(reqBody.ContainerID)
		}
		err = r.app.ContainerService.StopContainer(ctx, reqBody.ContainerID)
	case "restart":
		if r.app.NotifyService != nil {
			r.app.NotifyService.MarkExpectedStop(reqBody.ContainerID)
		}
		err = r.app.ContainerService.RestartContainer(ctx, reqBody.ContainerID)
	case "remove":
		if r.app.NotifyService != nil {
			r.app.NotifyService.MarkExpectedStop(reqBody.ContainerID)
		}
		err = r.app.ContainerService.RemoveContainer(ctx, reqBody.ContainerID, true)
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown action"})
		return
	}

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleContainerRun(c *gin.Context) {
	var reqBody struct {
		Image   string `json:"image"`
		Name    string `json:"name"`
		Restart string `json:"restart"`
		Network string `json:"network"`
		Ports   []struct {
			Host      string `json:"host"`
			Container string `json:"container"`
		} `json:"ports"`
		Env []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"env"`
		Volumes []struct {
			Host      string `json:"host"`
			Container string `json:"container"`
		} `json:"volumes"`
	}

	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	if reqBody.Image == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "镜像名称不能为空"})
		return
	}

	ctx := c.Request.Context()

	// Pull image if needed
	_, _, err := r.app.DockerRepo.ImageInspectWithRaw(ctx, reqBody.Image)
	if err != nil {
		reader, err := r.app.DockerRepo.ImagePull(ctx, reqBody.Image, r.app.RegistryService.PullOptions(reqBody.Image))
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("拉取镜像失败: %v", err)})
			return
		}
		_, _ = io.Copy(io.Discard, reader)
		_ = reader.Close()
	}

	// Build container config
	containerConfig := &container.Config{Image: reqBody.Image}
	for _, env := range reqBody.Env {
		if env.Key != "" {
			containerConfig.Env = append(containerConfig.Env, fmt.Sprintf("%s=%s", env.Key, env.Value))
		}
	}

	hostConfig := &container.HostConfig{}
	if len(reqBody.Ports) > 0 {
		portBindings := make(map[nat.Port][]nat.PortBinding)
		exposedPorts := make(map[nat.Port]struct{})
		for _, p := range reqBody.Ports {
			if p.Host != "" && p.Container != "" {
				cPort := nat.Port(p.Container + "/tcp")
				exposedPorts[cPort] = struct{}{}
				portBindings[cPort] = []nat.PortBinding{{HostIP: "0.0.0.0", HostPort: p.Host}}
			}
		}
		containerConfig.ExposedPorts = exposedPorts
		hostConfig.PortBindings = portBindings
	}
	for _, v := range reqBody.Volumes {
		if v.Host != "" && v.Container != "" {
			hostConfig.Binds = append(hostConfig.Binds, fmt.Sprintf("%s:%s", v.Host, v.Container))
		}
	}
	if reqBody.Restart != "" {
		hostConfig.RestartPolicy = container.RestartPolicy{Name: container.RestartPolicyMode(reqBody.Restart)}
	}
	if reqBody.Network != "" {
		hostConfig.NetworkMode = container.NetworkMode(reqBody.Network)
	}

	resp, err := r.app.DockerRepo.ContainerCreate(ctx, containerConfig, hostConfig, nil, nil, reqBody.Name)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("创建容器失败: %v", err)})
		return
	}

	if err := r.app.DockerRepo.ContainerStart(ctx, resp.ID, container.StartOptions{}); err != nil {
		r.app.DockerRepo.ContainerRemove(ctx, resp.ID, container.RemoveOptions{Force: true})
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("启动容器失败: %v", err)})
		return
	}

	r.app.CacheRepo.InvalidateContainers()
	c.JSON(http.StatusOK, gin.H{"status": "success", "id": resp.ID})
}

func (r *Router) handleContainerRunStream(c *gin.Context) {
	var reqBody struct {
		Image   string `json:"image"`
		Name    string `json:"name"`
		Restart string `json:"restart"`
		Network string `json:"network"`
		Ports   []struct {
			Host      string `json:"host"`
			Container string `json:"container"`
		} `json:"ports"`
		Env []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"env"`
		Volumes []struct {
			Host      string `json:"host"`
			Container string `json:"container"`
		} `json:"volumes"`
	}

	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	if reqBody.Image == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "镜像名称不能为空"})
		return
	}

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.Status(http.StatusInternalServerError)
		return
	}

	sendLog := func(msg string) {
		sseWriteJSON(c.Writer, flusher, gin.H{"type": "log", "message": msg})
		flusher.Flush()
	}
	sendError := func(msg string) {
		sseWriteJSON(c.Writer, flusher, gin.H{"type": "error", "message": msg})
		flusher.Flush()
	}
	sendSuccess := func(id string) {
		sseWriteJSON(c.Writer, flusher, gin.H{"type": "success", "id": id})
		flusher.Flush()
	}

	ctx := c.Request.Context()

	// Check image
	sendLog("检查本地镜像...")
	_, _, err := r.app.DockerRepo.ImageInspectWithRaw(ctx, reqBody.Image)
	if err != nil {
		sendLog(fmt.Sprintf("镜像 %s 不存在，开始拉取...", reqBody.Image))
		reader, err := r.app.DockerRepo.ImagePull(ctx, reqBody.Image, r.app.RegistryService.PullOptions(reqBody.Image))
		if err != nil {
			sendError(fmt.Sprintf("拉取镜像失败: %v", err))
			return
		}
		pullErr := func() error {
			defer reader.Close()
			decoder := json.NewDecoder(reader)
			for {
				var status struct {
					Status   string `json:"status"`
					Progress string `json:"progress"`
					ID       string `json:"id"`
					Error    string `json:"error"`
				}
				if err := decoder.Decode(&status); err != nil {
					if err == io.EOF {
						return nil
					}
					return err
				}
				if status.Error != "" {
					return fmt.Errorf("%s", status.Error)
				}
				if status.Progress != "" {
					sendLog(fmt.Sprintf("%s: %s %s", status.ID, status.Status, status.Progress))
				} else if status.Status != "" {
					sendLog(status.Status)
				}
			}
		}()
		if pullErr != nil {
			sendError(fmt.Sprintf("拉取镜像失败: %v", pullErr))
			return
		}
		sendLog("镜像拉取完成")
	} else {
		sendLog("镜像已存在")
	}

	// Build config
	containerConfig := &container.Config{Image: reqBody.Image}
	for _, env := range reqBody.Env {
		if env.Key != "" {
			containerConfig.Env = append(containerConfig.Env, fmt.Sprintf("%s=%s", env.Key, env.Value))
		}
	}
	hostConfig := &container.HostConfig{}
	if len(reqBody.Ports) > 0 {
		portBindings := make(map[nat.Port][]nat.PortBinding)
		exposedPorts := make(map[nat.Port]struct{})
		for _, p := range reqBody.Ports {
			if p.Host != "" && p.Container != "" {
				cPort := nat.Port(p.Container + "/tcp")
				exposedPorts[cPort] = struct{}{}
				portBindings[cPort] = []nat.PortBinding{{HostIP: "0.0.0.0", HostPort: p.Host}}
			}
		}
		containerConfig.ExposedPorts = exposedPorts
		hostConfig.PortBindings = portBindings
	}
	for _, v := range reqBody.Volumes {
		if v.Host != "" && v.Container != "" {
			hostConfig.Binds = append(hostConfig.Binds, fmt.Sprintf("%s:%s", v.Host, v.Container))
		}
	}
	if reqBody.Restart != "" {
		hostConfig.RestartPolicy = container.RestartPolicy{Name: container.RestartPolicyMode(reqBody.Restart)}
	}
	if reqBody.Network != "" {
		hostConfig.NetworkMode = container.NetworkMode(reqBody.Network)
	}

	sendLog("创建容器...")
	resp, err := r.app.DockerRepo.ContainerCreate(ctx, containerConfig, hostConfig, nil, nil, reqBody.Name)
	if err != nil {
		sendError(fmt.Sprintf("创建容器失败: %v", err))
		return
	}
	shortID := resp.ID
	if len(shortID) > 12 {
		shortID = shortID[:12]
	}
	sendLog(fmt.Sprintf("容器已创建，ID: %s", shortID))

	sendLog("启动容器...")
	if err := r.app.DockerRepo.ContainerStart(ctx, resp.ID, container.StartOptions{}); err != nil {
		r.app.DockerRepo.ContainerRemove(ctx, resp.ID, container.RemoveOptions{Force: true})
		sendError(fmt.Sprintf("启动容器失败: %v", err))
		return
	}

	sendLog("容器启动成功！")
	r.app.CacheRepo.InvalidateContainers()
	sendSuccess(shortID)
}

func (r *Router) handleContainerRunRaw(c *gin.Context) {
	var reqBody struct {
		Command string `json:"command"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	cmd := strings.TrimSpace(reqBody.Command)
	if cmd == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "命令不能为空"})
		return
	}

	// 按 shell 词法拆分后直接 exec docker，不经过 shell 解释器：
	// 分词之外的元字符（; | & ` $ 等）只作为普通参数传给 docker，无法形成命令注入。
	args, err := splitShellWords(cmd)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "命令解析失败: " + err.Error()})
		return
	}
	if len(args) < 2 || args[0] != "docker" || args[1] != "run" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "只支持 docker run 命令"})
		return
	}

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.Status(http.StatusInternalServerError)
		return
	}

	var writeMu sync.Mutex
	sendLog := func(msg string) {
		writeMu.Lock()
		sseWriteJSON(c.Writer, flusher, gin.H{"type": "log", "message": msg})
		flusher.Flush()
		writeMu.Unlock()
	}
	sendError := func(msg string) {
		writeMu.Lock()
		sseWriteJSON(c.Writer, flusher, gin.H{"type": "error", "message": msg})
		flusher.Flush()
		writeMu.Unlock()
	}
	sendSuccess := func(id string) {
		writeMu.Lock()
		sseWriteJSON(c.Writer, flusher, gin.H{"type": "success", "id": id})
		flusher.Flush()
		writeMu.Unlock()
	}

	sendLog(fmt.Sprintf("执行命令: %s", cmd))

	execCmd := exec.CommandContext(c.Request.Context(), args[0], args[1:]...)

	stdout, err := execCmd.StdoutPipe()
	if err != nil {
		sendError(fmt.Sprintf("获取输出失败: %v", err))
		return
	}
	stderr, err := execCmd.StderrPipe()
	if err != nil {
		sendError(fmt.Sprintf("获取错误输出失败: %v", err))
		return
	}

	if err := execCmd.Start(); err != nil {
		sendError(fmt.Sprintf("启动命令失败: %v", err))
		return
	}

	var (
		idMu        sync.Mutex
		containerID string
		wg          sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			if len(line) == 64 || len(line) == 12 {
				id := line
				if len(id) > 12 {
					id = id[:12]
				}
				idMu.Lock()
				containerID = id
				idMu.Unlock()
			}
			sendLog(line)
		}
	}()

	go func() {
		defer wg.Done()
		scanner := bufio.NewScanner(stderr)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			sendLog(scanner.Text())
		}
	}()

	// 按 os/exec 契约：必须等待所有 StdoutPipe/StderrPipe 读完后再调用 Wait()
	wg.Wait()

	if err := execCmd.Wait(); err != nil {
		sendError(fmt.Sprintf("命令执行失败: %v", err))
		return
	}

	r.app.CacheRepo.InvalidateContainers()
	idMu.Lock()
	cid := containerID
	idMu.Unlock()
	if cid != "" {
		sendSuccess(cid)
	} else {
		sendSuccess("completed")
	}
}

func (r *Router) handleContainerLogs(c *gin.Context) {
	id := c.Query("id")
	tail := c.DefaultQuery("tail", "100")
	follow := c.Query("follow") != "false"

	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()

	// 先探测容器是否启用 TTY：TTY 容器日志是原始字节流，非 TTY 容器带 8 字节多路复用帧头。
	isTTY := false
	inspectCtx, inspectCancel := context.WithTimeout(ctx, 3*time.Second)
	if info, err := r.app.DockerRepo.ContainerInspect(inspectCtx, id); err == nil && info.Config != nil {
		isTTY = info.Config.Tty
	}
	inspectCancel()

	reader, err := r.app.ContainerService.GetContainerLogs(ctx, id, tail, follow)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer reader.Close()

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return
	}

	// 无论 follow=true/false 均流式逐行输出，避免 tail=all 整段读入内存 OOM；
	// 非 TTY 使用 Docker 官方 stdcopy.StdCopy 解帧，彻底消除大帧 (>64KB) 错位。
	lineWriter := newSSEDataLineWriter(c.Writer, flusher, follow)
	if isTTY {
		_, _ = io.Copy(lineWriter, reader)
	} else {
		_, _ = stdcopy.StdCopy(lineWriter, lineWriter, reader)
	}
	lineWriter.FlushRemainder()
}

const (
	maxContainerLogLineBytes    = 64 * 1024
	maxContainerUploadBodyBytes = 50 << 20 // 50 MiB JSON 请求体（Base64 解码后约 36 MiB）
	maxContainerWriteBodyBytes  = 10 << 20 // 10 MiB 文本编辑保存上限
)

// sseDataLineWriter 按行流式写出 SSE `data: <line>\n\n`，限制单行缓冲避免超长无换行日志撑爆内存。
type sseDataLineWriter struct {
	w          io.Writer
	flusher    http.Flusher
	flushEvery int
	written    int
	pending    bytes.Buffer
}

func newSSEDataLineWriter(w io.Writer, flusher http.Flusher, immediate bool) *sseDataLineWriter {
	flushEvery := 32
	if immediate {
		flushEvery = 1
	}
	return &sseDataLineWriter{
		w:          w,
		flusher:    flusher,
		flushEvery: flushEvery,
	}
}

func (s *sseDataLineWriter) Write(p []byte) (int, error) {
	total := len(p)
	for len(p) > 0 {
		idx := bytes.IndexByte(p, '\n')
		if idx >= 0 {
			chunk := p[:idx]
			p = p[idx+1:]
			if s.pending.Len() == 0 {
				if err := s.emit(string(chunk)); err != nil {
					return total - len(p), err
				}
			} else {
				s.pending.Write(chunk)
				line := s.pending.String()
				s.pending.Reset()
				if err := s.emit(line); err != nil {
					return total - len(p), err
				}
			}
			continue
		}

		// 无换行片段：按 maxContainerLogLineBytes 截断分片输出，保证内存占用有上界
		space := maxContainerLogLineBytes - s.pending.Len()
		if len(p) < space {
			s.pending.Write(p)
			break
		}
		if space > 0 {
			s.pending.Write(p[:space])
			p = p[space:]
		}
		line := s.pending.String()
		s.pending.Reset()
		if err := s.emit(line); err != nil {
			return total - len(p), err
		}
	}
	return total, nil
}

func (s *sseDataLineWriter) emit(raw string) error {
	line := strings.TrimRight(raw, "\r\n\t ")
	if line == "" {
		return nil
	}
	if _, err := fmt.Fprintf(s.w, "data: %s\n\n", line); err != nil {
		return err
	}
	s.written++
	if s.written >= s.flushEvery {
		s.flusher.Flush()
		s.written = 0
	}
	return nil
}

func (s *sseDataLineWriter) FlushRemainder() {
	if s.pending.Len() > 0 {
		_ = s.emit(s.pending.String())
		s.pending.Reset()
	}
	s.flusher.Flush()
	s.written = 0
}

func (r *Router) handleContainerExec(c *gin.Context) {
	var reqBody struct {
		ContainerID string   `json:"container_id"`
		Command     []string `json:"command"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	output, exitCode, err := r.app.TerminalService.ExecCommand(c.Request.Context(), reqBody.ContainerID, reqBody.Command)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"output": output, "exit_code": exitCode})
}

func (r *Router) handleContainerInspect(c *gin.Context) {
	id := c.Query("id")
	inspect, err := r.app.TerminalService.GetContainerInspect(c.Request.Context(), id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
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

	volumes := []map[string]string{}
	for _, bind := range inspect.HostConfig.Binds {
		parts := strings.SplitN(bind, ":", 3)
		vol := map[string]string{"host": "", "container": "", "mode": "rw"}
		if len(parts) >= 1 {
			vol["host"] = parts[0]
		}
		if len(parts) >= 2 {
			vol["container"] = parts[1]
		}
		if len(parts) >= 3 {
			vol["mode"] = parts[2]
		}
		volumes = append(volumes, vol)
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
		"id":              inspect.ID[:12],
		"fullId":          inspect.ID,
		"name":            strings.TrimPrefix(inspect.Name, "/"),
		"image":           inspect.Config.Image,
		"imageId":         inspect.Image,
		"created":         inspect.Created,
		"started":         inspect.State.StartedAt,
		"finished":        inspect.State.FinishedAt,
		"state":           inspect.State.Status,
		"running":         inspect.State.Running,
		"paused":          inspect.State.Paused,
		"pid":             inspect.State.Pid,
		"exitCode":        inspect.State.ExitCode,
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
		"memory":          inspect.HostConfig.Memory / 1024 / 1024,
		"memorySwap":      inspect.HostConfig.MemorySwap / 1024 / 1024,
		"memoryRes":       inspect.HostConfig.MemoryReservation / 1024 / 1024,
		"cpus":            float64(inspect.HostConfig.NanoCPUs) / 1e9,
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
		"labels":          inspect.Config.Labels,
		"logDriver":       inspect.HostConfig.LogConfig.Type,
		"logOptions":      inspect.HostConfig.LogConfig.Config,
	})
}

func (r *Router) handleContainerUpdate(c *gin.Context) {
	var reqBody struct {
		ContainerID string  `json:"container_id"`
		Memory      int64   `json:"memory"`
		CPUs        float64 `json:"cpus"`
		Restart     string  `json:"restart"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	err := r.app.TerminalService.UpdateContainer(c.Request.Context(), reqBody.ContainerID, reqBody.Memory, reqBody.CPUs, reqBody.Restart)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleContainerRename(c *gin.Context) {
	var reqBody struct {
		ContainerID string `json:"container_id"`
		NewName     string `json:"new_name"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	err := r.app.TerminalService.RenameContainer(c.Request.Context(), reqBody.ContainerID, reqBody.NewName)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleContainerRecreate(c *gin.Context) {
	var reqBody model.RecreateContainerRequest
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	execReq := &execlib.RecreateRequest{
		ContainerID: reqBody.ContainerID,
		Name:        reqBody.Name,
		Image:       reqBody.Image,
		Restart:     reqBody.Restart,
		Network:     reqBody.Network,
		Memory:      reqBody.Memory,
		CPUs:        reqBody.CPUs,
		Privileged:  reqBody.Privileged,
		TTY:         reqBody.TTY,
	}
	for _, port := range reqBody.Ports {
		execReq.Ports = append(execReq.Ports, execlib.PortMapping{
			Host:      port.Host,
			Container: port.Container,
		})
	}
	for _, volume := range reqBody.Volumes {
		execReq.Volumes = append(execReq.Volumes, execlib.VolumeMapping{
			Host:      volume.Host,
			Container: volume.Container,
		})
	}
	for _, env := range reqBody.Env {
		execReq.Env = append(execReq.Env, execlib.EnvVar{
			Key:   env.Key,
			Value: env.Value,
		})
	}
	newContainerID, err := r.app.TerminalService.RecreateContainer(c.Request.Context(), execReq)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success", "container_id": newContainerID})
}

func (r *Router) handleContainerStats(c *gin.Context) {
	id := c.Query("id")
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "container id is required"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()

	containerInfo, err := r.app.DockerRepo.ContainerInspect(ctx, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	configuredMemoryLimit := containerInfo.HostConfig.Memory
	// stream=false 返回当前+上一帧(precpu_stats)快照，一次调用即可算 CPU 差值；
	// stream=true 需等 daemon 推两帧，每次调用要 ~1-2s，容器多时会把页面拖死
	statsResp, err := r.app.DockerRepo.ContainerStats(ctx, id, false)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer statsResp.Body.Close()

	var stats types.StatsJSON
	if err := json.NewDecoder(statsResp.Body).Decode(&stats); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	cpuPercent := 0.0
	cpuDelta := float64(stats.CPUStats.CPUUsage.TotalUsage - stats.PreCPUStats.CPUUsage.TotalUsage)
	systemDelta := float64(stats.CPUStats.SystemUsage - stats.PreCPUStats.SystemUsage)
	onlineCPUs := stats.CPUStats.OnlineCPUs
	if onlineCPUs == 0 {
		onlineCPUs = uint32(len(stats.CPUStats.CPUUsage.PercpuUsage))
	}
	if onlineCPUs == 0 {
		onlineCPUs = 1
	}
	if systemDelta > 0 && cpuDelta > 0 {
		cpuPercent = (cpuDelta / systemDelta) * float64(onlineCPUs) * 100.0
	}

	memoryLimit := int64(stats.MemoryStats.Limit)
	hasMemoryLimit := configuredMemoryLimit > 0
	if hasMemoryLimit {
		memoryLimit = configuredMemoryLimit
	}

	memoryUsage := int64(stats.MemoryStats.Usage)
	if stats.MemoryStats.Stats != nil {
		if cache, ok := stats.MemoryStats.Stats["cache"]; ok {
			memoryUsage -= int64(cache)
		} else if totalInactiveFile, ok := stats.MemoryStats.Stats["total_inactive_file"]; ok {
			memoryUsage -= int64(totalInactiveFile)
		} else if inactiveFile, ok := stats.MemoryStats.Stats["inactive_file"]; ok {
			memoryUsage -= int64(inactiveFile)
		}
	}
	if memoryUsage < 0 {
		memoryUsage = int64(stats.MemoryStats.Usage)
	}

	memoryPercent := 0.0
	if memoryLimit > 0 {
		memoryPercent = float64(memoryUsage) / float64(memoryLimit) * 100.0
	}

	var networkRx, networkTx int64
	for _, netStats := range stats.Networks {
		networkRx += int64(netStats.RxBytes)
		networkTx += int64(netStats.TxBytes)
	}

	var blockRead, blockWrite int64
	for _, bioEntry := range stats.BlkioStats.IoServiceBytesRecursive {
		switch bioEntry.Op {
		case "read", "Read":
			blockRead += int64(bioEntry.Value)
		case "write", "Write":
			blockWrite += int64(bioEntry.Value)
		}
	}

	c.JSON(http.StatusOK, model.ContainerStats{
		CPUPercent:     cpuPercent,
		CPUCores:       int(onlineCPUs),
		MemoryUsage:    memoryUsage,
		MemoryLimit:    memoryLimit,
		MemoryPercent:  memoryPercent,
		HasMemoryLimit: hasMemoryLimit,
		NetworkRx:      networkRx,
		NetworkTx:      networkTx,
		BlockRead:      blockRead,
		BlockWrite:     blockWrite,
		PIDs:           stats.PidsStats.Current,
	})
}

func (r *Router) handleContainerFilesList(c *gin.Context) {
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

func (r *Router) handleContainerFileMkdir(c *gin.Context) {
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

func (r *Router) handleContainerFileDelete(c *gin.Context) {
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

func (r *Router) handleContainerFileUpload(c *gin.Context) {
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

func (r *Router) handleContainerFileDownload(c *gin.Context) {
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

func (r *Router) handleContainerFileRead(c *gin.Context) {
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

func (r *Router) handleContainerFileWrite(c *gin.Context) {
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

// === Image Handlers ===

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

// === Network Handlers ===

func (r *Router) handleNetworksList(c *gin.Context) {
	networks, err := r.app.NetworkService.ListNetworks(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, networks)
}

func (r *Router) handleNetworksCreate(c *gin.Context) {
	var reqBody struct {
		Name     string `json:"name"`
		Driver   string `json:"driver"`
		Subnet   string `json:"subnet"`
		Gateway  string `json:"gateway"`
		Internal bool   `json:"internal"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	if reqBody.Name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "网络名称不能为空"})
		return
	}
	if reqBody.Driver == "" {
		reqBody.Driver = "bridge"
	}

	ipamConfig := []network.IPAMConfig{}
	if reqBody.Subnet != "" {
		cfg := network.IPAMConfig{Subnet: reqBody.Subnet}
		if reqBody.Gateway != "" {
			cfg.Gateway = reqBody.Gateway
		}
		ipamConfig = append(ipamConfig, cfg)
	}

	opts := types.NetworkCreate{Driver: reqBody.Driver, Internal: reqBody.Internal}
	if len(ipamConfig) > 0 {
		opts.IPAM = &network.IPAM{Config: ipamConfig}
	}

	_, err := r.app.DockerRepo.NetworkCreate(c.Request.Context(), reqBody.Name, opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleNetworksRemove(c *gin.Context) {
	var reqBody struct {
		ID string `json:"id"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	err := r.app.NetworkService.RemoveNetwork(c.Request.Context(), reqBody.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleNetworksInspect(c *gin.Context) {
	id := c.Query("id")
	net, err := r.app.NetworkService.InspectNetwork(c.Request.Context(), id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, net)
}

func (r *Router) handleNetworksConnect(c *gin.Context) {
	var reqBody struct {
		NetworkID   string `json:"network_id"`
		ContainerID string `json:"container_id"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	err := r.app.NetworkService.ConnectNetwork(c.Request.Context(), reqBody.NetworkID, reqBody.ContainerID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleNetworksDisconnect(c *gin.Context) {
	var reqBody struct {
		NetworkID   string `json:"network_id"`
		ContainerID string `json:"container_id"`
		Force       bool   `json:"force"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	err := r.app.NetworkService.DisconnectNetwork(c.Request.Context(), reqBody.NetworkID, reqBody.ContainerID, reqBody.Force)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

// === Volume Handlers ===

func (r *Router) handleVolumesList(c *gin.Context) {
	volumes, err := r.app.VolumeService.ListVolumes(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, volumes)
}

func (r *Router) handleVolumesCreate(c *gin.Context) {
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

func (r *Router) handleVolumesRemove(c *gin.Context) {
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

func (r *Router) handleVolumesPrune(c *gin.Context) {
	result, err := r.app.VolumeService.PruneVolumes(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, result)
}

// === Compose Handlers ===

func (r *Router) handleComposeList(c *gin.Context) {
	projects, err := r.app.ComposeService.ListProjectsWithContext(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, projects)
}

func (r *Router) handleComposeCreate(c *gin.Context) {
	var reqBody struct {
		Name    string `json:"name"`
		Content string `json:"content"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	if err := repository.ValidateComposeProjectName(reqBody.Name); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	err := r.app.ComposeService.CreateProject(reqBody.Name, reqBody.Content)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleComposeFile(c *gin.Context) {
	name := c.Query("project")
	if c.Request.Method == http.MethodGet {
		if err := repository.ValidateComposeProjectName(name); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		content, err := r.app.ComposeService.GetProjectFile(name)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.String(http.StatusOK, content)
	} else if c.Request.Method == http.MethodPost {
		var reqBody struct {
			Project string `json:"project"`
			Content string `json:"content"`
		}
		if err := c.ShouldBindJSON(&reqBody); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
			return
		}
		targetProject := name
		if strings.TrimSpace(targetProject) == "" {
			targetProject = strings.TrimSpace(reqBody.Project)
		}
		if err := repository.ValidateComposeProjectName(targetProject); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		err := r.app.ComposeService.SaveProjectFile(targetProject, reqBody.Content)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "success"})
	}
}

func (r *Router) handleComposeSaveFile(c *gin.Context) {
	r.handleComposeFile(c)
}

func (r *Router) handleComposeAction(c *gin.Context) {
	var reqBody struct {
		Project string `json:"project"`
		Action  string `json:"action"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	// 必须在写 SSE 响应头之前校验项目名：一旦进入流式响应就无法再改状态码，
	// 非法名称应得到普通的 400 JSON 而非 SSE 流里的错误事件。
	if err := repository.ValidateComposeProjectName(reqBody.Project); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "streaming not supported"})
		return
	}

	writer := &sseLogWriter{w: c.Writer, flusher: flusher}
	err := r.app.ComposeService.ExecuteAction(c.Request.Context(), reqBody.Project, reqBody.Action, writer)
	writer.flushPending()
	if err != nil {
		fmt.Fprintf(c.Writer, "event: error\n")
		fmt.Fprintf(c.Writer, "data: %s\n\n", err.Error())
		fmt.Fprintf(c.Writer, "event: done\n")
		fmt.Fprintf(c.Writer, "data: failed\n\n")
		flusher.Flush()
		return
	}
	fmt.Fprintf(c.Writer, "event: done\n")
	fmt.Fprintf(c.Writer, "data: success\n\n")
	flusher.Flush()
}

// sseWriteJSON 以正确的 JSON 编码写一条 SSE data 行并 flush，
// 避免手工拼接转义不全（反斜杠、控制字符、换行都会破坏 JSON/SSE 格式）。
func sseWriteJSON(w io.Writer, flusher http.Flusher, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	fmt.Fprintf(w, "data: %s\n\n", data)
	flusher.Flush()
}

// sseLogWriter 按行把命令输出转发为 SSE "log" 事件并立即 flush，
// 让前端在执行过程中就能看到实时输出，而不是等命令结束。
type sseLogWriter struct {
	w       io.Writer
	flusher http.Flusher
	mu      sync.Mutex
	pending bytes.Buffer
}

func (s *sseLogWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending.Write(p)
	for {
		data := s.pending.Bytes()
		idx := bytes.IndexByte(data, '\n')
		if idx < 0 {
			break
		}
		line := strings.TrimSpace(string(data[:idx]))
		s.pending.Next(idx + 1)
		if line != "" {
			s.emit(line)
		}
	}
	return len(p), nil
}

func (s *sseLogWriter) emit(line string) {
	fmt.Fprintf(s.w, "event: log\n")
	fmt.Fprintf(s.w, "data: %s\n\n", line)
	s.flusher.Flush()
}

func (s *sseLogWriter) flushPending() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if line := strings.TrimSpace(s.pending.String()); line != "" {
		s.emit(line)
	}
	s.pending.Reset()
}

func (r *Router) handleComposeDelete(c *gin.Context) {
	var reqBody struct {
		Project string `json:"project"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	if err := repository.ValidateComposeProjectName(reqBody.Project); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	err := r.app.ComposeService.DeleteProject(reqBody.Project)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleComposeStatus(c *gin.Context) {
	name := c.Query("project")
	if err := repository.ValidateComposeProjectName(name); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	status, err := r.app.ComposeService.FetchProjectStatusWithContext(c.Request.Context(), name)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, status)
}

// === Registry Handlers ===

func (r *Router) handleRegistriesList(c *gin.Context) {
	registries, err := r.app.RegistryService.ListRegistries()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, registries)
}

func (r *Router) handleRegistriesCreate(c *gin.Context) {
	var reqBody struct {
		Name        string `json:"name"`
		URL         string `json:"url"`
		Username    string `json:"username"`
		Password    string `json:"password"`
		PreviousURL string `json:"previous_url"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	err := r.app.RegistryService.SaveRegistry(&repository.RegistryRecord{
		Name:     reqBody.Name,
		URL:      reqBody.URL,
		Username: reqBody.Username,
		Password: reqBody.Password,
	}, reqBody.PreviousURL)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleRegistriesRemove(c *gin.Context) {
	var reqBody struct {
		URL string `json:"url"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	err := r.app.RegistryService.DeleteRegistry(reqBody.URL)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleRegistriesTest(c *gin.Context) {
	var reqBody struct {
		URL      string `json:"url"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	success, msg := r.app.RegistryService.TestRegistry(reqBody.URL, reqBody.Username, reqBody.Password)
	c.JSON(http.StatusOK, gin.H{"success": success, "message": msg})
}

// === Docker Config Handlers ===

func (r *Router) handleDockerInfo(c *gin.Context) {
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

func (r *Router) handleDockerConfigGet(c *gin.Context) {
	dc, err := service.LoadDaemonConfig()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, dc.ToPublicConfig())
}

func (r *Router) handleDockerConfigUpdate(c *gin.Context) {
	var cfg model.DockerConfig
	if err := c.ShouldBindJSON(&cfg); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	dc := service.FromPublicConfig(&cfg)
	err := service.SaveDaemonConfig(dc)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success", "message": "配置已保存，需要重启 Docker 服务生效"})
}

func (r *Router) handleDockerRestart(c *gin.Context) {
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

// === Agent Handlers ===

func (r *Router) handleAgentChat(c *gin.Context) {
	var reqBody model.AgentChatRequest
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	// 前置校验智能体开关与配置：未启用/配置不完整时直接返回明确 JSON 错误，
	// 不污染聊天历史，也不先写入 text/event-stream 头导致前端误判。
	cfg := r.app.AgentService.GetConfig()
	if !cfg.Enabled {
		c.JSON(http.StatusBadRequest, gin.H{"error": "agent is disabled"})
		return
	}
	if strings.TrimSpace(cfg.APIURL) == "" || strings.TrimSpace(cfg.APIKey) == "" || strings.TrimSpace(cfg.Model) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "agent config is incomplete"})
		return
	}

	// Save user message
	_ = r.app.AgentService.SaveChatMessage("user", reqBody.Message)

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "streaming not supported"})
		return
	}

	var assistantReply strings.Builder
	sendEvent := func(evt service.ChatEvent) error {
		if evt.Type == "chunk" {
			assistantReply.WriteString(evt.Text)
		}
		data, err := json.Marshal(evt)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(c.Writer, "data: %s\n\n", data); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}

	if err := r.app.AgentService.StreamChat(c.Request.Context(), reqBody, sendEvent, true); err != nil {
		if assistantReply.Len() == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		_ = sendEvent(service.ChatEvent{Type: "chunk", Text: fmt.Sprintf("\n\n**错误**: %s", err.Error())})
		return
	}

	if strings.TrimSpace(assistantReply.String()) != "" {
		_ = r.app.AgentService.SaveChatMessage("assistant", assistantReply.String())
	}
}

// handleAgentConfirm 处理面板用户对危险操作的确认/拒绝。
// 操作在执行流中被挂起，此端点负责解除阻塞。
func (r *Router) handleAgentConfirm(c *gin.Context) {
	var reqBody struct {
		ID      string `json:"id"`
		Approve bool   `json:"approve"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil || strings.TrimSpace(reqBody.ID) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	if !r.app.AgentService.ResolveConfirm(reqBody.ID, reqBody.Approve) {
		c.JSON(http.StatusNotFound, gin.H{"error": "确认请求不存在或已过期"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleAgentHistory(c *gin.Context) {
	switch c.Request.Method {
	case http.MethodGet:
		history, err := r.app.AgentService.GetChatHistory(100)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, history)
	case http.MethodPost:
		var reqBody struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		}
		if err := c.ShouldBindJSON(&reqBody); err != nil || strings.TrimSpace(reqBody.Role) == "" || strings.TrimSpace(reqBody.Content) == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
			return
		}
		if err := r.app.AgentService.SaveChatMessage(reqBody.Role, reqBody.Content); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "success"})
	case http.MethodDelete:
		if err := r.app.AgentService.ClearChatHistory(); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "success"})
	default:
		c.JSON(http.StatusMethodNotAllowed, gin.H{"error": "method not allowed"})
	}
}

func (r *Router) handleNotifySettings(c *gin.Context) {
	if r.app.NotifyService == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "通知服务不可用"})
		return
	}
	if c.Request.Method == http.MethodGet {
		c.JSON(http.StatusOK, r.app.NotifyService.Settings())
		return
	}
	var req service.NotifyConfig
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	saved, err := r.app.NotifyService.Save(req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, saved)
}

func (r *Router) handleNotifyTest(c *gin.Context) {
	if r.app.NotifyService == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "通知服务不可用"})
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	if err := r.app.NotifyService.Test(c.Request.Context(), req.Token); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleNotifyHistory(c *gin.Context) {
	if r.app.NotifyService == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "通知服务不可用"})
		return
	}
	limit := 50
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	records, err := r.app.NotifyService.History(limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, records)
}

func (r *Router) handleNotifyHistoryClear(c *gin.Context) {
	if r.app.NotifyService == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "通知服务不可用"})
		return
	}
	if err := r.app.NotifyService.ClearHistory(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleNodeEvent(c *gin.Context) {
	var ev service.ContainerAlertEvent
	if err := c.ShouldBindJSON(&ev); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	authNodeID := c.GetString("node_id")
	if authNodeID != "" {
		if ev.NodeID != "" && ev.NodeID != authNodeID {
			c.JSON(http.StatusForbidden, gin.H{"error": "节点认证身份与事件节点 ID 不一致"})
			return
		}
		ev.NodeID = authNodeID
	}
	if ev.NodeID == r.app.NodeService.LocalNodeID() || strings.EqualFold(ev.NodeID, "master") {
		c.JSON(http.StatusForbidden, gin.H{"error": "不允许伪造主节点容器事件"})
		return
	}
	if r.app.NodeService != nil {
		if node, ok := r.app.NodeService.GetNode(ev.NodeID); ok && node != nil && node.Name != "" {
			ev.NodeName = node.Name
		}
	}
	if r.app.NotifyService != nil {
		r.app.NotifyService.HandleEvent(c.Request.Context(), ev)
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleAgentConfig(c *gin.Context) {
	if c.Request.Method == http.MethodGet {
		cfg := r.app.AgentService.MaskedConfig()
		c.JSON(http.StatusOK, cfg)
	} else if c.Request.Method == http.MethodPost {
		var reqBody service.AgentConfig
		if err := c.ShouldBindJSON(&reqBody); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
			return
		}
		err := r.app.AgentService.SaveConfig(reqBody)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "success"})
	} else {
		c.JSON(http.StatusMethodNotAllowed, gin.H{"error": "method not allowed"})
	}
}

func (r *Router) handleAgentModels(c *gin.Context) {
	var req struct {
		APIURL    string `json:"api_url"`
		APIFormat string `json:"api_format"`
		APIKey    string `json:"api_key"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	models, err := r.app.AgentService.ListModels(c.Request.Context(), req.APIURL, req.APIFormat, req.APIKey)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"models": models})
}

func (r *Router) handleAgentTest(c *gin.Context) {
	var req service.AgentConfig
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	reply, err := r.app.AgentService.TestConnection(c.Request.Context(), req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"reply": reply})
}

// === System Stats Handler ===

func (r *Router) handleSystemStats(c *gin.Context) {
	cpu, _ := tool.GetCPUUsage()
	mem, _ := tool.GetMemoryUsage()
	disk, _ := tool.GetDiskUsage()
	c.JSON(http.StatusOK, model.SystemStats{
		CPU:         cpu,
		Memory:      mem.Usage,
		MemoryUsed:  mem.Used,
		MemoryTotal: mem.Total,
		Disk:        disk.Usage,
		DiskUsed:    disk.Used,
		DiskTotal:   disk.Total,
		Time:        time.Now().Format("2006-01-02 15:04:05"),
	})
}

// === Node Handlers ===

func (r *Router) handleNodesList(c *gin.Context) {
	nodes := r.app.NodeService.GetAllNodes()
	c.JSON(http.StatusOK, nodes)
}

// handleNodeDelete DELETE /api/nodes?id=
// 从节点列表移除一个节点。在线 Worker 被删除后会在下一次心跳时自动重新注册。
func (r *Router) handleNodeDelete(c *gin.Context) {
	id := c.Query("id")
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "id 不能为空"})
		return
	}
	node, ok := r.app.NodeService.GetNode(id)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
		return
	}
	if node.Mode == model.ModeMaster {
		c.JSON(http.StatusBadRequest, gin.H{"error": "不能删除主节点"})
		return
	}
	r.app.NodeService.RemoveNode(id)
	c.JSON(http.StatusOK, gin.H{"message": "已删除"})
}

func (r *Router) handleNodeRegister(c *gin.Context) {
	var node model.NodeInfo
	if err := c.ShouldBindJSON(&node); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	// 注册端点仅凭 NODE_SECRET 认证，必须校验自报字段：
	// 地址决定代理转发目标，ID 进入后续所有节点操作。
	if err := service.ValidateNodeID(node.ID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := service.ValidateNodeAddress(node.Address); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// 校验已认证的 X-Node-ID 与请求体节点 ID 一致，并禁止覆盖主节点自身条目。
	if authNodeID := c.GetString("node_id"); authNodeID != "" && node.ID != authNodeID {
		c.JSON(http.StatusForbidden, gin.H{"error": "节点认证身份与注册节点 ID 不一致"})
		return
	}
	if node.ID == r.app.NodeService.LocalNodeID() || strings.EqualFold(node.ID, "master") {
		c.JSON(http.StatusForbidden, gin.H{"error": "不允许注册为主节点 ID"})
		return
	}
	// 注册通道只用于 Worker 加入集群，不允许自称 Master 混淆拓扑。
	node.Mode = model.ModeWorker
	r.app.NodeService.RegisterNode(&node)
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleNodeHeartbeat(c *gin.Context) {
	var reqBody struct {
		NodeID     string  `json:"node_id"`
		CPU        float64 `json:"cpu"`
		Memory     float64 `json:"memory"`
		Disk       float64 `json:"disk"`
		Containers int     `json:"containers"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	if authNodeID := c.GetString("node_id"); authNodeID != "" && reqBody.NodeID != authNodeID {
		c.JSON(http.StatusForbidden, gin.H{"error": "节点认证身份与心跳节点 ID 不一致"})
		return
	}
	if reqBody.NodeID == r.app.NodeService.LocalNodeID() || strings.EqualFold(reqBody.NodeID, "master") {
		c.JSON(http.StatusForbidden, gin.H{"error": "不允许伪造主节点心跳"})
		return
	}
	if !r.app.NodeService.UpdateHeartbeat(reqBody.NodeID, model.SystemStats{
		CPU:    reqBody.CPU,
		Memory: reqBody.Memory,
		Disk:   reqBody.Disk,
	}, reqBody.Containers) {
		c.JSON(http.StatusNotFound, gin.H{"error": "节点未注册，请重新注册"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

// === Scheduler Handlers ===

func (r *Router) handleContainerSchedule(c *gin.Context) {
	var reqBody model.ScheduleRequest
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	resp, err := r.app.Scheduler.ScheduleContainer(c.Request.Context(), &reqBody)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (r *Router) handleAllContainers(c *gin.Context) {
	containers, err := r.app.ContainerService.ListContainers(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, containers)
}

// === WebSocket Terminal Handler (Gin + gorilla/websocket) ===

var ginWsUpgrader = ws.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin: func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		host := r.Host
		// Allow same-origin and Vite dev proxy (localhost:3000 -> backend)
		if origin == "" {
			return true
		}
		// Production: exact host match
		if origin == "http://"+host || origin == "https://"+host {
			return true
		}
		// Dev proxy: Vite on :3000 proxies to backend
		if origin == "http://localhost:3000" && strings.HasPrefix(host, "localhost:") {
			return true
		}
		return false
	},
}

func (r *Router) handleContainerTerminalWS(c *gin.Context) {
	containerID := c.Query("id")
	if containerID == "" {
		c.String(http.StatusBadRequest, "容器ID不能为空")
		return
	}

	// Validate token：浏览器 WS 握手自动携带同源 Cookie，
	// 同时兼容旧的 ?token= 方式；前置 auth 中间件已校验时这里为纵深防御。
	// Master 代理到 Worker 的终端请求没有用户凭证，由中间件以节点身份认证通过。
	if c.GetString("node_id") == "" {
		token := middleware.TokenFromRequest(c.Request)
		if token == "" || !middleware.ValidateToken(token, r.app.JWTSecret) {
			c.String(http.StatusUnauthorized, "未授权")
			return
		}
	}

	conn, err := ginWsUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()
	shell := r.detectShell(ctx, containerID)

	execID, err := r.app.DockerRepo.ContainerExecCreate(ctx, containerID, types.ExecConfig{
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		Tty:          true,
		Cmd:          []string{shell},
	})
	if err != nil {
		conn.WriteMessage(ws.TextMessage, []byte("\r\nError: "+err.Error()+"\r\n"))
		return
	}

	hijackedResp, err := r.app.DockerRepo.ContainerExecAttach(ctx, execID.ID, types.ExecStartCheck{Tty: true})
	if err != nil {
		conn.WriteMessage(ws.TextMessage, []byte("\r\nError: "+err.Error()+"\r\n"))
		return
	}

	var (
		closeOnce sync.Once
		wsWriteMu sync.Mutex
		wg        sync.WaitGroup
	)
	// 任一方向出错/断开时双向关闭连接，确保两个协程都能立刻退出，杜绝 goroutine 与 FD 泄漏
	cleanup := func() {
		closeOnce.Do(func() {
			cancel()
			hijackedResp.Close()
			_ = conn.Close()
		})
	}
	defer cleanup()

	wg.Add(2)
	go func() {
		defer wg.Done()
		defer cleanup()
		buf := make([]byte, 4096)
		for {
			n, err := hijackedResp.Reader.Read(buf)
			if err != nil {
				if err != io.EOF && ctx.Err() == nil {
					log.Printf("[Terminal] Read error: %v", err)
				}
				return
			}
			if n > 0 {
				wsWriteMu.Lock()
				writeErr := conn.WriteMessage(ws.BinaryMessage, buf[:n])
				wsWriteMu.Unlock()
				if writeErr != nil {
					return
				}
			}
		}
	}()

	go func() {
		defer wg.Done()
		defer cleanup()
		for {
			mt, message, err := conn.ReadMessage()
			if err != nil {
				if ctx.Err() == nil && ws.IsUnexpectedCloseError(err, ws.CloseGoingAway, ws.CloseAbnormalClosure, ws.CloseNoStatusReceived) {
					log.Printf("[Terminal] Read error: %v", err)
				}
				return
			}
			if mt == ws.TextMessage && len(message) > 0 && message[0] == '{' {
				var resize struct {
					Type string `json:"type"`
					Cols int    `json:"cols"`
					Rows int    `json:"rows"`
				}
				if json.Unmarshal(message, &resize) == nil && resize.Type == "resize" {
					r.app.DockerRepo.ContainerExecResize(ctx, execID.ID, container.ResizeOptions{
						Height: uint(resize.Rows),
						Width:  uint(resize.Cols),
					})
					continue
				}
			}
			if _, err := hijackedResp.Conn.Write(message); err != nil {
				return
			}
		}
	}()

	wg.Wait()
}

func (r *Router) detectShell(ctx context.Context, containerID string) string {
	detectCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	shells := []string{"/bin/sh", "/bin/bash", "/bin/ash", "sh"}
	for _, shell := range shells {
		execID, err := r.app.DockerRepo.ContainerExecCreate(detectCtx, containerID, types.ExecConfig{
			AttachStdout: true,
			AttachStderr: true,
			Cmd:          []string{shell, "-c", "exit 0"},
		})
		if err != nil {
			continue
		}
		resp, err := r.app.DockerRepo.ContainerExecAttach(detectCtx, execID.ID, types.ExecStartCheck{})
		if err != nil {
			continue
		}
		// 先排空输出确保 exec 进程正常退出，再关闭连接并检查退出码
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Reader, 4096))
		resp.Close()
		inspectResp, err := r.app.DockerRepo.ContainerExecInspect(detectCtx, execID.ID)
		if err == nil && inspectResp.ExitCode == 0 {
			return shell
		}
	}
	return "/bin/sh"
}
