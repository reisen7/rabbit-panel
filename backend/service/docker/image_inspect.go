package docker

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/docker/go-connections/nat"

	model "rabbit-panel/model/docker"
)

// InspectImage returns detailed image metadata and its layer history.
func (s *ImageService) InspectImage(ctx context.Context, id string) (*model.ImageDetail, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("镜像名称或 ID 不能为空")
	}

	inspect, _, err := s.dockerRepo.ImageInspectWithRaw(ctx, id)
	if err != nil {
		return nil, err
	}
	history, err := s.dockerRepo.ImageHistory(ctx, id)
	if err != nil {
		return nil, err
	}

	detail := &model.ImageDetail{
		ID:            inspect.ID,
		RepoTags:      nonNilStrings(inspect.RepoTags),
		RepoDigests:   nonNilStrings(inspect.RepoDigests),
		Created:       inspect.Created,
		Size:          inspect.Size,
		Architecture:  inspect.Architecture,
		OS:            inspect.Os,
		Author:        inspect.Author,
		DockerVersion: inspect.DockerVersion,
		Comment:       inspect.Comment,
		Entrypoint:    []string{},
		Cmd:           []string{},
		ExposedPorts:  []string{},
		Volumes:       []string{},
		Env:           []string{},
		Labels:        map[string]string{},
		Layers:        make([]model.ImageLayer, 0, len(history)),
	}
	if cfg := inspect.Config; cfg != nil {
		detail.WorkingDir = cfg.WorkingDir
		detail.User = cfg.User
		detail.Entrypoint = nonNilStrings([]string(cfg.Entrypoint))
		detail.Cmd = nonNilStrings([]string(cfg.Cmd))
		detail.Env = nonNilStrings(cfg.Env)
		if cfg.Labels != nil {
			detail.Labels = cfg.Labels
		}
		detail.ExposedPorts = sortedPortKeys(cfg.ExposedPorts)
		detail.Volumes = sortedVolumeKeys(cfg.Volumes)
	}

	for _, layer := range history {
		detail.Layers = append(detail.Layers, model.ImageLayer{
			ID:         layer.ID,
			Created:    layer.Created,
			CreatedBy:  layer.CreatedBy,
			Size:       layer.Size,
			Comment:    layer.Comment,
			EmptyLayer: layer.Size == 0 && (layer.ID == "" || layer.ID == "<missing>"),
		})
	}
	return detail, nil
}

func nonNilStrings(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	return append([]string(nil), values...)
}

func sortedPortKeys(ports nat.PortSet) []string {
	keys := make([]string, 0, len(ports))
	for key := range ports {
		keys = append(keys, string(key))
	}
	sort.Strings(keys)
	return keys
}

func sortedVolumeKeys(volumes map[string]struct{}) []string {
	keys := make([]string, 0, len(volumes))
	for key := range volumes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
