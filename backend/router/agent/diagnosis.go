package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	model "rabbit-panel/model/agent"
	"rabbit-panel/router/respond"
	"rabbit-panel/router/stream"
	chat "rabbit-panel/service/agent"
)

const (
	maxDiagnosisBodyBytes         = 128 << 10
	maxDiagnosisMessageRune       = 12000
	diagnosisCLISecretFlagPattern = `(?:requirepass|password|passwd|pass|secret|token|api-?key|auth|masterauth)`
)

var (
	diagnosisJWTRe              = regexp.MustCompile(`eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`)
	diagnosisPEMRe              = regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
	diagnosisPEMEndRe           = regexp.MustCompile(`(?i)-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	diagnosisBase64LineRe       = regexp.MustCompile(`^[A-Za-z0-9+/=]{48,}$`)
	diagnosisURLUserinfoRe      = regexp.MustCompile(`://([^@/\s]*)@`)
	diagnosisDockerTimestampRe  = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?(?:Z|[+-]\d{2}:\d{2}) `)
	diagnosisComposePrefixRe    = regexp.MustCompile(`^([a-zA-Z0-9][a-zA-Z0-9._-]{0,127})\s*\|\s*`)
	diagnosisProviderTokenRe    = regexp.MustCompile(`(?:sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9_]{16,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16}|xox[baprs]-[A-Za-z0-9-]{10,})`)
	diagnosisAuthHeaderRe       = regexp.MustCompile(`(?i)\b(?:proxy-)?authorization\b\s*[:=]\s*([^\r\n]*)`)
	diagnosisCookieHeaderRe     = regexp.MustCompile(`(?i)\b(?:set-)?cookie\s*[:=]\s*([^\r\n]*)`)
	diagnosisBearerRe           = regexp.MustCompile(`(?i)\b(?:bearer|basic)\s+([^\s,;]+)`)
	diagnosisKeyValueKeyRe      = regexp.MustCompile(`([A-Za-z0-9_.-]+)[ \t]*(?:\\?["'])?[ \t]*[:=]`)
	diagnosisCamelBoundaryRe    = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	diagnosisAcronymBoundaryRe  = regexp.MustCompile(`([A-Z])([A-Z][a-z])`)
	diagnosisSensitiveSegmentRe = regexp.MustCompile(`(?i)(?:^|[_.-])(?:password|passwd|pwd|pass|token|secret|apikey|privatekey|key|auth|authorization|cookie|credential|dsn|session|sessionid)(?:$|[_.-])`)
	diagnosisCLISecretFlagRe    = regexp.MustCompile(
		`(?i)(?:^|[\s,'"\[\(=])--?` + diagnosisCLISecretFlagPattern +
			`(?:\s*=\s*|\s+)("(?:\\.|[^"\r\n])*"|'(?:\\.|[^'\r\n])*'|[^\s'"` + "`" + `;&|\r\n]+)`,
	)
	diagnosisQuotedCLIAssignRe = regexp.MustCompile(
		`(?i)"--?` + diagnosisCLISecretFlagPattern + `=((?:\\.|[^"\r\n])*)"|'--?` + diagnosisCLISecretFlagPattern + `=([^'\r\n]*)'`,
	)
	diagnosisStructuredCLISecretRe = regexp.MustCompile(`(?i)["'](--?(?:requirepass|password|passwd|pass|secret|token|api-?key|auth|masterauth))["']\s*,\s*("(?:\\.|[^"\r\n])*"|'(?:\\.|[^'\r\n])*')`)
	diagnosisRedisCLICommandRe     = regexp.MustCompile(`(?i)\b(?:redis-cli|redis-benchmark|valkey-cli)\b`)
	diagnosisRedisQuotedArgvAuthRe = regexp.MustCompile(`(?i)["']-a["']\s*,\s*("(?:\\.|[^"\r\n])*"|'(?:\\.|[^'\r\n])*')`)
	diagnosisRedisQuotedAssignRe   = regexp.MustCompile(`"-a=((?:\\.|[^"\r\n])*)"|'-a=([^'\r\n]*)'`)
	diagnosisRedisPlainAuthRe      = regexp.MustCompile(
		`(?:^|[\s"'\[\(=])-a(?:\s*=\s*|\s+)("(?:\\.|[^"\r\n])*"|'(?:\\.|[^'\r\n])*'|[^\s'"` + "`" + `;&|\r\n]+)`,
	)
	diagnosisRedactedHeader       = regexp.MustCompile(`(?i)^\s*(?:(?:bearer|basic)\s+)?\[REDACTED\]\s*$`)
	diagnosisCompactSensitiveKeys = map[string]struct{}{
		"pgpassword":    {},
		"mysqlpwd":      {},
		"rediscliauth":  {},
		"redisauth":     {},
		"dbpass":        {},
		"dbpassword":    {},
		"rootpassword":  {},
		"adminpassword": {},
		"clientsecret":  {},
		"accesskey":     {},
		"secretkey":     {},
		"privatekey":    {},
		"authkey":       {},
		"apitoken":      {},
		"authtoken":     {},
		"sessionsecret": {},
	}
	diagnosisCompactSecretSuffixes = []string{"password", "passwd", "secret", "token", "apikey", "privatekey"}
)

func isRedactedDiagnosisValue(value string) bool {
	trimmed := strings.TrimSpace(value)
	trimmed = strings.Trim(trimmed, `"'`)
	trimmed = strings.TrimLeft(trimmed, "({")
	const placeholder = "[REDACTED]"
	if len(trimmed) < len(placeholder) || !strings.EqualFold(trimmed[:len(placeholder)], placeholder) {
		return false
	}
	// Only punctuation after the placeholder is treated as a closing delimiter,
	// so "(token=[REDACTED])" passes while the placeholder's own ']' is preserved.
	return strings.Trim(trimmed[len(placeholder):], ")]},;'\" \t\r\n") == ""
}

func hasConsecutiveBase64KeyLines(message string) bool {
	counts := map[string]int{}
	for _, line := range strings.Split(message, "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		keyLine := diagnosisDockerTimestampRe.ReplaceAllString(line, "")
		streamKey := ""
		if match := diagnosisComposePrefixRe.FindStringSubmatch(keyLine); match != nil {
			streamKey = match[1]
		}
		body := line
		for {
			stripped := diagnosisComposePrefixRe.ReplaceAllString(body, "")
			stripped = diagnosisDockerTimestampRe.ReplaceAllString(stripped, "")
			stripped = strings.TrimSpace(stripped)
			if stripped == body {
				break
			}
			body = stripped
		}
		if diagnosisBase64LineRe.MatchString(body) {
			counts[streamKey]++
			if counts[streamKey] >= 3 {
				return true
			}
			continue
		}
		// Only reset the stream that emitted this line so interleaved
		// Compose service logs do not hide consecutive key lines.
		counts[streamKey] = 0
	}
	return false
}

func containsDiagnosisURLCredentials(message string) bool {
	for _, match := range diagnosisURLUserinfoRe.FindAllStringSubmatch(message, -1) {
		userinfo := match[1]
		if strings.EqualFold(userinfo, "[REDACTED]") {
			continue
		}
		if strings.Contains(userinfo, ":") {
			return true
		}
	}
	return false
}

// Match the same segments in environment assignments, JSON fields and query keys.
func isSensitiveDiagnosisKey(key string) bool {
	key = diagnosisCamelBoundaryRe.ReplaceAllString(key, "${1}_${2}")
	key = diagnosisAcronymBoundaryRe.ReplaceAllString(key, "${1}_${2}")
	if diagnosisSensitiveSegmentRe.MatchString(key) {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(key))
	if _, ok := diagnosisCompactSensitiveKeys[lower]; ok {
		return true
	}
	for _, suffix := range diagnosisCompactSecretSuffixes {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

func containsDiagnosisProviderToken(message string) bool {
	for _, token := range diagnosisProviderTokenRe.FindAllString(message, -1) {
		if !isRedactedDiagnosisValue(token) {
			return true
		}
	}
	return false
}

func scanDiagnosisQuotedValue(message string, start int) string {
	quote := message[start]
	var b strings.Builder
	for i := start + 1; i < len(message); i++ {
		ch := message[i]
		if ch == '\\' && i+1 < len(message) {
			next := message[i+1]
			switch next {
			case '"', '\'', '\\', '/':
				b.WriteByte(next)
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			default:
				b.WriteByte(next)
			}
			i++
			continue
		}
		if ch == quote || ch == '\n' || ch == '\r' {
			break
		}
		b.WriteByte(ch)
	}
	return b.String()
}

func containsDiagnosisKeyValueSecret(message string) bool {
	for _, loc := range diagnosisKeyValueKeyRe.FindAllStringSubmatchIndex(message, -1) {
		key := message[loc[2]:loc[3]]
		if !isSensitiveDiagnosisKey(key) {
			continue
		}
		i := loc[1]
		for i < len(message) && (message[i] == ' ' || message[i] == '\t') {
			i++
		}
		if i >= len(message) {
			continue
		}
		var value string
		if strings.HasPrefix(message[i:], `\"`) {
			// Serialized JSON uses escaped quotes around both the key and the value.
			var closed bool
			value, _, closed = strings.Cut(message[i+2:], `\"`)
			if !closed {
				return true
			}
		} else if message[i] == '"' || message[i] == '\'' {
			value = scanDiagnosisQuotedValue(message, i)
		} else {
			start := i
			for i < len(message) {
				ch := message[i]
				if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' || ch == '"' || ch == '\'' || ch == ',' || ch == ';' || ch == '}' {
					break
				}
				i++
			}
			value = message[start:i]
			// The header and scheme checks validate the credential, not the scheme name.
			if (strings.EqualFold(value, "Bearer") || strings.EqualFold(value, "Basic")) &&
				i < len(message) && (message[i] == ' ' || message[i] == '\t') {
				continue
			}
		}
		if value == "" {
			continue
		}
		if !isRedactedDiagnosisValue(value) {
			return true
		}
	}
	return false
}

func containsDiagnosisRedisShortAuthSecret(message string) bool {
	for _, line := range strings.Split(message, "\n") {
		if !diagnosisRedisCLICommandRe.MatchString(line) {
			continue
		}
		for _, match := range diagnosisRedisQuotedArgvAuthRe.FindAllStringSubmatch(line, -1) {
			if !isRedactedDiagnosisValue(match[1]) {
				return true
			}
		}
		for _, match := range diagnosisRedisQuotedAssignRe.FindAllStringSubmatch(line, -1) {
			value := match[1]
			if value == "" {
				value = match[2]
			}
			if !isRedactedDiagnosisValue(value) {
				return true
			}
		}
		for _, match := range diagnosisRedisPlainAuthRe.FindAllStringSubmatch(line, -1) {
			if !isRedactedDiagnosisValue(match[1]) {
				return true
			}
		}
	}
	return false
}

// containsResidualDiagnosisSecret 检测用户消息中仍残留的明文凭证。
// 错误信息与日志绝不回显命中的原始内容。
func containsResidualDiagnosisSecret(message string) bool {
	if diagnosisJWTRe.MatchString(message) ||
		diagnosisPEMRe.MatchString(message) ||
		diagnosisPEMEndRe.MatchString(message) ||
		hasConsecutiveBase64KeyLines(message) ||
		containsDiagnosisURLCredentials(message) ||
		containsDiagnosisProviderToken(message) {
		return true
	}
	for _, match := range diagnosisAuthHeaderRe.FindAllStringSubmatch(message, -1) {
		if !diagnosisRedactedHeader.MatchString(match[1]) {
			return true
		}
	}
	for _, match := range diagnosisCookieHeaderRe.FindAllStringSubmatch(message, -1) {
		value := strings.TrimSpace(strings.Trim(match[1], `"'`))
		if !strings.EqualFold(value, "[REDACTED]") && !diagnosisRedactedHeader.MatchString(value) {
			return true
		}
	}
	for _, match := range diagnosisBearerRe.FindAllStringSubmatch(message, -1) {
		if !isRedactedDiagnosisValue(match[1]) {
			return true
		}
	}
	for _, match := range diagnosisCLISecretFlagRe.FindAllStringSubmatch(message, -1) {
		if !isRedactedDiagnosisValue(match[1]) {
			return true
		}
	}
	for _, match := range diagnosisQuotedCLIAssignRe.FindAllStringSubmatch(message, -1) {
		value := match[1]
		if value == "" {
			value = match[2]
		}
		if !isRedactedDiagnosisValue(value) {
			return true
		}
	}
	for _, match := range diagnosisStructuredCLISecretRe.FindAllStringSubmatch(message, -1) {
		if !isRedactedDiagnosisValue(match[2]) {
			return true
		}
	}
	if containsDiagnosisRedisShortAuthSecret(message) {
		return true
	}
	return containsDiagnosisKeyValueSecret(message)
}

func diagnosisEventError(err error) string {
	if errors.Is(err, context.Canceled) {
		return "request cancelled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "request timed out"
	}
	switch strings.TrimSpace(err.Error()) {
	case "agent is disabled", "agent config is incomplete", "diagnosis message is required", "agent upstream request failed":
		return strings.TrimSpace(err.Error())
	default:
		return "diagnosis failed"
	}
}

func (r *handlers) handleAgentDiagnosis(c *gin.Context) {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxDiagnosisBodyBytes+1))
	if err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	if len(body) > maxDiagnosisBodyBytes {
		respond.Error(c, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	var reqBody model.DiagnosisRequest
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

	message := strings.TrimSpace(reqBody.Message)
	if message == "" {
		respond.Error(c, http.StatusBadRequest, "message is required")
		return
	}
	if utf8.RuneCountInString(message) > maxDiagnosisMessageRune {
		respond.Error(c, http.StatusBadRequest, "message is too long")
		return
	}
	if containsResidualDiagnosisSecret(message) {
		respond.Error(c, http.StatusBadRequest, "diagnosis message contains unredacted credentials")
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

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		respond.Error(c, http.StatusInternalServerError, "streaming not supported")
		return
	}

	stream.SetSSEHeaders(c.Writer)

	sendEvent := func(evt chat.ChatEvent) error {
		data, err := json.Marshal(evt)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(c.Writer, "data: %s\n\n", data); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}
	sendDone := func() {
		_, _ = fmt.Fprint(c.Writer, "data: [DONE]\n\n")
		flusher.Flush()
	}

	err = r.service.StreamDiagnosis(c.Request.Context(), model.DiagnosisRequest{
		Message: message,
		NodeID:  strings.TrimSpace(reqBody.NodeID),
	}, sendEvent)
	if err != nil {
		if c.Request.Context().Err() == nil {
			_ = sendEvent(chat.ChatEvent{Type: "error", Text: diagnosisEventError(err)})
		}
	}
	sendDone()
}
