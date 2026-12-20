package container

import (
	"fmt"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/go-connections/nat"
)

// PublishedPort is one validated host-to-container port mapping.
type PublishedPort struct {
	Host      string `json:"host"`
	Container string `json:"container"`
	port      nat.Port
}

// ParsePublishedPort validates a single numeric port on either side. Only an
// omitted protocol defaults to TCP; an explicit empty or unknown suffix is invalid.
func ParsePublishedPort(host, target string) (PublishedPort, error) {
	host, target = strings.TrimSpace(host), strings.TrimSpace(target)
	port, err := parseContainerPort(target)
	if err != nil || !validPort(host) {
		return PublishedPort{}, fmt.Errorf("无效端口映射 %q:%q", host, target)
	}
	// Keep the original protocol spelling on the Worker wire: older Workers
	// already append /tcp when the sender omits the suffix.
	return PublishedPort{Host: host, Container: target, port: port}, nil
}

// ApplyPublishedPorts adds the validated bindings to a new container config.
func ApplyPublishedPorts(config *container.Config, host *container.HostConfig, ports []PublishedPort) {
	if len(ports) == 0 {
		return
	}
	config.ExposedPorts = nat.PortSet{}
	host.PortBindings = nat.PortMap{}
	for _, p := range ports {
		config.ExposedPorts[p.port] = struct{}{}
		host.PortBindings[p.port] = append(host.PortBindings[p.port], nat.PortBinding{HostIP: "0.0.0.0", HostPort: p.Host})
	}
}
