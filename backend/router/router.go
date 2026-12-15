package router

import (
	"time"

	"rabbit-panel/config"
	"rabbit-panel/middleware"
)

// Router Gin 路由注册器
type Router struct {
	app *config.App
}

// NewRouter 创建路由注册器
func NewRouter(app *config.App) *Router {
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
		apiOps.POST("/containers/config", r.handleContainerConfig)
		apiOps.POST("/containers/update", r.handleContainerUpdate)
		apiOps.POST("/containers/rename", r.handleContainerRename)
		apiOps.POST("/containers/recreate", r.handleContainerRecreate)
		apiOps.POST("/containers/files/mkdir", r.handleContainerFileMkdir)
		apiOps.POST("/containers/files/delete", r.handleContainerFileDelete)
		apiOps.POST("/containers/files/upload", r.handleContainerFileUpload)
		apiOps.POST("/containers/files/write", r.handleContainerFileWrite)
		apiOps.GET("/containers/terminal", r.handleContainerTerminalWS)

		// Image routes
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

	engine.NoRoute(r.handleNoRoute)
}
