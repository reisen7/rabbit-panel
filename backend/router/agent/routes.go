package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	model "rabbit-panel/model/agent"
	"rabbit-panel/router/respond"
	"rabbit-panel/router/stream"
	chat "rabbit-panel/service/agent"
)

type handlers struct{ service *chat.Service }

func Register(api *gin.RouterGroup, svc *chat.Service) {
	r := handlers{service: svc}
	api.POST("/agent/chat", r.handleAgentChat)
	api.POST("/agent/diagnose", r.handleAgentDiagnosis)
	api.POST("/agent/generate-compose", r.handleAgentGenerateCompose)
	api.POST("/agent/confirm", r.handleAgentConfirm)
	api.GET("/agent/history", r.handleAgentHistory)
	api.POST("/agent/history", r.handleAgentHistory)
	api.DELETE("/agent/history", r.handleAgentHistory)
	api.GET("/settings/agent", r.handleAgentConfig)
	api.POST("/settings/agent", r.handleAgentConfig)
	api.POST("/settings/agent/models", r.handleAgentModels)
	api.POST("/settings/agent/test", r.handleAgentTest)
}

func (r *handlers) handleAgentChat(c *gin.Context) {
	var reqBody model.AgentChatRequest
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}

	// 前置校验智能体开关与配置：未启用/配置不完整时直接返回明确 JSON 错误，
	// 不污染聊天历史，也不先写入 text/event-stream 头导致前端误判。
	cfg := r.service.GetConfig()
	if !cfg.Enabled {
		respond.Error(c, http.StatusBadRequest, "agent is disabled")
		return
	}
	if strings.TrimSpace(cfg.APIURL) == "" || strings.TrimSpace(cfg.APIKey) == "" || strings.TrimSpace(cfg.Model) == "" {
		respond.Error(c, http.StatusBadRequest, "agent config is incomplete")
		return
	}

	// Save user message
	_ = r.service.SaveChatMessage("user", reqBody.Message)

	stream.SetSSEHeaders(c.Writer)

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		respond.Error(c, http.StatusInternalServerError, "streaming not supported")
		return
	}

	var assistantReply strings.Builder
	sendEvent := func(evt chat.ChatEvent) error {
		if evt.Type == "chunk" {
			assistantReply.WriteString(evt.Text)
		}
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

	if err := r.service.StreamChat(c.Request.Context(), reqBody, sendEvent, true); err != nil {
		if assistantReply.Len() == 0 {
			respond.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		_ = sendEvent(chat.ChatEvent{Type: "chunk", Text: fmt.Sprintf("\n\n**错误**: %s", err.Error())})
		return
	}

	if strings.TrimSpace(assistantReply.String()) != "" {
		_ = r.service.SaveChatMessage("assistant", assistantReply.String())
	}
}

// handleAgentConfirm 处理面板用户对危险操作的确认/拒绝。
// 操作在执行流中被挂起，此端点负责解除阻塞。
func (r *handlers) handleAgentConfirm(c *gin.Context) {
	var reqBody struct {
		ID      string `json:"id"`
		Approve bool   `json:"approve"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil || strings.TrimSpace(reqBody.ID) == "" {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	if !r.service.ResolveConfirm(reqBody.ID, reqBody.Approve) {
		respond.Error(c, http.StatusNotFound, "确认请求不存在或已过期")
		return
	}
	respond.OK(c)
}

func (r *handlers) handleAgentHistory(c *gin.Context) {
	switch c.Request.Method {
	case http.MethodGet:
		history, err := r.service.GetChatHistory(100)
		if err != nil {
			respond.Error(c, http.StatusInternalServerError, err.Error())
			return
		}
		c.JSON(http.StatusOK, history)
	case http.MethodPost:
		var reqBody struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		}
		if err := c.ShouldBindJSON(&reqBody); err != nil || strings.TrimSpace(reqBody.Role) == "" || strings.TrimSpace(reqBody.Content) == "" {
			respond.Error(c, http.StatusBadRequest, "请求参数错误")
			return
		}
		if err := r.service.SaveChatMessage(reqBody.Role, reqBody.Content); err != nil {
			respond.Error(c, http.StatusInternalServerError, err.Error())
			return
		}
		respond.OK(c)
	case http.MethodDelete:
		if err := r.service.ClearChatHistory(); err != nil {
			respond.Error(c, http.StatusInternalServerError, err.Error())
			return
		}
		respond.OK(c)
	default:
		respond.Error(c, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (r *handlers) handleAgentConfig(c *gin.Context) {
	if c.Request.Method == http.MethodGet {
		cfg := r.service.MaskedConfig()
		c.JSON(http.StatusOK, cfg)
	} else if c.Request.Method == http.MethodPost {
		var reqBody chat.Config
		if err := c.ShouldBindJSON(&reqBody); err != nil {
			respond.Error(c, http.StatusBadRequest, "请求参数错误")
			return
		}
		err := r.service.SaveConfig(reqBody)
		if err != nil {
			respond.Error(c, http.StatusInternalServerError, err.Error())
			return
		}
		respond.OK(c)
	} else {
		respond.Error(c, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (r *handlers) handleAgentModels(c *gin.Context) {
	var req struct {
		APIURL    string `json:"api_url"`
		APIFormat string `json:"api_format"`
		APIKey    string `json:"api_key"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	models, err := r.service.ListModels(c.Request.Context(), req.APIURL, req.APIFormat, req.APIKey)
	if err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"models": models})
}

func (r *handlers) handleAgentTest(c *gin.Context) {
	var req chat.Config
	if err := c.ShouldBindJSON(&req); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	reply, err := r.service.TestConnection(c.Request.Context(), req)
	if err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"reply": reply})
}
