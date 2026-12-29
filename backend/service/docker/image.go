package docker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"

	model "rabbit-panel/model/docker"
	cacherepo "rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
)

// ImageService 镜像服务
type ImageService struct {
	dockerRepo dockerrepo.Repository
	cacheRepo  cacherepo.Repository
}

// NewImageService 创建镜像服务
func NewImageService(dr dockerrepo.Repository, cr cacherepo.Repository) *ImageService {
	return &ImageService{
		dockerRepo: dr,
		cacheRepo:  cr,
	}
}

// ListImages 列出镜像
func (s *ImageService) ListImages(ctx context.Context) ([]model.ImageInfo, error) {
	if cached, _, ok := s.cacheRepo.GetImages(); ok {
		return cached, nil
	}

	return s.ListImagesForce(ctx)
}

// ListImagesForce refreshes the cached image list from Docker.
func (s *ImageService) ListImagesForce(ctx context.Context) ([]model.ImageInfo, error) {
	// 两个 docker 调用无依赖关系，并行执行减少整体延迟
	var (
		images     []image.Summary
		containers []types.Container
		imagesErr  error
		contsErr   error
		wg         sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		images, imagesErr = s.dockerRepo.ImageList(ctx, types.ImageListOptions{})
	}()
	go func() {
		defer wg.Done()
		containers, contsErr = s.dockerRepo.ContainerList(ctx, container.ListOptions{All: true})
	}()
	wg.Wait()
	if imagesErr != nil {
		return nil, imagesErr
	}
	if contsErr != nil {
		return nil, contsErr
	}

	usageMap := buildImageUsage(containers)
	result := s.convertImages(images, usageMap)
	s.cacheRepo.SetImages(result)
	return result, nil
}

// PullImage 拉取镜像并等待完成。
func (s *ImageService) PullImage(ctx context.Context, name string, opts types.ImagePullOptions) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("镜像名称不能为空")
	}
	defer s.cacheRepo.InvalidateImages()
	return dockerrepo.PullImage(ctx, s.dockerRepo, dockerrepo.PullRequest{Name: name, Options: opts})
}

var imagePullDigestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

type imagePullMessage struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Progress string `json:"progress"`
	Aux      struct {
		Digest string `json:"Digest"`
	} `json:"aux"`
	Error       string `json:"error"`
	ErrorDetail *struct {
		Message string `json:"message"`
	} `json:"errorDetail"`
}

// PullImageWithDigest 拉取镜像并返回 Docker 拉取流中报告的摘要（若存在）。
func (s *ImageService) PullImageWithDigest(ctx context.Context, name string, opts types.ImagePullOptions) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("镜像名称不能为空")
	}
	defer s.cacheRepo.InvalidateImages()
	body, err := s.dockerRepo.ImagePull(ctx, name, opts)
	if err != nil {
		return "", err
	}
	complete, digest, err := readImagePullDigestStream(body)
	if err != nil {
		return "", err
	}
	if digest != "" {
		if !imagePullDigestPattern.MatchString(digest) {
			return "", fmt.Errorf("%w: 镜像摘要无效", dockerrepo.ErrPullUnconfirmed)
		}
		return digest, nil
	}
	if complete {
		return "", nil
	}
	return "", dockerrepo.ErrPullUnconfirmed
}

func readImagePullDigestStream(body io.ReadCloser) (bool, string, error) {
	defer body.Close()
	decoder := json.NewDecoder(body)
	complete := false
	digest := ""
	for {
		var msg imagePullMessage
		err := decoder.Decode(&msg)
		if err == io.EOF {
			return complete, digest, nil
		}
		if err != nil {
			return false, "", fmt.Errorf("%w: 读取镜像拉取进度: %w", dockerrepo.ErrPullUnconfirmed, err)
		}
		if msg.ErrorDetail != nil && msg.ErrorDetail.Message != "" {
			return false, "", errors.New(msg.ErrorDetail.Message)
		}
		if msg.Error != "" {
			return false, "", errors.New(msg.Error)
		}
		if msg.ErrorDetail != nil {
			return false, "", errors.New("镜像拉取失败，Docker 未返回错误详情")
		}
		if msg.ID != "" {
			continue
		}
		for _, prefix := range []string{"Status: Downloaded newer image for ", "Status: Image is up to date for "} {
			if pulled, ok := strings.CutPrefix(msg.Status, prefix); ok && strings.TrimSpace(pulled) != "" {
				complete = true
				break
			}
		}
		if value, ok := strings.CutPrefix(msg.Status, "Digest: "); ok {
			digest = strings.TrimSpace(value)
		} else if msg.Aux.Digest != "" {
			digest = msg.Aux.Digest
		}
	}
}

// ExportImage 将镜像导出为 tar 流。
func (s *ImageService) ExportImage(ctx context.Context, ref string) (io.ReadCloser, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, fmt.Errorf("镜像名称或 ID 不能为空")
	}
	return s.dockerRepo.ImageSave(ctx, []string{ref})
}

// maxImportResponseBytes 限制 Docker 镜像导入响应流的解析体积。
const maxImportResponseBytes int64 = 4 << 20

type imageLoadMessage struct {
	Stream      string `json:"stream"`
	Status      string `json:"status"`
	Error       string `json:"error"`
	ErrorDetail struct {
		Message string `json:"message"`
	} `json:"errorDetail"`
}

// ImportImage 从 tar 流导入镜像并返回 Docker 状态消息。
func (s *ImageService) ImportImage(ctx context.Context, input io.Reader) ([]string, error) {
	if input == nil {
		return nil, fmt.Errorf("镜像文件不能为空")
	}
	defer s.cacheRepo.InvalidateImages()

	resp, err := s.dockerRepo.ImageLoad(ctx, input, false)
	if err != nil {
		return nil, err
	}
	if resp.Body == nil {
		return nil, fmt.Errorf("镜像导入响应为空")
	}
	defer resp.Body.Close()

	messages := make([]string, 0)
	limited := io.LimitReader(resp.Body, maxImportResponseBytes+1)
	reader := bufio.NewReader(limited)
	var totalBytes int64
	for {
		line, readErr := reader.ReadString('\n')
		totalBytes += int64(len(line))
		if totalBytes > maxImportResponseBytes {
			return nil, fmt.Errorf("镜像导入响应超过体积限制")
		}
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			msg, lineErr := parseImageLoadLine(trimmed)
			if lineErr != nil {
				return nil, lineErr
			}
			if msg != "" {
				messages = append(messages, msg)
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, readErr
		}
	}
	return messages, nil
}

func parseImageLoadLine(line string) (string, error) {
	var payload imageLoadMessage
	if err := json.Unmarshal([]byte(line), &payload); err != nil {
		// 非 JSON 行按 Docker 纯文本状态输出处理。
		return line, nil
	}
	if errMsg := strings.TrimSpace(payload.Error); errMsg != "" {
		return "", errors.New(errMsg)
	}
	if errMsg := strings.TrimSpace(payload.ErrorDetail.Message); errMsg != "" {
		return "", errors.New(errMsg)
	}
	if stream := strings.TrimSpace(payload.Stream); stream != "" {
		return stream, nil
	}
	return strings.TrimSpace(payload.Status), nil
}

// RemoveImage 删除镜像
func (s *ImageService) RemoveImage(ctx context.Context, id string, force bool) error {
	_, err := s.dockerRepo.ImageRemove(ctx, id, types.ImageRemoveOptions{Force: force})
	s.cacheRepo.InvalidateImages()
	return err
}

// PruneImages 清理未使用的镜像；IncludeUnused=false 时仅清理悬空（dangling）镜像。
func (s *ImageService) PruneImages(ctx context.Context, req model.ImagePruneRequest) (*model.ImagePruneResult, error) {
	opts := filters.NewArgs()
	if req.IncludeUnused {
		opts.Add("dangling", "false")
	} else {
		opts.Add("dangling", "true")
	}
	defer s.cacheRepo.InvalidateImages()
	report, err := s.dockerRepo.ImagesPrune(ctx, opts)
	if err != nil {
		return nil, err
	}
	deleted := make([]string, 0, len(report.ImagesDeleted))
	seen := make(map[string]struct{}, len(report.ImagesDeleted))
	addUnique := func(value string) {
		if value == "" {
			return
		}
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		deleted = append(deleted, value)
	}
	for _, item := range report.ImagesDeleted {
		if item.Untagged != "" {
			addUnique(item.Untagged)
		} else {
			addUnique(item.Deleted)
		}
	}
	return &model.ImagePruneResult{
		ImagesDeleted:  deleted,
		SpaceReclaimed: report.SpaceReclaimed,
	}, nil
}

// convertImages 转换 Docker 镜像类型到模型
func (s *ImageService) convertImages(images []image.Summary, usageMap map[string][]string) []model.ImageInfo {
	result := make([]model.ImageInfo, 0, len(images))
	for _, img := range images {
		// 提取标签
		var name, tag string
		if len(img.RepoTags) > 0 {
			repoTag := img.RepoTags[0]
			parts := splitLast(repoTag, ":")
			name = parts[0]
			tag = parts[1]
			if tag == "" {
				tag = "latest"
			}
		} else if len(img.RepoDigests) > 0 {
			name = "<none>"
			tag = "<none>"
		}

		// 格式化大小
		size := formatSize(img.Size)

		shortID := img.ID
		if strings.HasPrefix(shortID, "sha256:") {
			shortID = shortID[len("sha256:"):]
		}
		if len(shortID) > 12 {
			shortID = shortID[:12]
		}

		usedBy := append([]string(nil), usageMap[img.ID]...)
		if len(usedBy) == 0 {
			usedBy = append([]string(nil), usageMap[shortID]...)
		}

		result = append(result, model.ImageInfo{
			ID:          shortID,
			Name:        name,
			Tag:         tag,
			Size:        size,
			Created:     time.Unix(img.Created, 0).Format("2006-01-02 15:04:05"),
			InUse:       len(usedBy) > 0,
			UsedBy:      usedBy,
			UsedByCount: len(usedBy),
		})
	}
	return result
}

func buildImageUsage(containers []types.Container) map[string][]string {
	usageMap := make(map[string][]string)
	for _, c := range containers {
		name := c.ID
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}

		if c.ImageID != "" {
			usageMap[c.ImageID] = append(usageMap[c.ImageID], name)
			shortImageID := strings.TrimPrefix(c.ImageID, "sha256:")
			if len(shortImageID) > 12 {
				shortImageID = shortImageID[:12]
			}
			usageMap[shortImageID] = append(usageMap[shortImageID], name)
		}
		if c.Image != "" {
			usageMap[c.Image] = append(usageMap[c.Image], name)
		}
	}
	return usageMap
}

func splitLast(s, sep string) []string {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i:i+len(sep)] == sep && (i == 0 || s[i-1:i] != sep) {
			return []string{s[:i], s[i+len(sep):]}
		}
	}
	return []string{s, ""}
}

func formatSize(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := int64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}
