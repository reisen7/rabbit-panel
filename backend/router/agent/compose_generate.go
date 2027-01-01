package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	model "rabbit-panel/model/agent"
	"rabbit-panel/router/respond"
)

const (
	maxComposeGenerateBodyBytes         = 64 << 10
	maxComposeGeneratePromptRunes       = 2000
	maxComposeGenerateExistingYAMLRunes = 32000
	maxComposeGenerateExistingEnvRunes  = 8000
)

var (
	// Catches compact secret env names like PGPASSWORD, REDIS_PASS, DBPASS, APIKEY, AUTHTOKEN, etc.
	composeCompactSecretAssignRe = regexp.MustCompile(`(?i)\b[A-Z0-9_.-]*(?:PASSWORD|PASSWD|PASS|SECRET|TOKEN|APIKEY|PRIVATEKEY|PRIVATE_KEY|CREDENTIAL|AUTH|DSN|COOKIE|SESSION)[A-Z0-9_.-]*[ \t]*[:=][ \t]*([^\r\n]*)`)
	// Catches CLI credential flags such as --requirepass foo, --requirepass "foo", --password=bar, --token baz.
	composeCLISecretFlagRe = regexp.MustCompile(`(?i)(?:^|[\s,'"\[\(])--?(?:requirepass|password|passwd|pass|secret|token|api-?key|auth|masterauth)(?:\s*=\s*|\s+)("(?:\\.|[^"\r\n])*"|'(?:\\.|[^'\r\n])*'|[^\s,'"\)\]]+)`)
	// Catches YAML block scalar headers on sensitive keys (e.g. "PASSWORD: |-\n  secret").
	composeMultilineSecretKeyRe = regexp.MustCompile(`(?i)^\s*(?:-\s*)?["']?[A-Z0-9_.-]*(?:PASSWORD|PASSWD|PASS|SECRET|TOKEN|APIKEY|PRIVATEKEY|PRIVATE_KEY|CREDENTIAL|AUTH|DSN|COOKIE|SESSION)[A-Z0-9_.-]*["']?\s*:\s*[>|][+-]?\d*\s*(?:#.*)?$`)
	// Only bare variable references (no inline default literal like :-demo-value) or [REDACTED] count as safe placeholders.
	composePlaceholderOnlyRe = regexp.MustCompile(`^(?:\$\{[A-Za-z_][A-Za-z0-9_]*\}|\$[A-Za-z_][A-Za-z0-9_]*|\[REDACTED\])$`)
)

func isSafeComposeSecretPlaceholder(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return true
	}
	trimmed = strings.Trim(trimmed, `"'`)
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" || trimmed == "|" || trimmed == "|-" || trimmed == "|+" || trimmed == ">" || trimmed == ">-" || trimmed == ">+" {
		return true
	}
	return isRedactedDiagnosisValue(trimmed) || composePlaceholderOnlyRe.MatchString(trimmed)
}

func containsComposeGenerateSecret(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	if containsResidualDiagnosisSecret(text) {
		return true
	}
	for _, match := range composeCompactSecretAssignRe.FindAllStringSubmatch(text, -1) {
		val := strings.TrimSpace(match[1])
		// Strip trailing YAML inline comment when preceded by whitespace.
		if idx := strings.Index(val, " #"); idx >= 0 {
			val = strings.TrimSpace(val[:idx])
		}
		if !isSafeComposeSecretPlaceholder(val) {
			return true
		}
	}
	for _, match := range composeCLISecretFlagRe.FindAllStringSubmatch(text, -1) {
		if !isSafeComposeSecretPlaceholder(match[1]) {
			return true
		}
	}
	// Check YAML multiline block scalars under sensitive keys.
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], "\r")
		if !composeMultilineSecretKeyRe.MatchString(line) {
			continue
		}
		keyIndent := len(line) - len(strings.TrimLeft(line, " \t"))
		for j := i + 1; j < len(lines); j++ {
			next := strings.TrimRight(lines[j], "\r")
			if strings.TrimSpace(next) == "" {
				continue
			}
			nextIndent := len(next) - len(strings.TrimLeft(next, " \t"))
			if nextIndent <= keyIndent {
				break
			}
			if !isSafeComposeSecretPlaceholder(next) {
				return true
			}
		}
	}
	return false
}

// existingEnvHasRawValues enforces that existing_env only conveys key names (e.g. KEY= or KEY=[REDACTED]),
// never raw .env values.
func existingEnvHasRawValues(envText string) bool {
	for _, rawLine := range strings.Split(envText, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.IndexByte(line, '=')
		if idx < 0 {
			continue
		}
		val := strings.TrimSpace(line[idx+1:])
		if !isSafeComposeSecretPlaceholder(val) {
			return true
		}
	}
	return false
}

func (r *handlers) handleAgentGenerateCompose(c *gin.Context) {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxComposeGenerateBodyBytes+1))
	if err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	if len(body) > maxComposeGenerateBodyBytes {
		respond.Error(c, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	var reqBody model.ComposeGenerateRequest
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}

	prompt := strings.TrimSpace(reqBody.Prompt)
	if prompt == "" {
		respond.Error(c, http.StatusBadRequest, "prompt is required")
		return
	}
	if utf8.RuneCountInString(prompt) > maxComposeGeneratePromptRunes {
		respond.Error(c, http.StatusBadRequest, "prompt is too long")
		return
	}
	if utf8.RuneCountInString(reqBody.ExistingYAML) > maxComposeGenerateExistingYAMLRunes {
		respond.Error(c, http.StatusBadRequest, "existing_yaml is too long")
		return
	}
	if utf8.RuneCountInString(reqBody.ExistingEnv) > maxComposeGenerateExistingEnvRunes {
		respond.Error(c, http.StatusBadRequest, "existing_env is too long")
		return
	}
	if containsComposeGenerateSecret(prompt) ||
		containsComposeGenerateSecret(reqBody.ExistingYAML) ||
		containsComposeGenerateSecret(reqBody.ExistingEnv) ||
		existingEnvHasRawValues(reqBody.ExistingEnv) {
		respond.Error(c, http.StatusBadRequest, "request contains unredacted credentials")
		return
	}

	cfg := r.service.GetConfig()
	if !cfg.Enabled {
		respond.Error(c, http.StatusBadRequest, "agent is disabled")
		return
	}
	if strings.TrimSpace(cfg.APIURL) == "" || strings.TrimSpace(cfg.APIKey) == "" || strings.TrimSpace(cfg.Model) == "" {
		respond.Error(c, http.StatusBadRequest, "agent config is incomplete")
		return
	}

	reqBody.Prompt = prompt
	reqCtx, cancel := context.WithTimeout(c.Request.Context(), 90*time.Second)
	defer cancel()
	res, err := r.service.GenerateCompose(reqCtx, reqBody)
	if err != nil {
		writeComposeGenerateError(c, err)
		return
	}
	c.JSON(http.StatusOK, model.ComposeGenerateResponse{
		YAML:    res.YAML,
		Env:     res.Env,
		Summary: res.Summary,
	})
}

func writeComposeGenerateError(c *gin.Context, err error) {
	if errors.Is(err, context.DeadlineExceeded) {
		respond.Error(c, http.StatusGatewayTimeout, "request timed out")
		return
	}
	if errors.Is(err, context.Canceled) {
		respond.Error(c, http.StatusGatewayTimeout, "request cancelled")
		return
	}
	message := strings.TrimSpace(err.Error())
	switch message {
	case "agent is disabled", "agent config is incomplete", "prompt is required":
		respond.Error(c, http.StatusBadRequest, message)
		return
	case "agent upstream request failed", "agent response is too large", "compose generate response is invalid", "compose yaml is empty":
		respond.Error(c, http.StatusBadGateway, message)
		return
	default:
		respond.Error(c, http.StatusBadGateway, "compose generation failed")
	}
}
