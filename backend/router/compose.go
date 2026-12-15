package router

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"rabbit-panel/repository"
)

func (r *Router) handleComposeList(c *gin.Context) {
	projects, err := r.app.ComposeService.ListProjectsWithContext(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, projects)
}

func (r *Router) handleComposeCreate(c *gin.Context) {
	var reqBody struct {
		Name    string `json:"name"`
		Content string `json:"content"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	if err := repository.ValidateComposeProjectName(reqBody.Name); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	err := r.app.ComposeService.CreateProject(reqBody.Name, reqBody.Content)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleComposeFile(c *gin.Context) {
	name := c.Query("project")
	if c.Request.Method == http.MethodGet {
		if err := repository.ValidateComposeProjectName(name); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		content, err := r.app.ComposeService.GetProjectFile(name)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.String(http.StatusOK, content)
	} else if c.Request.Method == http.MethodPost {
		var reqBody struct {
			Project string `json:"project"`
			Content string `json:"content"`
		}
		if err := c.ShouldBindJSON(&reqBody); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
			return
		}
		targetProject := name
		if strings.TrimSpace(targetProject) == "" {
			targetProject = strings.TrimSpace(reqBody.Project)
		}
		if err := repository.ValidateComposeProjectName(targetProject); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		err := r.app.ComposeService.SaveProjectFile(targetProject, reqBody.Content)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "success"})
	}
}

func (r *Router) handleComposeSaveFile(c *gin.Context) {
	r.handleComposeFile(c)
}

func (r *Router) handleComposeAction(c *gin.Context) {
	var reqBody struct {
		Project string `json:"project"`
		Action  string `json:"action"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	// 必须在写 SSE 响应头之前校验项目名：一旦进入流式响应就无法再改状态码，
	// 非法名称应得到普通的 400 JSON 而非 SSE 流里的错误事件。
	if err := repository.ValidateComposeProjectName(reqBody.Project); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "streaming not supported"})
		return
	}

	writer := &sseLogWriter{w: c.Writer, flusher: flusher}
	err := r.app.ComposeService.ExecuteAction(c.Request.Context(), reqBody.Project, reqBody.Action, writer)
	writer.flushPending()
	if err != nil {
		fmt.Fprintf(c.Writer, "event: error\n")
		fmt.Fprintf(c.Writer, "data: %s\n\n", err.Error())
		fmt.Fprintf(c.Writer, "event: done\n")
		fmt.Fprintf(c.Writer, "data: failed\n\n")
		flusher.Flush()
		return
	}
	fmt.Fprintf(c.Writer, "event: done\n")
	fmt.Fprintf(c.Writer, "data: success\n\n")
	flusher.Flush()
}

func (r *Router) handleComposeDelete(c *gin.Context) {
	var reqBody struct {
		Project string `json:"project"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	if err := repository.ValidateComposeProjectName(reqBody.Project); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	err := r.app.ComposeService.DeleteProject(reqBody.Project)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *Router) handleComposeStatus(c *gin.Context) {
	name := c.Query("project")
	if err := repository.ValidateComposeProjectName(name); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	status, err := r.app.ComposeService.FetchProjectStatusWithContext(c.Request.Context(), name)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, status)
}
