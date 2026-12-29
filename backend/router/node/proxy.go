package node

import (
	"encoding/json"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	"rabbit-panel/middleware"
	"rabbit-panel/router/audit"
	"rabbit-panel/router/stream"
	nodes "rabbit-panel/service/node"
)

// Proxy 在 Master 上把指定目标节点的资源请求转发到对应 Worker。
func Proxy(app *config.App) gin.HandlerFunc {
	return func(c *gin.Context) {
		if app.Mode != "master" || !isNodeProxyPath(c.Request.URL.Path) {
			c.Next()
			return
		}

		nodeID := strings.TrimSpace(c.GetHeader("X-Target-Node"))
		if nodeID == "" {
			nodeID = strings.TrimSpace(c.Query("target_node"))
		}
		if nodeID == "" {
			c.Next()
			return
		}

		claims, err := middleware.ParseUserToken(middleware.TokenFromRequest(c.Request), app.JWTSecret)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "未授权，请先登录"})
			return
		}
		if claims.NeedChangePassword {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error":                "需要修改密码",
				"need_change_password": true,
			})
			return
		}
		// WebSocket 升级请求在 Master 侧先按 Master Host 校验浏览器 Origin，
		// 防止跨站劫持；通过后再在 Director 中改写为目标 Worker Origin 供 Worker 侧校验。
		if strings.EqualFold(c.GetHeader("Upgrade"), "websocket") && !stream.CheckOrigin(c.Request) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "WebSocket Origin 不被允许"})
			return
		}

		address, err := app.NodeService.ProxyTarget(nodeID)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		if address == "" {
			c.Next()
			return
		}
		scheme, host := nodes.ParseNodeAddress(address)
		if host == "" {
			c.Next()
			return
		}

		target := &url.URL{Scheme: scheme, Host: host}
		proxy := httputil.NewSingleHostReverseProxy(target)
		proxy.FlushInterval = -1
		// 节点间调用复用单例 Transport（已关闭 HTTP/2 尝试并支持自签证书：NODE_TLS_INSECURE / NODE_CA_FILE）
		proxy.Transport = nodes.NodeTransport()
		originalDirector := proxy.Director
		proxy.Director = func(req *http.Request) {
			originalDirector(req)
			req.Host = target.Host
			if req.Header.Get("Origin") != "" {
				req.Header.Set("Origin", target.Scheme+"://"+target.Host)
			}
			req.Header.Del("X-Target-Node")
			// 绝不把用户凭证转发给节点地址：注册地址由节点自报，
			// 恶意节点可借此窃取管理员 JWT 进而控制 Master。
			// 转发请求一律改用节点身份认证（Worker 信任 Master 是架构前提）。
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")
			query := req.URL.Query()
			query.Del("target_node")
			query.Del("token")
			req.URL.RawQuery = query.Encode()
			req.Header.Set("X-Node-ID", "master")
			req.Header.Set("X-Node-Token", middleware.GenerateNodeRequestToken("master", app.NodeSecret, req.Method, req.URL.Path, req.URL.RawQuery))
		}
		proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, proxyErr error) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(gin.H{"error": "节点不可达: " + proxyErr.Error()})
		}
		// The reverse proxy Director mutates the request (strips headers and query
		// parameters), so capture what Master needs for audit logging up front.
		origMethod := c.Request.Method
		origPath := c.Request.URL.Path
		isWS := strings.EqualFold(c.GetHeader("Upgrade"), "websocket")
		proxy.ServeHTTP(c.Writer, c.Request)
		if !isWS {
			audit.RecordRequest(app, c, claims.Username, nodeID, origMethod, origPath)
		}
		c.Abort()
	}
}

func isNodeProxyPath(path string) bool {
	if path == "/api/system/stats" || path == "/api/system/stats/history" || path == "/api/docker/disk-usage" || path == "/api/docker/build-cache/prune" || isContainerProxyPath(path) {
		return true
	}
	for _, prefix := range []string{"/api/networks", "/api/volumes", "/api/compose", "/api/schedules", "/api/registries", "/api/images"} {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

func isContainerProxyPath(path string) bool {
	if path != "/api/containers" && !strings.HasPrefix(path, "/api/containers/") {
		return false
	}
	if path == "/api/containers/schedule" || strings.HasPrefix(path, "/api/containers/schedule/") {
		return false
	}
	if path == "/api/containers/all" || strings.HasPrefix(path, "/api/containers/all/") {
		return false
	}
	return true
}
