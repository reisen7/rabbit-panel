package container

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	model "rabbit-panel/model/container"
	"rabbit-panel/router/respond"
	nodes "rabbit-panel/service/node"
)

func (r *handlers) handlePortsList(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	items, err := r.app.ContainerService.ListPortMappings(ctx)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = make([]model.NodePortMapping, 0)
	}
	if nodeService := r.app.NodeService; nodeService != nil {
		nodeID := nodeService.LocalNodeID()
		nodeName := ""
		if localNode, ok := nodeService.GetNode(nodeID); ok && localNode != nil {
			nodeName = localNode.Name
		}
		if nodeName == "" {
			nodeName = nodes.LocalMasterName()
		}
		for i := range items {
			items[i].NodeID = nodeID
			items[i].NodeName = nodeName
		}
	}
	c.JSON(http.StatusOK, gin.H{"ports": items})
}
