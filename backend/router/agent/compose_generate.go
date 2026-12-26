package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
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
	if containsResidualDiagnosisSecret(prompt) ||
		containsResidualDiagnosisSecret(reqBody.ExistingYAML) ||
		containsResidualDiagnosisSecret(reqBody.ExistingEnv) {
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
