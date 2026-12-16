package compose

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	filerepo "rabbit-panel/repository/file"
	"rabbit-panel/service/compose"
)

type handlers struct{ service *compose.Service }

func Register(api *gin.RouterGroup, svc *compose.Service) {
	r := handlers{service: svc}
	api.GET("/compose/list", r.handleComposeList)
	api.POST("/compose/create", r.handleComposeCreate)
	api.GET("/compose/file", r.handleComposeFile)
	api.POST("/compose/file", r.handleComposeFile)
	api.POST("/compose/action", r.handleComposeAction)
	api.POST("/compose/delete", r.handleComposeDelete)
	api.GET("/compose/status", r.handleComposeStatus)
	api.POST("/compose/save", r.handleComposeSaveFile)
}

func (r *handlers) handleComposeList(c *gin.Context) {
	projects, err := r.service.ListProjectsWithContext(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, projects)
}

func (r *handlers) handleComposeCreate(c *gin.Context) {
	var reqBody struct {
		Name    string `json:"name"`
		Content string `json:"content"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	if err := filerepo.ValidateComposeProjectName(reqBody.Name); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	err := r.service.CreateProject(reqBody.Name, reqBody.Content)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *handlers) handleComposeFile(c *gin.Context) {
	name := c.Query("project")
	if c.Request.Method == http.MethodGet {
		if err := filerepo.ValidateComposeProjectName(name); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		content, err := r.service.GetProjectFile(name)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.Header("Cache-Control", "private, no-store")
		c.Header("ETag", compose.FileETag(content))
		c.String(http.StatusOK, "%s", content)
	} else if c.Request.Method == http.MethodPost {
		var reqBody struct {
			Project      string  `json:"project"`
			Content      string  `json:"content"`
			BaseRevision string  `json:"base_revision"`
			BaseContent  *string `json:"base_content"`
		}
		if err := c.ShouldBindJSON(&reqBody); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
			return
		}
		targetProject := name
		if strings.TrimSpace(targetProject) == "" {
			targetProject = strings.TrimSpace(reqBody.Project)
		}
		if err := filerepo.ValidateComposeProjectName(targetProject); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		expected := c.GetHeader("If-Match")
		// Proxies can omit If-Match on writes or ETag on reads. Empty content is a valid baseline.
		if expected == "" {
			expected = reqBody.BaseRevision
		}
		if expected == "" && reqBody.BaseContent != nil {
			expected = compose.FileETag(*reqBody.BaseContent)
		}
		err := r.service.SaveProjectFile(targetProject, reqBody.Content, expected)
		if errors.Is(err, compose.ErrFileChanged) {
			c.JSON(http.StatusPreconditionFailed, gin.H{"code": "compose_changed", "error": err.Error()})
			return
		}
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.Header("ETag", compose.FileETag(reqBody.Content))
		c.JSON(http.StatusOK, gin.H{"status": "success"})
	}
}

func (r *handlers) handleComposeSaveFile(c *gin.Context) {
	r.handleComposeFile(c)
}

func (r *handlers) handleComposeAction(c *gin.Context) {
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
	if err := filerepo.ValidateComposeProjectName(reqBody.Project); err != nil {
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
	err := r.service.ExecuteAction(c.Request.Context(), reqBody.Project, reqBody.Action, writer)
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

func (r *handlers) handleComposeDelete(c *gin.Context) {
	var reqBody struct {
		Project string `json:"project"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	if err := filerepo.ValidateComposeProjectName(reqBody.Project); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	err := r.service.DeleteProject(reqBody.Project)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *handlers) handleComposeStatus(c *gin.Context) {
	name := c.Query("project")
	if err := filerepo.ValidateComposeProjectName(name); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	status, err := r.service.FetchProjectStatusWithContext(c.Request.Context(), name)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, status)
}
