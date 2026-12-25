package ssh

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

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
