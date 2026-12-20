package ssh

import (
	"encoding/json"
	"net/http/httptest"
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
