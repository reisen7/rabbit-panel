package container

// NodePortMapping is one published container port binding on a cluster node.
// NodePortMapping avoids colliding with the request-side PortMapping type used
// by container creation and configuration editing.
type NodePortMapping struct {
	NodeID         string `json:"node_id"`
	NodeName       string `json:"node_name"`
	ContainerID    string `json:"container_id"`
	ContainerName  string `json:"container_name"`
	ContainerState string `json:"container_state"`
	Image          string `json:"image"`
	HostIP         string `json:"host_ip"`
	HostPort       uint16 `json:"host_port"`
	ContainerPort  uint16 `json:"container_port"`
	Protocol       string `json:"protocol"`
	Public         bool   `json:"public"`
}
