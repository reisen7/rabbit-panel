package ssh

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	ws "github.com/gorilla/websocket"
	"golang.org/x/crypto/ssh"

	"rabbit-panel/middleware"
	"rabbit-panel/router/stream"
	sshservice "rabbit-panel/service/ssh"
)

// sshConnectMessage 是 WS 建立后客户端发送的第一条 JSON 消息：
//   - credential_id 非零：使用已保存凭证（密码由服务端解密，不经客户端）
//   - 否则直接携带 host/port/username/password
//   - cols/rows 为初始终端尺寸
type sshConnectMessage struct {
	Type         string `json:"type"`
	CredentialID int64  `json:"credential_id"`
	Host         string `json:"host"`
	Port         int    `json:"port"`
	Username     string `json:"username"`
	Password     string `json:"password"`
	Cols         int    `json:"cols"`
	Rows         int    `json:"rows"`
}

// handleSshTerminalWS GET /api/ssh/terminal?token=
// 协议：升级 WS → 客户端先发 connect JSON → 服务端建立 SSH+PTY → 双向转发，
// 后续 {"type":"resize"} 调整窗口尺寸，其余消息作为 stdin。
func (r *handlers) handleSshTerminalWS(c *gin.Context) {
	// 浏览器 WS 握手自动携带同源 Cookie；同时兼容旧的 ?token= 方式。
	token := middleware.TokenFromRequest(c.Request)
	if token == "" || !middleware.ValidateToken(token, r.app.JWTSecret) {
		c.String(http.StatusUnauthorized, "未授权")
		return
	}

	conn, err := stream.Upgrade(c.Writer, c.Request)
	if err != nil {
		return
	}
	defer conn.Close()

	// 第一条消息必须是连接参数
	conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	mt, message, err := conn.ReadMessage()
	if err != nil || mt != ws.TextMessage {
		conn.WriteMessage(ws.TextMessage, []byte("\r\n连接参数超时或格式错误\r\n"))
		return
	}
	conn.SetReadDeadline(time.Time{})

	var req sshConnectMessage
	if err := json.Unmarshal(message, &req); err != nil || req.Type != "connect" {
		conn.WriteMessage(ws.TextMessage, []byte("\r\n连接参数格式错误\r\n"))
		return
	}

	host, port, user, password, err := r.resolveSshConnParams(req.CredentialID, req.Host, req.Port, req.Username, req.Password)
	if err != nil {
		conn.WriteMessage(ws.TextMessage, []byte("\r\nError: "+err.Error()+"\r\n"))
		return
	}
	if req.Cols <= 0 {
		req.Cols = 80
	}
	if req.Rows <= 0 {
		req.Rows = 24
	}

	conn.WriteMessage(ws.TextMessage, []byte(fmt.Sprintf("连接 %s@%s:%d ...\r\n", user, host, port)))

	client, err := r.app.SshService.NewClient(host, port, user, password)
	if err != nil {
		conn.WriteMessage(ws.TextMessage, []byte("\r\nError: "+sshFriendlyError(err)+"\r\n"))
		var mismatch *sshservice.HostKeyMismatchError
		if errors.As(err, &mismatch) {
			// Signal the handshake failure separately from untrusted terminal output.
			reason, _ := json.Marshal(struct {
				H string `json:"h"`
				P int    `json:"p"`
				G string `json:"g,omitempty"`
			}{H: mismatch.Host, P: mismatch.Port, G: mismatch.Got})
			if len(reason) > 123 {
				reason, _ = json.Marshal(struct {
					H string `json:"h"`
					P int    `json:"p"`
				}{H: mismatch.Host, P: mismatch.Port})
			}
			conn.WriteControl(ws.CloseMessage, ws.FormatCloseMessage(4409, string(reason)), time.Now().Add(time.Second))
		}
		return
	}
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		conn.WriteMessage(ws.TextMessage, []byte("\r\nError: "+err.Error()+"\r\n"))
		return
	}
	defer session.Close()

	stdin, err := session.StdinPipe()
	if err != nil {
		conn.WriteMessage(ws.TextMessage, []byte("\r\nError: "+err.Error()+"\r\n"))
		return
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		conn.WriteMessage(ws.TextMessage, []byte("\r\nError: "+err.Error()+"\r\n"))
		return
	}
	stderr, err := session.StderrPipe()
	if err != nil {
		conn.WriteMessage(ws.TextMessage, []byte("\r\nError: "+err.Error()+"\r\n"))
		return
	}

	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := session.RequestPty("xterm-256color", req.Rows, req.Cols, modes); err != nil {
		conn.WriteMessage(ws.TextMessage, []byte("\r\nError: "+err.Error()+"\r\n"))
		return
	}
	if err := session.Shell(); err != nil {
		conn.WriteMessage(ws.TextMessage, []byte("\r\nError: "+err.Error()+"\r\n"))
		return
	}
	conn.WriteMessage(ws.TextMessage, []byte("\x1b[32m已连接\x1b[0m\r\n\r\n"))

	done := make(chan struct{})
	var writeMu sync.Mutex
	sendMsg := func(mt int, data []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return conn.WriteMessage(mt, data)
	}
	var closeOnce = make(chan struct{}, 1)
	finish := func() {
		select {
		case closeOnce <- struct{}{}:
			client.Close()
			conn.Close()
		default:
		}
	}

	// SSH stdout/stderr → WebSocket（BinaryMessage）
	for _, src := range []interface{ Read([]byte) (int, error) }{stdout, stderr} {
		go func(rd interface{ Read([]byte) (int, error) }) {
			buf := make([]byte, 4096)
			for {
				n, err := rd.Read(buf)
				if n > 0 {
					if werr := sendMsg(ws.BinaryMessage, buf[:n]); werr != nil {
						finish()
						return
					}
				}
				if err != nil {
					finish()
					return
				}
			}
		}(src)
	}

	// WebSocket → SSH stdin（JSON resize 消息拦截处理）
	go func() {
		defer close(done)
		for {
			mt, message, err := conn.ReadMessage()
			if err != nil {
				if ws.IsUnexpectedCloseError(err, ws.CloseGoingAway, ws.CloseAbnormalClosure, ws.CloseNoStatusReceived) {
					log.Printf("[SSH] WebSocket read error: %v", err)
				}
				finish()
				return
			}
			if mt == ws.TextMessage && len(message) > 0 && message[0] == '{' {
				var resize struct {
					Type string `json:"type"`
					Cols int    `json:"cols"`
					Rows int    `json:"rows"`
				}
				if json.Unmarshal(message, &resize) == nil && resize.Type == "resize" {
					if resize.Cols > 0 && resize.Rows > 0 {
						session.WindowChange(resize.Rows, resize.Cols)
					}
					continue
				}
			}
			if _, err := stdin.Write(message); err != nil {
				finish()
				return
			}
		}
	}()

	<-done
}
