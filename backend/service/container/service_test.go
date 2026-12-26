package container

import (
	"testing"

	"github.com/docker/docker/api/types"
)

func TestConvertContainersDeduplicatesDualStackPortBindings(t *testing.T) {
	svc := &Service{}
	containers := []types.Container{
		{
			ID:    "1234567890ab",
			Names: []string{"/web"},
			Ports: []types.Port{
				{IP: "0.0.0.0", PublicPort: 8000, PrivatePort: 8000, Type: "tcp"},
				{IP: "::", PublicPort: 8000, PrivatePort: 8000, Type: "tcp"},
			},
		},
	}

	result := svc.convertContainers(containers)
	if len(result) != 1 {
		t.Fatalf("expected 1 container, got %d", len(result))
	}
	if result[0].Ports != "8000:8000" {
		t.Fatalf("expected deduplicated ports %q, got %q", "8000:8000", result[0].Ports)
	}
}

func TestConvertContainersPreservesDistinctPortOrder(t *testing.T) {
	svc := &Service{}
	containers := []types.Container{
		{
			ID:    "abcdef123456",
			Names: []string{"/api"},
			Ports: []types.Port{
				{PublicPort: 8080, PrivatePort: 80, Type: "tcp"},
				{PublicPort: 443, PrivatePort: 443, Type: "tcp"},
				{PublicPort: 8080, PrivatePort: 80, Type: "tcp"},
				{PublicPort: 53, PrivatePort: 53, Type: "udp"},
			},
		},
	}

	result := svc.convertContainers(containers)
	if len(result) != 1 {
		t.Fatalf("expected 1 container, got %d", len(result))
	}
	if result[0].Ports != "8080:80, 443:443, 53:53" {
		t.Fatalf("expected ordered ports %q, got %q", "8080:80, 443:443, 53:53", result[0].Ports)
	}
}

func TestConvertContainersWithoutPublicPortsHasEmptyPorts(t *testing.T) {
	svc := &Service{}
	containers := []types.Container{
		{
			ID:    "fedcba654321",
			Names: []string{"/worker"},
			Ports: []types.Port{
				{PrivatePort: 9000, Type: "tcp"},
			},
		},
		{
			ID:    "001122334455",
			Names: []string{"/idle"},
		},
	}

	result := svc.convertContainers(containers)
	if len(result) != 2 {
		t.Fatalf("expected 2 containers, got %d", len(result))
	}
	for i, info := range result {
		if info.Ports != "" {
			t.Fatalf("container %d: expected empty ports, got %q", i, info.Ports)
		}
	}
}
