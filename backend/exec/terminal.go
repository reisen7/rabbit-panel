package exec

import (
	"bytes"
	"context"
	"io"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"

	dockerrepo "rabbit-panel/repository/docker"
)

// TerminalService 终端服务
type TerminalService struct {
	dockerRepo dockerrepo.Repository
}

// NewTerminalService 创建终端服务
func NewTerminalService(dr dockerrepo.Repository) *TerminalService {
	return &TerminalService{dockerRepo: dr}
}

// ExecCommand 在容器中执行命令
func (s *TerminalService) ExecCommand(ctx context.Context, containerID string, cmd []string) (string, int, error) {
	// Create exec
	execConfig := types.ExecConfig{
		AttachStdout: true,
		AttachStderr: true,
		Cmd:          cmd,
	}

	execID, err := s.dockerRepo.ContainerExecCreate(ctx, containerID, execConfig)
	if err != nil {
		return "", -1, err
	}

	resp, err := s.dockerRepo.ContainerExecAttach(ctx, execID.ID, types.ExecStartCheck{})
	if err != nil {
		return "", -1, err
	}
	defer resp.Close()

	var stdout, stderr bytes.Buffer
	_, copyErr := stdcopy.StdCopy(&stdout, &stderr, resp.Reader)
	if copyErr != nil && copyErr != io.EOF {
		return "", -1, copyErr
	}

	// Wait for completion
	inspect, err := s.dockerRepo.ContainerExecInspect(ctx, execID.ID)
	if err != nil {
		return "", -1, err
	}

	output := stdout.String()
	if stderr.Len() > 0 {
		if output != "" {
			output += "\n"
		}
		output += stderr.String()
	}

	return output, inspect.ExitCode, nil
}

// GetContainerFile 获取容器文件内容
func (s *TerminalService) GetContainerFile(ctx context.Context, containerID, path string) (io.ReadCloser, types.ContainerPathStat, error) {
	return s.dockerRepo.CopyFromContainer(ctx, containerID, path)
}

// PutContainerFile 上传文件到容器
func (s *TerminalService) PutContainerFile(ctx context.Context, containerID, path string, content io.Reader) error {
	return s.dockerRepo.CopyToContainer(ctx, containerID, path, content, types.CopyToContainerOptions{})
}

// GetContainerInspect 获取容器详情
func (s *TerminalService) GetContainerInspect(ctx context.Context, containerID string) (types.ContainerJSON, error) {
	return s.dockerRepo.ContainerInspect(ctx, containerID)
}

// UpdateContainer 更新容器配置
func (s *TerminalService) UpdateContainer(ctx context.Context, containerID string, mem int64, cpus float64, restart string) error {
	resources := &container.Resources{}
	if mem > 0 {
		resources.Memory = mem * 1024 * 1024
		resources.MemorySwap = resources.Memory * 2
	}
	if cpus > 0 {
		resources.CPUPeriod = 100000
		resources.CPUQuota = int64(cpus * 100000)
	}

	updateConfig := container.UpdateConfig{
		Resources: *resources,
	}
	if restart != "" {
		updateConfig.RestartPolicy = container.RestartPolicy{
			Name: container.RestartPolicyMode(restart),
		}
	}

	_, err := s.dockerRepo.ContainerUpdate(ctx, containerID, updateConfig)
	return err
}

// RenameContainer 重命名容器
func (s *TerminalService) RenameContainer(ctx context.Context, containerID, newName string) error {
	return s.dockerRepo.ContainerRename(ctx, containerID, newName)
}

// CopyWithProgress 复制数据并显示进度
func CopyWithProgress(dst io.Writer, src io.Reader) (int64, error) {
	return io.Copy(dst, src)
}

// stdcopy wrapper for tar stream handling
var _ = stdcopy.StdCopy // Ensure stdcopy is used
