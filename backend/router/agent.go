package router

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"rabbit-panel/model"
	"rabbit-panel/service"
)

func (r *Router) handleAgentChat(c *gin.Context) {
	var reqBody model.AgentChatRequest
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	// 前置校验智能体开关与配置：未启用/配置不完整时直接返回明确 JSON 错误，
	// 不污染聊天历史，也不先写入 text/event-stream 头导致前端误判。
	cfg := r.app.AgentService.GetConfig()
	if !cfg.Enabled {
		c.JSON(http.StatusBadRequest, gin.H{"error": "agent is disabled"})
		return
	}
	if strings.TrimSpace(cfg.APIURL) == "" || strings.TrimSpace(cfg.APIKey) == "" || strings.TrimSpace(cfg.Model) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "agent config is incomplete"})
		return
	}

	// Save user message
	_ = r.app.AgentService.SaveChatMessage("user", reqBody.Message)

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "streaming not supported"})
		return
	}

	var assistantReply strings.Builder
	sendEvent := func(evt service.ChatEvent) error {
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

	if err := r.app.AgentService.StreamChat(c.Request.Context(), reqBody, sendEvent, true); err != nil {
		if assistantReply.Len() == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		_ = sendEvent(service.ChatEvent{Type: "chunk", Text: fmt.Sprintf("\n\n**错误**: %s", err.Error())})
		return
	}

	if strings.TrimSpace(assistantReply.String()) != "" {
		_ = r.app.AgentService.SaveChatMessage("assistant", assistantReply.String())
	}
}

// handleAgentConfirm 处理面板用户对危险操作的确认/拒绝。
// 操作在执行流中被挂起，此端点负责解除阻塞。
func (r *Router) handleAgentConfirm(c *gin.Context) {
	var reqBody struct {
		ID      string `json:"id"`
		Approve bool   `json:"approve"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil || strings.TrimSpace(reqBody.ID) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	if !r.app.AgentService.ResolveConfirm(reqBody.ID, reqBody.Approve) {
		c.JSON(http.StatusNotFound, gin.H{"error": "确认请求不存在或已过期"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleAgentHistory(c *gin.Context) {
	switch c.Request.Method {
	case http.MethodGet:
		history, err := r.app.AgentService.GetChatHistory(100)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, history)
	case http.MethodPost:
		var reqBody struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		}
		if err := c.ShouldBindJSON(&reqBody); err != nil || strings.TrimSpace(reqBody.Role) == "" || strings.TrimSpace(reqBody.Content) == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
			return
		}
		if err := r.app.AgentService.SaveChatMessage(reqBody.Role, reqBody.Content); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "success"})
	case http.MethodDelete:
		if err := r.app.AgentService.ClearChatHistory(); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "success"})
	default:
		c.JSON(http.StatusMethodNotAllowed, gin.H{"error": "method not allowed"})
	}
}

func (r *Router) handleAgentConfig(c *gin.Context) {
	if c.Request.Method == http.MethodGet {
		cfg := r.app.AgentService.MaskedConfig()
		c.JSON(http.StatusOK, cfg)
	} else if c.Request.Method == http.MethodPost {
		var reqBody service.AgentConfig
		if err := c.ShouldBindJSON(&reqBody); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
			return
		}
		err := r.app.AgentService.SaveConfig(reqBody)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "success"})
	} else {
		c.JSON(http.StatusMethodNotAllowed, gin.H{"error": "method not allowed"})
	}
}

func (r *Router) handleAgentModels(c *gin.Context) {
	var req struct {
		APIURL    string `json:"api_url"`
		APIFormat string `json:"api_format"`
		APIKey    string `json:"api_key"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	models, err := r.app.AgentService.ListModels(c.Request.Context(), req.APIURL, req.APIFormat, req.APIKey)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"models": models})
}

func (r *Router) handleAgentTest(c *gin.Context) {
	var req service.AgentConfig
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	reply, err := r.app.AgentService.TestConnection(c.Request.Context(), req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"reply": reply})
}
