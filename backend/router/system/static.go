package system

import (
	"bytes"
	"compress/gzip"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
)

// handleNoRoute 为 Master 提供静态资源和 SPA 回退，Worker 只展示提示页。
func (r *handlers) handleNoRoute(c *gin.Context) {
	path := c.Request.URL.Path
	// Skip API routes
	if strings.HasPrefix(path, "/api/") {
		c.Status(http.StatusNotFound)
		return
	}
	if r.app.Mode != "master" {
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
