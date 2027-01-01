package container

import (
	"context"
	"sort"
	"strings"

	"github.com/docker/docker/api/types/container"

	model "rabbit-panel/model/container"
)

type portMappingKey struct {
	containerID   string
	hostIP        string
	hostPort      uint16
	containerPort uint16
	protocol      string
}

// ListPortMappings returns published port bindings for every local container.
func (s *Service) ListPortMappings(ctx context.Context) ([]model.NodePortMapping, error) {
	containers, err := s.dockerRepo.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		return nil, err
	}

	result := make([]model.NodePortMapping, 0)
	seen := make(map[portMappingKey]struct{})
	for _, c := range containers {
		containerID := c.ID
		if len(containerID) > 12 {
			containerID = containerID[:12]
		}
		containerName := ""
		if len(c.Names) > 0 {
			containerName = strings.TrimPrefix(c.Names[0], "/")
		}
		if containerName == "" {
			containerName = containerID
		}
		for _, p := range c.Ports {
			if p.PublicPort == 0 {
				continue
			}
			hostIP := strings.TrimSpace(p.IP)
			protocol := strings.ToLower(strings.TrimSpace(p.Type))
			if protocol == "" {
				protocol = "tcp"
			}
			key := portMappingKey{
				containerID:   containerID,
				hostIP:        hostIP,
				hostPort:      p.PublicPort,
				containerPort: p.PrivatePort,
				protocol:      protocol,
			}
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			result = append(result, model.NodePortMapping{
				ContainerID:    containerID,
				ContainerName:  containerName,
				ContainerState: c.State,
				Image:          c.Image,
				HostIP:         hostIP,
				HostPort:       p.PublicPort,
				ContainerPort:  p.PrivatePort,
				Protocol:       protocol,
				Public:         hostIP == "" || hostIP == "0.0.0.0" || hostIP == "::",
			})
		}
	}

	sort.Slice(result, func(i, j int) bool {
		a, b := result[i], result[j]
		if a.HostPort != b.HostPort {
			return a.HostPort < b.HostPort
		}
		if a.Protocol != b.Protocol {
			return a.Protocol < b.Protocol
		}
		if a.ContainerName != b.ContainerName {
			return a.ContainerName < b.ContainerName
		}
		if a.HostIP != b.HostIP {
			return a.HostIP < b.HostIP
		}
		if a.ContainerPort != b.ContainerPort {
			return a.ContainerPort < b.ContainerPort
		}
		return a.ContainerID < b.ContainerID
	})
	return result, nil
}
