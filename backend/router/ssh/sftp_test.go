package ssh

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	sshservice "rabbit-panel/service/ssh"
)

func TestWriteSftpConnectErrorReturnsStructuredHostKeyMismatch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name     string
		err      error
		status   int
		wantCode string
		wantHost string
		wantPort int
	}{
		{
			name: "host key mismatch",
			err: &sshservice.HostKeyMismatchError{
				Host: "example.com", Port: 2222, Expected: "SHA256:old", Got: "SHA256:new",
			},
			status: 409, wantCode: "SSH_HOST_KEY_MISMATCH", wantHost: "example.com", wantPort: 2222,
		},
		{name: "ordinary remote error", err: &testSftpError{message: "known-hosts is unavailable"}, status: 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			if got := writeSftpConnectError(c, tc.err); got != (tc.wantCode != "") {
				t.Fatalf("mismatch response = %v", got)
			}
			if w.Code != tc.status {
				t.Fatalf("status = %d; want %d", w.Code, tc.status)
			}
			var body map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if tc.wantCode != "" && body["code"] != tc.wantCode {
				t.Fatalf("code = %v; want %q", body["code"], tc.wantCode)
			}
			if tc.wantCode == "" {
				if _, exists := body["code"]; exists {
					t.Fatalf("ordinary error unexpectedly had code %v", body["code"])
				}
			}
			if tc.wantCode != "" {
				if body["host"] != tc.wantHost || int(body["port"].(float64)) != tc.wantPort {
					t.Fatalf("canonical target = %v:%v", body["host"], body["port"])
				}
			}
		})
	}
}

type testSftpError struct{ message string }

func (e *testSftpError) Error() string { return e.message }

func TestNormalizeSftpDeletePath_RejectsRootAndRelativeBoundaries(t *testing.T) {
	for _, raw := range []string{"", "   ", "/", "//", "/.", "/..", "/tmp/..", ".", "..", "../victim", "../../victim", "relative/file", "/tmp/a\x00b"} {
		if got, ok := normalizeSftpDeletePath(raw); ok {
			t.Fatalf("normalizeSftpDeletePath(%q) = %q, true; want rejected", raw, got)
		}
	}
	got, ok := normalizeSftpDeletePath("/tmp//demo/")
	if !ok || got != "/tmp/demo" {
		t.Fatalf("normalizeSftpDeletePath(/tmp//demo/) = %q, %v; want /tmp/demo, true", got, ok)
	}
}

func TestSftpServiceDelete_RejectsRootAndEmptyPathsBeforeSftpCall(t *testing.T) {
	svc := &sshservice.Service{}
	for _, raw := range []string{"", "   ", "/", "//", "/.", "/..", "/tmp/..", ".", "..", "../victim", "../../victim", "relative/file", "/tmp/a\x00b"} {
		if err := svc.SftpDelete(nil, raw); err == nil {
			t.Fatalf("SftpDelete(nil, %q) = nil; want error", raw)
		}
	}
}

func TestFormatSftpAttachmentDisposition_PreservesSpacesAndEncodesUTF8(t *testing.T) {
	asciiDisp := formatSftpAttachmentDisposition("my report.txt")
	if strings.Contains(asciiDisp, "+") || !strings.Contains(asciiDisp, `filename="my report.txt"`) {
		t.Fatalf("unexpected ASCII Content-Disposition: %q", asciiDisp)
	}

	utf8Disp := formatSftpAttachmentDisposition("测试 文件.txt")
	if strings.Contains(utf8Disp, "+") || !strings.Contains(utf8Disp, "%20") || !strings.HasPrefix(utf8Disp, "attachment; filename*=utf-8''") {
		t.Fatalf("unexpected UTF-8 Content-Disposition: %q", utf8Disp)
	}

	ctrlDisp := formatSftpAttachmentDisposition("bad\r\nname.txt")
	if strings.ContainsAny(ctrlDisp, "\r\n") {
		t.Fatalf("Content-Disposition leaked CR/LF: %q", ctrlDisp)
	}

	fallbackDisp := formatSftpAttachmentDisposition("/")
	if fallbackDisp != "attachment; filename=download" {
		t.Fatalf("fallback Content-Disposition = %q, want attachment; filename=download", fallbackDisp)
	}
}

// Serve a shared in-memory filesystem across the separate SSH sessions
// opened by the upload and read handlers.
func startSftpUploadServer(t *testing.T) string {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	fs := sftp.InMemHandler()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
				server, channels, requests, err := ssh.NewServerConn(conn, cfg)
				if err != nil {
					return
				}
				defer server.Close()
				go ssh.DiscardRequests(requests)
				channel, ok := <-channels
				if !ok {
					return
				}
				session, reqs, err := channel.Accept()
				if err != nil {
					return
				}
				defer session.Close()
				req, ok := <-reqs
				if !ok || req.Type != "subsystem" {
					return
				}
				if err := req.Reply(true, nil); err != nil {
					return
				}
				srv := sftp.NewRequestServer(session, fs)
				defer srv.Close()
				_ = srv.Serve()
			}()
		}
	}()
	return listener.Addr().String()
}

func TestSftpUploadConflictProtectsOriginalUntilJSONConfirmation(t *testing.T) {
	env := newSshTestEnv(t)
	addr := startSftpUploadServer(t)
	request := func(op, fields string, want int) map[string]any {
		t.Helper()
		body := `{"host":"` + addr + `","username":"demo",` + fields + `}`
		rec := requestSshEndpoint(env.engine, http.MethodPost, "/api/ssh/sftp/"+op, body)
		if rec.Code != want {
			t.Fatalf("%s: status=%d, body=%s", op, rec.Code, rec.Body)
		}
		var result map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	const file = `"path":"/","name":"target","content":`
	request("upload", file+`"b2xk"`, 200)
	conflict := request("upload", file+`"bmV3"`, 409)
	if conflict["error"] != "目标文件已存在" || conflict["code"] != "file_exists" || conflict["exists"] != true || conflict["path"] != "/target" {
		t.Fatalf("unexpected conflict: %v", conflict)
	}
	if got := request("read", `"path":"/target"`, 200)["content"]; got != "old" {
		t.Fatalf("original changed: %v", got)
	}
	request("upload", file+`"bmV3","overwrite":true`, 200)
	if got := request("read", `"path":"/target"`, 200)["content"]; got != "new" {
		t.Fatalf("replacement failed: %v", got)
	}
	request("mkdir", `"path":"/folder"`, 200)
	request("upload", `"path":"/","name":"folder","content":"","overwrite":true`, 400)
}
