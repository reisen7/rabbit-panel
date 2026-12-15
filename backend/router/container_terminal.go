package router

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/gin-gonic/gin"
	ws "github.com/gorilla/websocket"

	"rabbit-panel/middleware"
)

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
