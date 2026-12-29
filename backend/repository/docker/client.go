package docker

import (
	"context"
	"io"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/events"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/registry"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
)

// Repository Docker API 操作接口
type Repository interface {
	// === Container Operations ===
	ContainerList(ctx context.Context, opts types.ContainerListOptions) ([]types.Container, error)
	ContainerCreate(ctx context.Context, config *container.Config, host *container.HostConfig, networkingConfig *network.NetworkingConfig, platform interface{}, name string) (container.CreateResponse, error)
	ContainerStart(ctx context.Context, containerID string, opts container.StartOptions) error
	ContainerStop(ctx context.Context, containerID string, timeout *int) error
	ContainerRestart(ctx context.Context, containerID string, timeout *int) error
	ContainerRemove(ctx context.Context, containerID string, opts container.RemoveOptions) error
	ContainerInspect(ctx context.Context, containerID string) (types.ContainerJSON, error)
	ContainerLogs(ctx context.Context, containerID string, opts types.ContainerLogsOptions) (io.ReadCloser, error)
	ContainerExecCreate(ctx context.Context, containerID string, config types.ExecConfig) (types.IDResponse, error)
	ContainerExecStart(ctx context.Context, execID string, config types.ExecStartCheck) error
	ContainerExecAttach(ctx context.Context, execID string, config types.ExecStartCheck) (types.HijackedResponse, error)
	ContainerExecInspect(ctx context.Context, execID string) (types.ContainerExecInspect, error)
	ContainerExecResize(ctx context.Context, execID string, options container.ResizeOptions) error
	ContainerRename(ctx context.Context, containerID string, name string) error
	ContainerUpdate(ctx context.Context, containerID string, update container.UpdateConfig) (container.ContainerUpdateOKBody, error)
	ContainersPrune(ctx context.Context, pruneFilters filters.Args) (types.ContainersPruneReport, error)
	ContainerTop(ctx context.Context, containerID string, arguments []string) (container.ContainerTopOKBody, error)

	// === Image Operations ===
	ImageList(ctx context.Context, opts types.ImageListOptions) ([]image.Summary, error)
	ImagePull(ctx context.Context, refStr string, opts types.ImagePullOptions) (io.ReadCloser, error)
	ImageSave(ctx context.Context, imageIDs []string) (io.ReadCloser, error)
	ImageLoad(ctx context.Context, input io.Reader, quiet bool) (types.ImageLoadResponse, error)
	ImageRemove(ctx context.Context, imageID string, opts types.ImageRemoveOptions) ([]types.ImageDeleteResponseItem, error)
	ImageInspectWithRaw(ctx context.Context, imageID string) (types.ImageInspect, []byte, error)
	DistributionInspect(ctx context.Context, image, encodedRegistryAuth string) (registry.DistributionInspect, error)
	ImageHistory(ctx context.Context, imageID string) ([]image.HistoryResponseItem, error)
	ImageBuild(ctx context.Context, context_ io.Reader, opts types.ImageBuildOptions) (types.ImageBuildResponse, error)
	ImagesPrune(ctx context.Context, pruneFilters filters.Args) (types.ImagesPruneReport, error)

	// === Network Operations ===
	NetworkList(ctx context.Context, opts types.NetworkListOptions) ([]types.NetworkResource, error)
	NetworkCreate(ctx context.Context, name string, opts types.NetworkCreate) (types.NetworkCreateResponse, error)
	NetworkRemove(ctx context.Context, networkID string) error
	NetworkInspect(ctx context.Context, networkID string, opts types.NetworkInspectOptions) (types.NetworkResource, error)
	NetworkConnect(ctx context.Context, networkID, containerID string, config *network.EndpointSettings) error
	NetworkDisconnect(ctx context.Context, networkID, containerID string, force bool) error
	NetworksPrune(ctx context.Context, pruneFilters filters.Args) (types.NetworksPruneReport, error)

	// === Volume Operations ===
	VolumeList(ctx context.Context, opts volume.ListOptions) (volume.ListResponse, error)
	VolumeCreate(ctx context.Context, opts volume.CreateOptions) (volume.Volume, error)
	VolumeRemove(ctx context.Context, volumeID string, force bool) error
	VolumesPrune(ctx context.Context, opts filters.Args) (types.VolumesPruneReport, error)
	VolumeInspect(ctx context.Context, volumeID string) (volume.Volume, error)

	// === System Operations ===
	Ping(ctx context.Context) (types.Ping, error)
	Info(ctx context.Context) (types.Info, error)
	ServerVersion(ctx context.Context) (types.Version, error)
	DiskUsage(ctx context.Context, opts types.DiskUsageOptions) (types.DiskUsage, error)
	BuildCachePrune(ctx context.Context, opts types.BuildCachePruneOptions) (*types.BuildCachePruneReport, error)
	Events(ctx context.Context, opts types.EventsOptions) (<-chan events.Message, <-chan error)

	// === Container File Operations ===
	ContainerStats(ctx context.Context, containerID string, stream bool) (types.ContainerStats, error)
	CopyToContainer(ctx context.Context, containerID, dstPath string, content io.Reader, opts types.CopyToContainerOptions) error
	CopyFromContainer(ctx context.Context, containerID, srcPath string) (io.ReadCloser, types.ContainerPathStat, error)
}

// Client 实现 Repository
type Client struct {
	client *client.Client
}

// New 创建 Docker 仓库实例
func New(cli *client.Client) *Client {
	return &Client{client: cli}
}

// === Container Operations ===

func (r *Client) ContainerList(ctx context.Context, opts types.ContainerListOptions) ([]types.Container, error) {
	return r.client.ContainerList(ctx, opts)
}

func (r *Client) ContainerCreate(ctx context.Context, config *container.Config, host *container.HostConfig, networkingConfig *network.NetworkingConfig, platform interface{}, name string) (container.CreateResponse, error) {
	return r.client.ContainerCreate(ctx, config, host, networkingConfig, nil, name)
}

func (r *Client) ContainerStart(ctx context.Context, containerID string, opts container.StartOptions) error {
	return r.client.ContainerStart(ctx, containerID, opts)
}

func (r *Client) ContainerStop(ctx context.Context, containerID string, timeout *int) error {
	return r.client.ContainerStop(ctx, containerID, container.StopOptions{Timeout: timeout})
}

func (r *Client) ContainerRestart(ctx context.Context, containerID string, timeout *int) error {
	return r.client.ContainerRestart(ctx, containerID, container.StopOptions{Timeout: timeout})
}

func (r *Client) ContainerRemove(ctx context.Context, containerID string, opts container.RemoveOptions) error {
	return r.client.ContainerRemove(ctx, containerID, opts)
}

func (r *Client) ContainerInspect(ctx context.Context, containerID string) (types.ContainerJSON, error) {
	return r.client.ContainerInspect(ctx, containerID)
}

func (r *Client) ContainerLogs(ctx context.Context, containerID string, opts types.ContainerLogsOptions) (io.ReadCloser, error) {
	return r.client.ContainerLogs(ctx, containerID, opts)
}

func (r *Client) ContainerExecCreate(ctx context.Context, containerID string, config types.ExecConfig) (types.IDResponse, error) {
	return r.client.ContainerExecCreate(ctx, containerID, config)
}

func (r *Client) ContainerExecStart(ctx context.Context, execID string, config types.ExecStartCheck) error {
	return r.client.ContainerExecStart(ctx, execID, config)
}

func (r *Client) ContainerExecAttach(ctx context.Context, execID string, config types.ExecStartCheck) (types.HijackedResponse, error) {
	return r.client.ContainerExecAttach(ctx, execID, config)
}

func (r *Client) ContainerExecInspect(ctx context.Context, execID string) (types.ContainerExecInspect, error) {
	return r.client.ContainerExecInspect(ctx, execID)
}

func (r *Client) ContainerExecResize(ctx context.Context, execID string, options container.ResizeOptions) error {
	return r.client.ContainerExecResize(ctx, execID, options)
}

func (r *Client) ContainersPrune(ctx context.Context, pruneFilters filters.Args) (types.ContainersPruneReport, error) {
	return r.client.ContainersPrune(ctx, pruneFilters)
}

func (r *Client) ContainerRename(ctx context.Context, containerID string, name string) error {
	return r.client.ContainerRename(ctx, containerID, name)
}

func (r *Client) ContainerUpdate(ctx context.Context, containerID string, update container.UpdateConfig) (container.ContainerUpdateOKBody, error) {
	return r.client.ContainerUpdate(ctx, containerID, update)
}

func (r *Client) ContainerTop(ctx context.Context, containerID string, arguments []string) (container.ContainerTopOKBody, error) {
	return r.client.ContainerTop(ctx, containerID, arguments)
}

// === Image Operations ===

func (r *Client) ImageList(ctx context.Context, opts types.ImageListOptions) ([]image.Summary, error) {
	return r.client.ImageList(ctx, opts)
}

func (r *Client) ImagePull(ctx context.Context, refStr string, opts types.ImagePullOptions) (io.ReadCloser, error) {
	return r.client.ImagePull(ctx, refStr, opts)
}

func (r *Client) ImageSave(ctx context.Context, imageIDs []string) (io.ReadCloser, error) {
	return r.client.ImageSave(ctx, imageIDs)
}

func (r *Client) ImageLoad(ctx context.Context, input io.Reader, quiet bool) (types.ImageLoadResponse, error) {
	return r.client.ImageLoad(ctx, input, quiet)
}

func (r *Client) ImageRemove(ctx context.Context, imageID string, opts types.ImageRemoveOptions) ([]types.ImageDeleteResponseItem, error) {
	return r.client.ImageRemove(ctx, imageID, opts)
}

func (r *Client) ImageInspectWithRaw(ctx context.Context, imageID string) (types.ImageInspect, []byte, error) {
	return r.client.ImageInspectWithRaw(ctx, imageID)
}

func (r *Client) DistributionInspect(ctx context.Context, image, encodedRegistryAuth string) (registry.DistributionInspect, error) {
	return r.client.DistributionInspect(ctx, image, encodedRegistryAuth)
}

func (r *Client) ImageHistory(ctx context.Context, imageID string) ([]image.HistoryResponseItem, error) {
	return r.client.ImageHistory(ctx, imageID)
}

func (r *Client) ImageBuild(ctx context.Context, context_ io.Reader, opts types.ImageBuildOptions) (types.ImageBuildResponse, error) {
	return r.client.ImageBuild(ctx, context_, opts)
}

func (r *Client) ImagesPrune(ctx context.Context, pruneFilters filters.Args) (types.ImagesPruneReport, error) {
	return r.client.ImagesPrune(ctx, pruneFilters)
}

// === Network Operations ===

func (r *Client) NetworkList(ctx context.Context, opts types.NetworkListOptions) ([]types.NetworkResource, error) {
	return r.client.NetworkList(ctx, opts)
}

func (r *Client) NetworkCreate(ctx context.Context, name string, opts types.NetworkCreate) (types.NetworkCreateResponse, error) {
	return r.client.NetworkCreate(ctx, name, opts)
}

func (r *Client) NetworkRemove(ctx context.Context, networkID string) error {
	return r.client.NetworkRemove(ctx, networkID)
}

func (r *Client) NetworkInspect(ctx context.Context, networkID string, opts types.NetworkInspectOptions) (types.NetworkResource, error) {
	return r.client.NetworkInspect(ctx, networkID, opts)
}

func (r *Client) NetworkConnect(ctx context.Context, networkID, containerID string, config *network.EndpointSettings) error {
	return r.client.NetworkConnect(ctx, networkID, containerID, config)
}

func (r *Client) NetworkDisconnect(ctx context.Context, networkID, containerID string, force bool) error {
	return r.client.NetworkDisconnect(ctx, networkID, containerID, force)
}

func (r *Client) NetworksPrune(ctx context.Context, pruneFilters filters.Args) (types.NetworksPruneReport, error) {
	return r.client.NetworksPrune(ctx, pruneFilters)
}

// === Volume Operations ===

func (r *Client) VolumeList(ctx context.Context, opts volume.ListOptions) (volume.ListResponse, error) {
	return r.client.VolumeList(ctx, opts)
}

func (r *Client) VolumeCreate(ctx context.Context, opts volume.CreateOptions) (volume.Volume, error) {
	return r.client.VolumeCreate(ctx, opts)
}

func (r *Client) VolumeRemove(ctx context.Context, volumeID string, force bool) error {
	return r.client.VolumeRemove(ctx, volumeID, force)
}

func (r *Client) VolumesPrune(ctx context.Context, opts filters.Args) (types.VolumesPruneReport, error) {
	// 旧 API 默认包含命名卷。按实际协商版本判断，不能只看服务端最高版本。
	if err := r.client.NewVersionError(ctx, "1.42", "按范围清理存储卷"); err != nil {
		return types.VolumesPruneReport{}, err
	}
	return r.client.VolumesPrune(ctx, opts)
}

func (r *Client) VolumeInspect(ctx context.Context, volumeID string) (volume.Volume, error) {
	return r.client.VolumeInspect(ctx, volumeID)
}

// === System Operations ===

func (r *Client) Ping(ctx context.Context) (types.Ping, error) {
	return r.client.Ping(ctx)
}

func (r *Client) Info(ctx context.Context) (types.Info, error) {
	return r.client.Info(ctx)
}

func (r *Client) ServerVersion(ctx context.Context) (types.Version, error) {
	return r.client.ServerVersion(ctx)
}

func (r *Client) DiskUsage(ctx context.Context, opts types.DiskUsageOptions) (types.DiskUsage, error) {
	return r.client.DiskUsage(ctx, opts)
}

func (r *Client) BuildCachePrune(ctx context.Context, opts types.BuildCachePruneOptions) (*types.BuildCachePruneReport, error) {
	return r.client.BuildCachePrune(ctx, opts)
}

func (r *Client) Events(ctx context.Context, opts types.EventsOptions) (<-chan events.Message, <-chan error) {
	return r.client.Events(ctx, opts)
}

// === Container File Operations ===

func (r *Client) ContainerStats(ctx context.Context, containerID string, stream bool) (types.ContainerStats, error) {
	return r.client.ContainerStats(ctx, containerID, stream)
}

func (r *Client) CopyToContainer(ctx context.Context, containerID, dstPath string, content io.Reader, opts types.CopyToContainerOptions) error {
	return r.client.CopyToContainer(ctx, containerID, dstPath, content, opts)
}

func (r *Client) CopyFromContainer(ctx context.Context, containerID, srcPath string) (io.ReadCloser, types.ContainerPathStat, error) {
	return r.client.CopyFromContainer(ctx, containerID, srcPath)
}
