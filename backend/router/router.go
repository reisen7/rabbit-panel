package router

import (
	"rabbit-panel/config"
	"rabbit-panel/middleware"
	"rabbit-panel/router/agent"
	"rabbit-panel/router/audit"
	"rabbit-panel/router/auth"
	"rabbit-panel/router/compose"
	"rabbit-panel/router/container"
	"rabbit-panel/router/docker"
	"rabbit-panel/router/image"
	"rabbit-panel/router/node"
	"rabbit-panel/router/notify"
	"rabbit-panel/router/schedule"
	"rabbit-panel/router/ssh"
	"rabbit-panel/router/system"
	"rabbit-panel/router/update"
	"rabbit-panel/router/wechat"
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
		engine.Use(node.Proxy(app))
	}
	auth.RegisterPublic(engine, app)
	system.RegisterPublic(engine, app)

	userAuth := middleware.AuthMiddleware(app.JWTSecret, "/api/auth/login", "/api/health")
	resourceAuth := userAuth
	if app.Mode == "worker" {
		resourceAuth = middleware.AuthOrNodeMiddleware(app.JWTSecret, app.NodeSecret, "/api/auth/login", "/api/health")
	}

	// 两个资源组平级，避免重复鉴权消耗同一个节点请求的单次 nonce。
	api := engine.Group("/api", resourceAuth)
	container.RegisterRead(api, app)
	image.RegisterRead(api, app)
	system.RegisterRead(api, app)

	apiOps := engine.Group("/api", resourceAuth, audit.Recorder(app))
	container.RegisterOperations(apiOps, app)
	image.RegisterOperations(apiOps, app)
	docker.RegisterResources(apiOps, app)
	compose.Register(apiOps, app.ComposeService)
	schedule.Register(apiOps, app.Schedules)
	docker.RegisterRegistries(apiOps, app)

	// 面板设置和凭证在所有部署模式下都只允许用户访问。
	apiAuth := engine.Group("/api", userAuth, audit.Recorder(app))
	docker.RegisterDaemon(apiAuth, app)
	auth.RegisterAccount(apiAuth, app)
	audit.Register(apiAuth, app)
	ssh.Register(apiAuth, app)
	image.RegisterFavorites(apiAuth, app)
	agent.Register(apiAuth, app.AgentService)
	notify.Register(apiAuth, app.NotifyService)
	wechat.Register(apiAuth, app.WeChatService)
	update.Register(apiAuth, app.UpdateService)

	if app.Mode == "master" {
		node.RegisterManagement(apiAuth, app)
		nodeGroup := engine.Group("/api", middleware.NodeAuthMiddleware(app.NodeSecret))
		node.RegisterWorkerAPI(nodeGroup, app)
	}
	system.RegisterFallback(engine, app)
}
