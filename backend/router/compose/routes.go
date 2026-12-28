package compose

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	filerepo "rabbit-panel/repository/file"
	"rabbit-panel/router/respond"
	"rabbit-panel/router/stream"
	"rabbit-panel/service/compose"
)

type handlers struct{ service *compose.Service }

func Register(api *gin.RouterGroup, svc *compose.Service) {
	r := handlers{service: svc}
	api.GET("/compose/list", r.handleComposeList)
	api.POST("/compose/create", r.handleComposeCreate)
	api.POST("/compose/create-exclusive", r.handleCreateComposeExclusive)
	api.GET("/compose/file", r.handleComposeFile)
	api.POST("/compose/file", r.handleComposeFile)
	api.GET("/compose/env", r.handleComposeEnvFile)
	api.POST("/compose/env", r.handleComposeEnvFile)
	api.POST("/compose/action", r.handleComposeAction)
	api.GET("/compose/action/status", r.handleComposeActionStatus)
	api.POST("/compose/delete", r.handleComposeDelete)
	api.GET("/compose/status", r.handleComposeStatus)
	api.POST("/compose/save", r.handleComposeSaveFile)
	api.GET("/compose/logs", r.handleComposeLogs)
}

func (r *handlers) handleComposeList(c *gin.Context) {
	projects, err := r.service.ListProjectsWithContext(c.Request.Context())
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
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
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	if err := filerepo.ValidateComposeProjectName(reqBody.Name); err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	err := r.service.CreateProject(reqBody.Name, reqBody.Content)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	respond.OK(c)
}

func (r *handlers) handleCreateComposeExclusive(c *gin.Context) {
	var reqBody struct {
		Name    string `json:"name"`
		Content string `json:"content"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	if err := filerepo.ValidateComposeProjectName(reqBody.Name); err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	err := r.service.CreateProjectExclusive(reqBody.Name, reqBody.Content)
	if errors.Is(err, compose.ErrProjectExists) {
		c.JSON(http.StatusConflict, gin.H{
			"code":  "compose_project_exists",
			"error": "Compose project already exists",
		})
		return
	}
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success", "created": true})
}

func (r *handlers) handleComposeFile(c *gin.Context) {
	name := c.Query("project")
	if c.Request.Method == http.MethodGet {
		if err := filerepo.ValidateComposeProjectName(name); err != nil {
			respond.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		content, err := r.service.GetProjectFile(name)
		if err != nil {
			respond.Error(c, http.StatusInternalServerError, err.Error())
			return
		}
		revision := compose.FileETag(content)
		c.Header("Cache-Control", "private, no-store")
		c.Header("ETag", revision)
		// Custom headers survive proxy gzip, which may weaken or strip ETag.
		c.Header("X-Compose-Revision", revision)
		c.String(http.StatusOK, "%s", content)
	} else if c.Request.Method == http.MethodPost {
		var reqBody struct {
			Project      string  `json:"project"`
			Content      string  `json:"content"`
			BaseRevision *string `json:"base_revision"`
			BaseContent  *string `json:"base_content"`
		}
		if err := c.ShouldBindJSON(&reqBody); err != nil {
			respond.Error(c, http.StatusBadRequest, "请求参数错误")
			return
		}
		targetProject := name
		if strings.TrimSpace(targetProject) == "" {
			targetProject = strings.TrimSpace(reqBody.Project)
		}
		if err := filerepo.ValidateComposeProjectName(targetProject); err != nil {
			respond.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		expected, invalidPrecondition := resolveExpectedRevision(
			c.Request.Header.Values("If-Match"),
			reqBody.BaseRevision,
			reqBody.BaseContent,
		)
		if invalidPrecondition {
			c.JSON(http.StatusPreconditionFailed, gin.H{"code": "compose_changed", "error": compose.ErrFileChanged.Error()})
			return
		}
		err := r.service.SaveProjectFile(targetProject, reqBody.Content, expected)
		if errors.Is(err, compose.ErrFileChanged) {
			c.JSON(http.StatusPreconditionFailed, gin.H{"code": "compose_changed", "error": err.Error()})
			return
		}
		if err != nil {
			respond.Error(c, http.StatusInternalServerError, err.Error())
			return
		}
		revision := compose.FileETag(reqBody.Content)
		c.Header("ETag", revision)
		c.Header("X-Compose-Revision", revision)
		c.JSON(http.StatusOK, struct {
			Status   string `json:"status"`
			Revision string `json:"revision"`
		}{Status: "success", Revision: revision})
	}
}

// resolveExpectedRevision distinguishes omitted preconditions (legacy clients)
// from explicitly supplied blank or conflicting preconditions (rejected with 412).
func resolveExpectedRevision(ifMatchHeaders []string, baseRevision, baseContent *string) (string, bool) {
	var nonEmptyHeaders []string
	for _, raw := range ifMatchHeaders {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			nonEmptyHeaders = append(nonEmptyHeaders, trimmed)
		}
	}
	if len(nonEmptyHeaders) > 1 {
		return "", true
	}
	expected := ""
	if len(nonEmptyHeaders) == 1 {
		expected = nonEmptyHeaders[0]
	}
	// Proxies can omit If-Match on writes or ETag on reads. Empty content is a valid baseline.
	if expected == "" && baseRevision != nil {
		expected = strings.TrimSpace(*baseRevision)
	}
	if expected == "" && baseContent != nil {
		expected = compose.FileETag(*baseContent)
	}
	if expected == "" && (len(ifMatchHeaders) > 0 || baseRevision != nil) {
		return "", true
	}
	return expected, false
}

func (r *handlers) handleComposeSaveFile(c *gin.Context) {
	r.handleComposeFile(c)
}

const maxComposeEnvBodyBytes = 1 << 20

func (r *handlers) handleComposeEnvFile(c *gin.Context) {
	if c.Request.Method == http.MethodGet {
		r.handleComposeEnvRead(c)
		return
	}
	if c.Request.Method == http.MethodPost {
		r.handleComposeEnvSave(c)
	}
}

func (r *handlers) handleComposeEnvRead(c *gin.Context) {
	name := c.Query("project")
	if err := filerepo.ValidateComposeProjectName(name); err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if !r.service.ProjectExists(name) {
		respond.Error(c, http.StatusNotFound, "Compose project not found")
		return
	}
	content, exists, err := r.service.GetProjectEnvFile(name)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	revision := compose.EnvFileETag(content, exists)
	setComposeRevisionHeaders(c, revision)
	c.JSON(http.StatusOK, struct {
		Content  string `json:"content"`
		Exists   bool   `json:"exists"`
		Revision string `json:"revision"`
	}{Content: content, Exists: exists, Revision: revision})
}

func (r *handlers) handleComposeEnvSave(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxComposeEnvBodyBytes)
	var reqBody struct {
		Project      string  `json:"project"`
		Content      string  `json:"content"`
		BaseRevision *string `json:"base_revision"`
		BaseContent  *string `json:"base_content"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	if err := filerepo.ValidateComposeProjectName(reqBody.Project); err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	expected, invalidPrecondition := resolveExpectedRevision(
		c.Request.Header.Values("If-Match"),
		reqBody.BaseRevision,
		reqBody.BaseContent,
	)
	if invalidPrecondition {
		c.JSON(http.StatusPreconditionFailed, gin.H{"code": "compose_changed", "error": compose.ErrFileChanged.Error()})
		return
	}
	err := r.service.SaveProjectEnvFile(reqBody.Project, reqBody.Content, expected)
	if errors.Is(err, compose.ErrFileChanged) {
		c.JSON(http.StatusPreconditionFailed, gin.H{"code": "compose_changed", "error": err.Error()})
		return
	}
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	revision := compose.EnvFileETag(reqBody.Content, true)
	setComposeRevisionHeaders(c, revision)
	c.JSON(http.StatusOK, struct {
		Status   string `json:"status"`
		Revision string `json:"revision"`
	}{Status: "success", Revision: revision})
}

func setComposeRevisionHeaders(c *gin.Context, revision string) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("ETag", revision)
	// Custom headers survive proxy gzip, which may weaken or strip ETag.
	c.Header("X-Compose-Revision", revision)
}

func (r *handlers) handleComposeAction(c *gin.Context) {
	var reqBody struct {
		Project string `json:"project"`
		Action  string `json:"action"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	// 必须在写 SSE 响应头之前校验项目名：一旦进入流式响应就无法再改状态码，
	// 非法名称应得到普通的 400 JSON 而非 SSE 流里的错误事件。
	if err := filerepo.ValidateComposeProjectName(reqBody.Project); err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	if reqBody.Action == "logs" {
		r.handleComposeActionLogs(c, reqBody.Project, reqBody.Action)
		return
	}

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		respond.Error(c, http.StatusInternalServerError, "streaming not supported")
		return
	}
	sub, err := r.service.StartMutatingAction(reqBody.Project, reqBody.Action)
	if err != nil {
		switch {
		case errors.Is(err, compose.ErrInvalidAction):
			respond.Error(c, http.StatusBadRequest, err.Error())
		case errors.Is(err, compose.ErrActionRunning):
			respond.Error(c, http.StatusConflict, err.Error())
		default:
			respond.Error(c, http.StatusInternalServerError, err.Error())
		}
		return
	}

	c.Header("X-Compose-Task-Id", sub.TaskID())
	stream.SetSSEHeaders(c.Writer)
	fmt.Fprintf(c.Writer, "event: task\n")
	fmt.Fprintf(c.Writer, "data: %s\n\n", sub.TaskID())
	flusher.Flush()

	status, finalErr, disconnected := sub.Stream(c.Request.Context(), func(line string) {
		fmt.Fprintf(c.Writer, "event: log\n")
		fmt.Fprintf(c.Writer, "data: %s\n\n", sanitizeSSEData(line))
		flusher.Flush()
	})
	if disconnected {
		return
	}
	if status == "failed" {
		fmt.Fprintf(c.Writer, "event: error\n")
		fmt.Fprintf(c.Writer, "data: %s\n\n", sanitizeSSEData(finalErr))
		fmt.Fprintf(c.Writer, "event: done\n")
		fmt.Fprintf(c.Writer, "data: failed\n\n")
		flusher.Flush()
		return
	}
	fmt.Fprintf(c.Writer, "event: done\n")
	fmt.Fprintf(c.Writer, "data: success\n\n")
	flusher.Flush()
}

func (r *handlers) handleComposeActionLogs(c *gin.Context, project, action string) {
	stream.SetSSEHeaders(c.Writer)

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		respond.Error(c, http.StatusInternalServerError, "streaming not supported")
		return
	}

	writer := &sseLogWriter{w: c.Writer, flusher: flusher}
	err := r.service.ExecuteAction(c.Request.Context(), project, action, writer)
	writer.flushPending()
	if err != nil {
		fmt.Fprintf(c.Writer, "event: error\n")
		fmt.Fprintf(c.Writer, "data: %s\n\n", sanitizeSSEData(err.Error()))
		fmt.Fprintf(c.Writer, "event: done\n")
		fmt.Fprintf(c.Writer, "data: failed\n\n")
		flusher.Flush()
		return
	}
	fmt.Fprintf(c.Writer, "event: done\n")
	fmt.Fprintf(c.Writer, "data: success\n\n")
	flusher.Flush()
}

func sanitizeSSEData(text string) string {
	text = strings.ReplaceAll(text, "\r\n", " ")
	text = strings.ReplaceAll(text, "\n", " ")
	text = strings.ReplaceAll(text, "\r", " ")
	return strings.TrimSpace(text)
}

func (r *handlers) handleComposeActionStatus(c *gin.Context) {
	name := c.Query("project")
	if err := filerepo.ValidateComposeProjectName(name); err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	state, err := r.service.GetActionStatus(name)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, state)
}

func (r *handlers) handleComposeDelete(c *gin.Context) {
	var reqBody struct {
		Project string `json:"project"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	if err := filerepo.ValidateComposeProjectName(reqBody.Project); err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	err := r.service.DeleteProject(reqBody.Project)
	if err != nil {
		if errors.Is(err, compose.ErrActionRunning) {
			respond.Error(c, http.StatusConflict, err.Error())
			return
		}
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	respond.OK(c)
}

func (r *handlers) handleComposeStatus(c *gin.Context) {
	name := c.Query("project")
	if err := filerepo.ValidateComposeProjectName(name); err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	status, err := r.service.FetchProjectStatusWithContext(c.Request.Context(), name)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, status)
}
