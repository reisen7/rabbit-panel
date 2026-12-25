package container

import (
	"context"
	"errors"
	"strings"
)

var (
	// ErrPanelContainerProtected blocks destructive batch actions from targeting Rabbit Panel itself.
	ErrPanelContainerProtected = errors.New("Panel container is protected")
	// ErrContainerIdentityMismatch rejects a batch action whose requested reference does not match the inspected container ID.
	ErrContainerIdentityMismatch = errors.New("container identity mismatch")
)

// IsBatchProtectedAction reports whether a batch action must verify the target
// container before mutating it.
func IsBatchProtectedAction(action string) bool {
	switch action {
	case "stop", "restart", "remove":
		return true
	default:
		return false
	}
}

// VerifyBatchActionTarget inspects the requested container for a guarded batch
// action, rejects panel self-targeting before any mutation, and returns the
// verified full container ID so callers use one canonical target.
func (s *Service) VerifyBatchActionTarget(ctx context.Context, containerID, action string) (string, error) {
	if !IsBatchProtectedAction(action) {
		return containerID, nil
	}
	inspect, err := s.InspectContainer(ctx, containerID)
	if err != nil {
		return "", err
	}
	if inspect.ContainerJSONBase == nil || inspect.ID == "" || !matchesContainerID(inspect.ID, containerID) {
		return "", ErrContainerIdentityMismatch
	}
	if IsPanel(inspect) {
		return "", ErrPanelContainerProtected
	}
	return inspect.ID, nil
}

func matchesContainerID(fullID, requestedID string) bool {
	if fullID == "" || requestedID == "" {
		return false
	}
	return fullID == requestedID || strings.HasPrefix(fullID, requestedID)
}
