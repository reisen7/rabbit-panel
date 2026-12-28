package container

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
	"github.com/gin-gonic/gin"

	"rabbit-panel/router/respond"
)

type containerProcessesResponse struct {
	Titles    []string   `json:"titles"`
	Processes [][]string `json:"processes"`
}

func (r *handlers) handleContainerProcesses(c *gin.Context) {
	id := strings.TrimSpace(c.Query("id"))
	if id == "" {
		respond.Error(c, http.StatusBadRequest, "container id is required")
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	// Never accept caller-supplied ps arguments: that would allow ps flag abuse.
	result, err := r.app.DockerRepo.ContainerTop(ctx, id, nil)
	if err != nil {
		respondContainerTopError(c, err)
		return
	}

	titles := result.Titles
	if titles == nil {
		titles = []string{}
	}
	processes := result.Processes
	if processes == nil {
		processes = [][]string{}
	}
	c.JSON(http.StatusOK, containerProcessesResponse{
		Titles:    titles,
		Processes: processes,
	})
}

func respondContainerTopError(c *gin.Context, err error) {
	if client.IsErrNotFound(err) || errdefs.IsNotFound(err) {
		respond.Error(c, http.StatusNotFound, err.Error())
		return
	}
	if errdefs.IsConflict(err) || strings.Contains(strings.ToLower(err.Error()), "is not running") {
		respond.Error(c, http.StatusConflict, err.Error())
		return
	}
	respond.Error(c, http.StatusInternalServerError, err.Error())
}
