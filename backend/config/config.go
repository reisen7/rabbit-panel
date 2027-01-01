package config

import (
	"context"
	"embed"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/client"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config/bootstrap"
	"rabbit-panel/config/dockerhost"
	"rabbit-panel/config/https"
	"rabbit-panel/exec"
	"rabbit-panel/middleware"
	nodemodel "rabbit-panel/model/node"
	cacherepo "rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
	filerepo "rabbit-panel/repository/file"
	"rabbit-panel/repository/sqlite"
	"rabbit-panel/service"
	"rabbit-panel/service/agent"
	authsvc "rabbit-panel/service/auth"
	"rabbit-panel/service/compose"
	"rabbit-panel/service/container"
	"rabbit-panel/service/docker"
	"rabbit-panel/service/node"
	"rabbit-panel/service/notify"
	"rabbit-panel/service/schedule"
	"rabbit-panel/service/ssh"
	systemsvc "rabbit-panel/service/system"
	"rabbit-panel/service/update"
	"rabbit-panel/service/wechat"
)

// App 应用全局结构体，所有服务通过依赖注入
type App struct {
	// Infrastructure
	Docker *client.Client

	// Configuration
	Mode     string
	Port     string
	Host     string
	HTTPPort string // TLS 启用时可选：HTTP → HTTPS 跳转端口
	// RedirectPort 是跳转目标使用的对外 HTTPS 端口（容器映射端口与内部不一致时设置 TLS_REDIRECT_PORT）
	RedirectPort string
	JWTSecret    []byte
	NodeSecret   string
	NodeID       string
	ServerIP     string
	BuildInfo    update.BuildInfo
	StaticFS     embed.FS
	TLS          https.TLSConfig

	// Repositories
	DockerRepo  dockerrepo.Repository
	SQLiteRepo  *sqlite.Store
	AuditRepo   sqlite.IAuditLogRepository
	MetricsRepo sqlite.ISystemMetricsRepository
	FileRepo    filerepo.Repository
	CacheRepo   cacherepo.Repository

	// Services
	ContainerService    *container.Service
	ImageService        *docker.ImageService
	NetworkService      *docker.NetworkService
	VolumeService       *docker.VolumeService
	ComposeService      *compose.Service
	RegistryService     *docker.RegistryService
	DockerConfigService *docker.DockerConfigService
	AgentService        *agent.Service
	TOTPService         *authsvc.TOTPService
	WeChatService       *wechat.Service
	NotifyService       *notify.Service
	EventWatcher        *notify.ContainerEventWatcher
	NodeService         *node.Service
	Scheduler           *node.Scheduler
	Schedules           *schedule.Service
	UpdateService       *update.Service
	SshService          *ssh.Service
	MetricsService      *systemsvc.MetricsService

	// Terminal service
	TerminalService *exec.TerminalService

	// Gin router
	Engine *gin.Engine

	// Lifecycle
	rootCtx     context.Context
	rootCancel  context.CancelFunc
	closeOnce   sync.Once
	nodeWatcher sync.WaitGroup
}

// NewApp 创建并初始化 App 实例
func NewApp(buildInfo update.BuildInfo) (*App, error) {
	// 最先加载 ./data/secrets.env，
	// 使后续所有 getEnv 读取天然获得「真实环境变量 > env 文件 > 程序默认」的优先级。
	bootstrap.LoadEnvFile()
	// 默认 HTTP。需要 HTTPS 时设置 TLS_ENABLED=true；未提供证书且 TLS_SELF_SIGNED=true 时自动生成自签证书。
	tlsConf := https.TLSConfig{
		Enabled:    getBoolEnv("TLS_ENABLED", false),
		CertFile:   getEnv("TLS_CERT_FILE", https.DefaultCertFile),
		KeyFile:    getEnv("TLS_KEY_FILE", https.DefaultKeyFile),
		SelfSigned: getBoolEnv("TLS_SELF_SIGNED", true),
		Hosts:      splitEnvList(getEnv("TLS_HOSTS", "")),
	}
	if err := tlsConf.Prepare(); err != nil {
		return nil, err
	}

	mode := getEnv("MODE", "master")
	// Worker 必须与 Master 使用相同密钥，不允许自动生成
	allowGenerate := mode != "worker"
	jwtSecret, err := bootstrap.ResolveSecret("JWT_SECRET", os.Getenv("JWT_SECRET"), allowGenerate)
	if err != nil {
		return nil, err
	}
	nodeSecret, err := bootstrap.ResolveSecret("NODE_SECRET", os.Getenv("NODE_SECRET"), allowGenerate)
	if err != nil {
		return nil, err
	}

	rootCtx, rootCancel := context.WithCancel(context.Background())
	app := &App{
		Mode:       mode,
		Port:       getEnv("PORT", "3958"),
		Host:       getEnv("HOST", "0.0.0.0"),
		HTTPPort:   getEnv("HTTP_PORT", ""),
		JWTSecret:  []byte(jwtSecret),
		NodeSecret: nodeSecret,
		BuildInfo:  buildInfo,
		TLS:        tlsConf,
		rootCtx:    rootCtx,
		rootCancel: rootCancel,
	}
	app.RedirectPort = getEnv("TLS_REDIRECT_PORT", app.Port)

	// Get hostname for node ID
	hostname, _ := os.Hostname()
	app.NodeID = hostname + ":" + app.Port

	// Initialize Docker client.
	// DOCKER_HOST 优先。未设置时沿用 Docker CLI 当前 context，
	// 这样在 Windows 上会连到 dockerDesktopLinuxEngine，而不是需要管理员权限的 docker_engine。
	dockerOpts := []client.Opt{client.WithAPIVersionNegotiation()}
	if host := dockerhost.FromContext(); host != "" {
		log.Printf("Docker host: %s (docker context)", host)
		dockerOpts = append(dockerOpts, client.WithHost(host))
	} else {
		dockerOpts = append(dockerOpts, client.FromEnv)
	}
	cli, err := client.NewClientWithOpts(dockerOpts...)
	if err != nil {
		return nil, err
	}
	app.Docker = cli
	app.DockerRepo = dockerrepo.New(cli)

	// Initialize SQLite
	sqliteRepo, err := sqlite.New("./data/auth.db")
	if err != nil {
		return nil, err
	}
	app.SQLiteRepo = sqliteRepo
	app.AuditRepo = sqliteRepo
	app.TOTPService, err = authsvc.NewTOTPService(sqliteRepo, "./data", time.Now)
	if err != nil {
		_ = sqliteRepo.Close()
		_ = cli.Close()
		rootCancel()
		return nil, err
	}

	// 首次启动引导：创建初始管理员（随机密码，日志可见 + secrets.env 备份）。
	// Worker 只暴露节点内部 API，面板登录在 Master 上，不建本地用户，
	// 避免 worker 日志里出现一条永远用不到的初始密码 banner。
	if mode != "worker" {
		if err := bootstrap.EnsureInitialAdmin(sqliteRepo, "./data"); err != nil {
			return nil, err
		}
	}

	// SSH 服务（凭证加密存储 + 用户名/密码终端）
	sshService, err := ssh.New(sqliteRepo, "./data")
	if err != nil {
		return nil, err
	}
	app.SshService = sshService

	// Initialize other repositories
	app.FileRepo = filerepo.New()
	app.CacheRepo = cacherepo.New()

	// Initialize services
	app.initServices()

	// Create Gin engine
	gin.SetMode(gin.ReleaseMode)
	app.Engine = gin.New()
	// 默认不信任任何代理头（X-Forwarded-For），ClientIP 一律取真实对端，
	// 防止攻击者伪造头部绕过登录限流；部署在反向代理后时通过 TRUSTED_PROXIES 配置。
	// gin 默认信任所有代理（0.0.0.0/0），等同于不设防。
	if proxies := strings.TrimSpace(os.Getenv("TRUSTED_PROXIES")); proxies != "" {
		_ = app.Engine.SetTrustedProxies(strings.Split(proxies, ","))
	} else {
		_ = app.Engine.SetTrustedProxies(nil)
	}
	app.Engine.Use(gin.Recovery())
	app.Engine.Use(middleware.LoggingMiddleware())

	return app, nil
}

// initServices 初始化所有服务
func (app *App) initServices() {
	// Ensure compose directory exists
	app.FileRepo.EnsureComposeDir()

	// Node service (must be initialized first for Master mode)
	app.NodeService = node.New(app.DockerRepo, app.CacheRepo, app.Mode, app.NodeSecret, app.NodeID, app.Host, app.Port)

	// Core services
	app.ContainerService = container.New(app.DockerRepo, app.CacheRepo)
	app.ImageService = docker.NewImageService(app.DockerRepo, app.CacheRepo)
	app.NetworkService = docker.NewNetworkService(app.DockerRepo)
	app.VolumeService = docker.NewVolumeService(app.DockerRepo)
	app.ComposeService = compose.New(app.DockerRepo, app.FileRepo)
	app.RegistryService = docker.NewRegistryService(app.FileRepo)
	app.DockerConfigService = docker.NewDockerConfigService()
	app.NotifyService = notify.New()
	app.NotifyService.SetAlertRepository(app.SQLiteRepo)
	app.EventWatcher = notify.NewContainerEventWatcher(
		app.DockerRepo,
		app.NotifyService,
		app.Mode,
		app.NodeID,
		getEnv("NODE_NAME", ""),
		getEnv("MASTER_URL", ""),
		app.NodeScheme(),
		app.NodeSecret,
	)
	app.EventWatcher.Start(app.Context())
	app.Schedules = schedule.New(app.Context(), app.SQLiteRepo, schedule.ContainerExecutor{
		Containers:       app.ContainerService,
		MarkExpectedStop: app.NotifyService.MarkExpectedStop,
	})
	app.ContainerService.SetScheduleMigration(app.Schedules.ReplaceContainerID)
	app.Schedules.Start()
	app.AgentService = agent.New(app.SQLiteRepo, app.DockerRepo)
	app.AgentService.UseContainers(app.ContainerService)
	app.AgentService.UseRegistry(app.RegistryService)
	app.AgentService.UseNodes(app.NodeService, app.NodeSecret)
	if app.Mode != "worker" {
		app.WeChatService = wechat.New(app.AgentService)
	}
	app.UpdateService = update.New(app.FileRepo, app.BuildInfo, service.UpdateManifestPublicKey)

	// Host metrics history collector runs on both Master and Worker nodes.
	app.MetricsRepo = app.SQLiteRepo
	var metricsOptions []systemsvc.MetricsOption
	if app.Mode != nodemodel.ModeWorker {
		metricsOptions = append(metricsOptions, systemsvc.WithMetricsOnSample(func(sample systemsvc.MetricSample) {
			app.NotifyService.HandleHostMetricsAsync(notify.HostMetricSnapshot{
				NodeID: app.NodeID, NodeName: node.LocalMasterName(),
				CPU: sample.CPU, Memory: sample.Memory, Disk: sample.Disk, Timestamp: time.Now(),
			})
		}))
	}
	app.MetricsService = systemsvc.NewMetricsService(app.MetricsRepo, metricsOptions...)
	app.MetricsService.Start(app.Context())

	// Master-only services
	if app.Mode == "master" {
		app.nodeWatcher.Go(func() { app.watchWorkerStatus(app.Context()) })
		app.Scheduler = node.NewScheduler(app.NodeService, app.DockerRepo, app.NodeSecret, app.RegistryService)
	}
	if app.Mode == "worker" {
		app.NodeService.StartWorkerWithContext(
			app.Context(),
			getEnv("MASTER_URL", ""),
			getEnv("NODE_NAME", ""),
			getEnv("NODE_ADDRESS", ""),
			app.NodeScheme(),
		)
	}

	// Terminal service
	app.TerminalService = exec.NewTerminalService(app.DockerRepo)
}

func (app *App) watchWorkerStatus(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	observe := func(worker nodemodel.NodeInfo) {
		online := worker.Status == nodemodel.NodeStatusOnline
		app.NotifyService.HandleNodeStatusAsync(worker.ID, worker.Name, online, worker.LastSeen)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			for _, worker := range app.NodeService.GetRegisteredNodes() {
				if worker.Mode == nodemodel.ModeWorker {
					app.NodeService.ObserveWorker(worker.ID, observe)
				}
			}
		}
	}
}

// Context 返回应用生命周期根上下文，服务优雅关闭时取消。
func (app *App) Context() context.Context {
	if app.rootCtx == nil {
		return context.Background()
	}
	return app.rootCtx
}

// Close 按顺序优雅关闭后台协程、连接池、SQLite 与 Docker 客户端。
func (app *App) Close(ctx context.Context) {
	app.closeOnce.Do(func() {
		if app.rootCancel != nil {
			app.rootCancel()
		}
		if app.Schedules != nil {
			app.Schedules.Wait(ctx)
		}
		if app.EventWatcher != nil {
			app.EventWatcher.Stop(ctx)
		}
		app.nodeWatcher.Wait()
		if app.MetricsService != nil {
			app.MetricsService.Close(ctx)
		}
		if app.NotifyService != nil {
			app.NotifyService.Close(ctx)
		}
		if app.NodeService != nil {
			app.NodeService.StopWorker(ctx)
		}
		if app.WeChatService != nil {
			app.WeChatService.Close(ctx)
		}
		if app.ComposeService != nil {
			app.ComposeService.Close(ctx)
		}
		if app.ContainerService != nil {
			// Every recreation phase already has its own finite timeout, so drain
			// without a synthetic cap even when the caller's context has expired.
			// SQLite and Docker must outlive any in-flight recreation or rollback.
			app.ContainerService.Close(context.WithoutCancel(ctx))
		}
		middleware.StopCaptcha()
		node.CloseNodeTransportIdleConnections()
		if app.SQLiteRepo != nil {
			if err := app.SQLiteRepo.Close(); err != nil {
				log.Printf("关闭 SQLite 失败: %v", err)
			}
		}
		if app.Docker != nil {
			if err := app.Docker.Close(); err != nil {
				log.Printf("关闭 Docker 客户端失败: %v", err)
			}
		}
	})
}

// NodeScheme 返回本节点对外提供服务的协议；HTTP 模式下返回空串以保持地址简洁。
func (app *App) NodeScheme() string {
	if app.TLS.Enabled {
		return "https"
	}
	return ""
}

// Scheme 返回本节点对外提供服务的协议，用于日志与健康检查。
func (app *App) Scheme() string {
	if app.TLS.Enabled {
		return "https"
	}
	return "http"
}

// getEnv 获取环境变量，带默认值
func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

// getBoolEnv 解析布尔型环境变量。
func getBoolEnv(key string, defaultValue bool) bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	if value == "" {
		return defaultValue
	}
	switch value {
	case "1", "true", "yes", "on", "y":
		return true
	default:
		return false
	}
}

// splitEnvList 按逗号/空格拆分列表型环境变量。
func splitEnvList(value string) []string {
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n'
	})
	result := make([]string, 0, len(fields))
	for _, field := range fields {
		if trimmed := strings.TrimSpace(field); trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}
