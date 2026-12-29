package container

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/registry"

	model "rabbit-panel/model/container"
	dockerservice "rabbit-panel/service/docker"
)

const (
	updateStatusUpdateAvailable = "update_available"
	updateStatusUpToDate        = "up_to_date"
	updateStatusSkipped         = "skipped"
	updateStatusError           = "error"

	updateReasonLocalImage   = "local_image"
	updateReasonPinnedDigest = "pinned_digest"
	updateReasonInvalidRef   = "invalid_ref"

	imageUpdateCacheTTL                = 5 * time.Minute
	imageUpdateCacheMaxEntries         = 500
	maxContainerUpdateScan             = 100
	maxImageUpdateWorkers              = 4
	distributionInspectTimeout         = 15 * time.Second
	dockerInfoTimeout                  = 3 * time.Second
	dockerHubMirrorInfoTTL             = time.Minute
	platformDigestResolveTimeout       = 4 * time.Second
	maxRegistryTokenBytes        int64 = 64 << 10
	maxRegistryIndexBytes        int64 = 512 << 10
	maxRegistryRedirects               = 3

	defaultDockerHubMirror = "docker.1ms.run"
)

// ErrContainerNotFound is returned when a single-container update check targets a missing container.
var ErrContainerNotFound = errors.New("容器不存在")

var errDockerHubCredentialMirrorIsolation = errors.New("Docker Hub credentials are not forwarded when registry mirrors are configured or cannot be verified")

var (
	imageDigestPattern   = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	repositoryPattern    = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*(/[a-z0-9]+([._-][a-z0-9]+)*)*$`)
	tagPattern           = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)
	registryHostPattern  = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]*[a-z0-9])?(:[0-9]{1,5})?$`)
	manifestAcceptHeader = strings.Join([]string{
		"application/vnd.oci.image.index.v1+json",
		"application/vnd.docker.distribution.manifest.list.v2+json",
		"application/vnd.oci.image.manifest.v1+json",
		"application/vnd.docker.distribution.manifest.v2+json",
	}, ", ")
)

type registryImageRef struct {
	host         string
	repository   string
	tag          string
	pinnedDigest bool
}

func (r registryImageRef) cacheKey() string {
	return r.host + "/" + r.repository + ":" + r.tag
}

// ValidateUpgradeImageRef checks that a container image is a pullable tagged reference.
func ValidateUpgradeImageRef(raw string) error {
	ref, err := parseRegistryImageRef(raw)
	if err != nil {
		return err
	}
	if ref.pinnedDigest {
		return errors.New("镜像固定了摘要，无法自动升级")
	}
	return nil
}

func parseRegistryImageRef(raw string) (registryImageRef, error) {
	if raw == "" {
		return registryImageRef{}, errors.New("镜像引用为空")
	}
	if raw != strings.TrimSpace(raw) {
		return registryImageRef{}, errors.New("镜像引用包含空白字符")
	}
	for _, r := range raw {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return registryImageRef{}, errors.New("镜像引用包含非法字符")
		}
	}
	if strings.ContainsAny(raw, "?#") || strings.Contains(raw, "..") {
		return registryImageRef{}, errors.New("镜像引用包含非法字符")
	}
	if strings.HasPrefix(strings.ToLower(raw), "sha256:") {
		return registryImageRef{}, errors.New("镜像引用不能是镜像 ID")
	}
	pinnedDigest := false
	name := raw
	if at := strings.Index(raw, "@"); at >= 0 {
		if at == 0 || !strings.HasPrefix(raw[at:], "@sha256:") || len(raw[at+len("@sha256:"):]) == 0 {
			return registryImageRef{}, errors.New("不支持的镜像摘要引用")
		}
		pinnedDigest = true
		name = raw[:at]
	}

	registry := ""
	if slash := strings.Index(name, "/"); slash >= 0 {
		first := name[:slash]
		if strings.EqualFold(first, "localhost") || strings.Contains(first, ".") || strings.Contains(first, ":") {
			registry = first
			name = name[slash+1:]
		}
	}
	if name == "" {
		return registryImageRef{}, errors.New("镜像引用缺少仓库名")
	}
	if registry == "" {
		registry = "registry-1.docker.io"
	} else {
		registry = strings.ToLower(registry)
		if registry == "docker.io" || registry == "index.docker.io" {
			registry = "registry-1.docker.io"
		}
	}
	if !registryHostPattern.MatchString(registry) || !validRegistryHostPort(registry) {
		return registryImageRef{}, errors.New("镜像仓库地址无效")
	}

	repo := name
	tag := "latest"
	if colon := strings.LastIndex(name, ":"); colon > strings.LastIndex(name, "/") {
		repo = name[:colon]
		tag = name[colon+1:]
	}
	if registry == "registry-1.docker.io" && !strings.Contains(repo, "/") {
		repo = "library/" + repo
	}
	if !repositoryPattern.MatchString(repo) {
		return registryImageRef{}, errors.New("镜像仓库名无效")
	}
	if !tagPattern.MatchString(tag) {
		return registryImageRef{}, errors.New("镜像标签无效")
	}
	return registryImageRef{host: registry, repository: repo, tag: tag, pinnedDigest: pinnedDigest}, nil
}

// HasMatchingRepoDigest reports whether the local image carries a repo digest
// for the same normalized registry and repository as imageRef.
func HasMatchingRepoDigest(repoDigests []string, imageRef string) bool {
	ref, err := parseRegistryImageRef(imageRef)
	if err != nil || ref.pinnedDigest {
		return false
	}
	for _, entry := range repoDigests {
		entry = strings.TrimSpace(entry)
		if entry == "" || !strings.Contains(entry, "@") {
			continue
		}
		digestRef, err := parseRegistryImageRef(entry)
		if err != nil || !digestRef.pinnedDigest {
			continue
		}
		if digestRef.host == ref.host && digestRef.repository == ref.repository {
			return true
		}
	}
	return false
}

// DigestReference converts a tagged image reference and a validated digest
// into an immutable repository@digest reference.
func DigestReference(imageRef, digest string) (string, bool) {
	ref, err := parseRegistryImageRef(imageRef)
	if err != nil || ref.pinnedDigest || !imageDigestPattern.MatchString(digest) {
		return "", false
	}
	base := imageRef
	if at := strings.Index(base, "@"); at >= 0 {
		base = base[:at]
	}
	if colon := strings.LastIndex(base, ":"); colon > strings.LastIndex(base, "/") {
		base = base[:colon]
	}
	if base == "" {
		return "", false
	}
	return base + "@" + digest, true
}

func validRegistryHostPort(host string) bool {
	colon := strings.LastIndex(host, ":")
	if colon < 0 {
		return true
	}
	port, err := strconv.Atoi(host[colon+1:])
	return err == nil && port > 0 && port <= 65535
}

type imageUpdateCacheEntry struct {
	digest          string
	platformDigests map[string]string
	expiresAt       time.Time
}

type pendingContainerUpdate struct {
	item         model.ContainerUpdateItem
	imageRef     string
	ref          registryImageRef
	localImageID string
	localDigests map[string]struct{}
	localOS      string
	localArch    string
	platformKey  string
	needsRemote  bool
}

func (p *pendingContainerUpdate) hasDigest(digest string) bool {
	if digest == "" {
		return false
	}
	_, ok := p.localDigests[digest]
	return ok
}

// CheckContainerUpdates checks local containers against their registry tag digests.
func (s *Service) CheckContainerUpdates(ctx context.Context, registrySvc *dockerservice.RegistryService, containerID string, refresh bool) (model.ContainerUpdatesResponse, error) {
	checkedAt := time.Now().UTC().Format(time.RFC3339)
	response := model.ContainerUpdatesResponse{
		Items:     []model.ContainerUpdateItem{},
		CheckedAt: checkedAt,
	}
	pending := make([]pendingContainerUpdate, 0)
	if strings.TrimSpace(containerID) != "" {
		info, err := s.dockerRepo.ContainerInspect(ctx, containerID)
		if err != nil {
			return response, fmt.Errorf("%w: %v", ErrContainerNotFound, err)
		}
		pending = append(pending, s.prepareUpdateItem(ctx, info, checkedAt))
	} else {
		listed, err := s.dockerRepo.ContainerList(ctx, types.ContainerListOptions{All: true})
		if err != nil {
			return response, err
		}
		if len(listed) > maxContainerUpdateScan {
			listed = listed[:maxContainerUpdateScan]
		}
		for _, listedContainer := range listed {
			if err := ctx.Err(); err != nil {
				return response, err
			}
			info, err := s.dockerRepo.ContainerInspect(ctx, listedContainer.ID)
			if err != nil {
				pending = append(pending, failedListedContainerUpdate(listedContainer, checkedAt, err))
				continue
			}
			pending = append(pending, s.prepareUpdateItem(ctx, info, checkedAt))
		}
	}

	if err := s.resolvePendingUpdates(ctx, registrySvc, pending, refresh); err != nil {
		return response, err
	}
	items := make([]model.ContainerUpdateItem, len(pending))
	summary := model.ContainerUpdatesSummary{}
	for i := range pending {
		item := pending[i].item
		items[i] = item
		switch item.Status {
		case updateStatusUpdateAvailable:
			summary.UpdateAvailable++
		case updateStatusUpToDate:
			summary.UpToDate++
		case updateStatusSkipped:
			summary.Skipped++
		default:
			summary.Failed++
		}
	}
	response.Items = items
	response.Summary = summary
	return response, nil
}

// InvalidateImageUpdateCache drops the cached registry lookup for an image tag.
func (s *Service) InvalidateImageUpdateCache(imageRef string) {
	key := strings.TrimSpace(imageRef)
	if ref, err := parseRegistryImageRef(key); err == nil && !ref.pinnedDigest {
		key = ref.cacheKey()
	}
	if key == "" {
		return
	}
	s.updateCacheMu.Lock()
	delete(s.updateCache, key)
	s.updateCacheMu.Unlock()
}

func failedListedContainerUpdate(listed types.Container, checkedAt string, err error) pendingContainerUpdate {
	name := ""
	if len(listed.Names) > 0 {
		name = strings.TrimPrefix(listed.Names[0], "/")
	}
	return pendingContainerUpdate{item: model.ContainerUpdateItem{
		ContainerID:   listed.ID,
		ContainerName: name,
		Image:         listed.Image,
		Status:        updateStatusError,
		Error:         err.Error(),
		CheckedAt:     checkedAt,
	}}
}

func (s *Service) prepareUpdateItem(ctx context.Context, info types.ContainerJSON, checkedAt string) pendingContainerUpdate {
	image := ""
	if info.Config != nil {
		image = info.Config.Image
	}
	pending := pendingContainerUpdate{item: model.ContainerUpdateItem{
		ContainerID:   info.ID,
		ContainerName: strings.TrimPrefix(info.Name, "/"),
		Image:         image,
		IsSelf:        IsPanel(info),
		CheckedAt:     checkedAt,
	}}

	ref, err := parseRegistryImageRef(image)
	if err != nil {
		pending.item.Status = updateStatusSkipped
		pending.item.Reason = updateReasonInvalidRef
		return pending
	}
	if ref.pinnedDigest {
		pending.item.Status = updateStatusSkipped
		pending.item.Reason = updateReasonPinnedDigest
		return pending
	}

	imageID := info.Image
	if imageID == "" {
		imageID = image
	}
	inspected, _, err := s.dockerRepo.ImageInspectWithRaw(ctx, imageID)
	if err != nil {
		pending.item.Status = updateStatusError
		pending.item.Error = err.Error()
		return pending
	}
	localDigests, firstDigest := extractLocalDigests(inspected.RepoDigests)
	if len(localDigests) == 0 {
		pending.item.Status = updateStatusSkipped
		pending.item.Reason = updateReasonLocalImage
		return pending
	}
	pending.imageRef = image
	pending.ref = ref
	pending.localImageID = inspected.ID
	pending.localDigests = localDigests
	pending.localOS = strings.ToLower(strings.TrimSpace(inspected.Os))
	pending.localArch = strings.ToLower(strings.TrimSpace(inspected.Architecture))
	pending.platformKey = platformDigestKey(inspected.Os, inspected.Architecture)
	pending.needsRemote = true
	pending.item.LocalDigest = firstDigest
	return pending
}

func extractLocalDigests(repoDigests []string) (map[string]struct{}, string) {
	digests := make(map[string]struct{}, len(repoDigests))
	first := ""
	for _, entry := range repoDigests {
		entry = strings.TrimSpace(entry)
		digest := entry
		if at := strings.LastIndex(entry, "@"); at >= 0 {
			digest = entry[at+1:]
		}
		if !imageDigestPattern.MatchString(digest) {
			continue
		}
		if _, seen := digests[digest]; seen {
			continue
		}
		digests[digest] = struct{}{}
		if first == "" {
			first = digest
		}
	}
	return digests, first
}

func platformDigestKey(osName, architecture string) string {
	return strings.ToLower(strings.TrimSpace(osName)) + "/" + strings.ToLower(strings.TrimSpace(architecture))
}

type updateKeyGroup struct {
	key      string
	imageRef string
	ref      registryImageRef
	indices  []int
}

type updateGroupResolution struct {
	entry        imageUpdateCacheEntry
	err          error
	authProvided bool
}

func (s *Service) resolvePendingUpdates(ctx context.Context, registrySvc *dockerservice.RegistryService, pending []pendingContainerUpdate, refresh bool) error {
	groupsByKey := map[string]int{}
	groups := make([]updateKeyGroup, 0)
	for i := range pending {
		if !pending[i].needsRemote {
			continue
		}
		key := pending[i].ref.cacheKey()
		if groupIndex, ok := groupsByKey[key]; ok {
			groups[groupIndex].indices = append(groups[groupIndex].indices, i)
			continue
		}
		groupsByKey[key] = len(groups)
		groups = append(groups, updateKeyGroup{
			key:      key,
			imageRef: pending[i].imageRef,
			ref:      pending[i].ref,
			indices:  []int{i},
		})
	}
	if len(groups) == 0 {
		return nil
	}

	results := make([]updateGroupResolution, len(groups))
	jobs := make(chan int)
	workers := min(maxImageUpdateWorkers, len(groups))
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for groupIndex := range jobs {
				results[groupIndex] = s.resolveUpdateGroup(ctx, registrySvc, groups[groupIndex], pending, refresh)
			}
		}()
	}
	for i := range groups {
		if err := ctx.Err(); err != nil {
			close(jobs)
			wg.Wait()
			return err
		}
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}

	for i, group := range groups {
		resolution := results[i]
		for _, pendingIndex := range group.indices {
			p := &pending[pendingIndex]
			if resolution.err != nil {
				if isSyntheticLocalImageError(p, group.ref, resolution) {
					p.item.Status = updateStatusSkipped
					p.item.Reason = updateReasonLocalImage
					p.item.LocalDigest = ""
					p.item.Error = ""
					continue
				}
				p.item.Status = updateStatusError
				p.item.Error = sanitizeRegistryError(resolution.err)
				continue
			}
			p.item.RemoteDigest = resolution.entry.digest
			if p.hasDigest(resolution.entry.digest) {
				p.item.Status = updateStatusUpToDate
				p.item.LocalDigest = resolution.entry.digest
				continue
			}
			if childDigest := resolution.entry.platformDigests[p.platformKey]; childDigest != "" && p.hasDigest(childDigest) {
				p.item.Status = updateStatusUpToDate
				p.item.LocalDigest = childDigest
				continue
			}
			p.item.Status = updateStatusUpdateAvailable
		}
	}
	return nil
}

func (s *Service) resolveUpdateGroup(ctx context.Context, registrySvc *dockerservice.RegistryService, group updateKeyGroup, pending []pendingContainerUpdate, refresh bool) updateGroupResolution {
	now := time.Now()
	if !refresh {
		if cached, ok := s.getUpdateCache(group.key, now); ok {
			return updateGroupResolution{entry: cached}
		}
	}
	encodedAuth := ""
	if registrySvc != nil {
		encodedAuth = registrySvc.PullOptions(group.imageRef).RegistryAuth
	}
	authProvided := encodedAuth != ""
	savedAuth := encodedAuth
	suppressDockerHubAuth := false
	if group.ref.host == "registry-1.docker.io" && encodedAuth != "" {
		// Daemon-configured mirrors would receive any credentials forwarded by
		// DistributionInspect, so omit auth whenever mirrors exist or cannot be verified.
		if s.hasDockerHubMirrors(ctx) {
			suppressDockerHubAuth = true
			encodedAuth = ""
		}
	}
	dist, err := s.inspectDistribution(ctx, group.imageRef, encodedAuth)
	if err != nil && suppressDockerHubAuth && isDockerHubAuthError(err) {
		return updateGroupResolution{err: errDockerHubCredentialMirrorIsolation, authProvided: authProvided}
	}
	if err != nil && canFallbackToDockerHubMirror(ctx, group.ref, savedAuth, err) {
		mirrorRef := defaultDockerHubMirror + "/" + group.ref.repository + ":" + group.ref.tag
		mirrorDist, mirrorErr := s.inspectDistribution(ctx, mirrorRef, "")
		if mirrorErr == nil && imageDigestPattern.MatchString(strings.TrimSpace(mirrorDist.Descriptor.Digest.String())) {
			dist, err = mirrorDist, nil
		}
	}
	if err != nil {
		return updateGroupResolution{err: err, authProvided: authProvided}
	}
	remoteDigest := strings.TrimSpace(dist.Descriptor.Digest.String())
	if !imageDigestPattern.MatchString(remoteDigest) {
		return updateGroupResolution{err: errors.New("registry returned invalid digest"), authProvided: authProvided}
	}
	entry := imageUpdateCacheEntry{digest: remoteDigest}
	if len(dist.Platforms) > 1 {
		entry.platformDigests = s.resolvePlatformDigests(ctx, group, pending, remoteDigest, encodedAuth)
	}
	s.setUpdateCache(group.key, entry, now)
	return updateGroupResolution{entry: entry, authProvided: authProvided}
}

func (s *Service) resolvePlatformDigests(ctx context.Context, group updateKeyGroup, pending []pendingContainerUpdate, remoteDigest, encodedAuth string) map[string]string {
	resolved := map[string]string{}
	for _, pendingIndex := range group.indices {
		p := &pending[pendingIndex]
		if p.hasDigest(remoteDigest) || p.localOS == "" || p.localArch == "" || p.platformKey == "" {
			continue
		}
		if _, attempted := resolved[p.platformKey]; attempted {
			continue
		}
		resolved[p.platformKey] = ""
		// Platform manifest resolution is strictly best-effort: direct outbound
		// registry access may be unavailable behind a VM/proxy network.
		digest, err := s.resolvePlatformDigest(ctx, group.ref, remoteDigest, p.localOS, p.localArch, encodedAuth)
		if err == nil && imageDigestPattern.MatchString(digest) {
			resolved[p.platformKey] = digest
		}
	}
	return resolved
}

func (s *Service) resolvePlatformDigest(ctx context.Context, ref registryImageRef, remoteDigest, localOS, localArch, encodedAuth string) (string, error) {
	if s.platformDigestResolver != nil {
		return s.platformDigestResolver(ctx, ref, remoteDigest, localOS, localArch, encodedAuth)
	}
	return s.defaultResolvePlatformDigest(ctx, ref, remoteDigest, localOS, localArch, encodedAuth)
}

func (s *Service) inspectDistribution(ctx context.Context, imageRef, encodedAuth string) (registry.DistributionInspect, error) {
	inspectCtx, cancel := context.WithTimeout(ctx, distributionInspectTimeout)
	defer cancel()
	return s.dockerRepo.DistributionInspect(inspectCtx, imageRef, encodedAuth)
}

func (s *Service) hasDockerHubMirrors(ctx context.Context) bool {
	s.dockerHubMirrorMu.Lock()
	if !s.dockerHubMirrorCheckedAt.IsZero() && time.Since(s.dockerHubMirrorCheckedAt) < dockerHubMirrorInfoTTL {
		hasMirrors, infoErr := s.dockerHubMirrorHasMirrors, s.dockerHubMirrorInfoErr
		s.dockerHubMirrorMu.Unlock()
		return hasMirrors || infoErr != nil
	}
	s.dockerHubMirrorMu.Unlock()

	infoCtx, cancel := context.WithTimeout(ctx, dockerInfoTimeout)
	defer cancel()
	info, err := s.dockerRepo.Info(infoCtx)
	hasMirrors := err != nil || info.RegistryConfig == nil || len(info.RegistryConfig.Mirrors) > 0

	s.dockerHubMirrorMu.Lock()
	s.dockerHubMirrorCheckedAt = time.Now()
	s.dockerHubMirrorHasMirrors = hasMirrors
	s.dockerHubMirrorInfoErr = err
	s.dockerHubMirrorMu.Unlock()
	// Fail closed: if daemon mirror configuration cannot be verified, never
	// forward Docker Hub credentials to DistributionInspect.
	return hasMirrors || err != nil
}

func canFallbackToDockerHubMirror(ctx context.Context, ref registryImageRef, encodedAuth string, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	if ref.host != "registry-1.docker.io" || encodedAuth != "" {
		return false
	}
	// Only official public library images may be looked up on the third-party
	// mirror; user/org repositories may be private and must not leak metadata.
	if !strings.HasPrefix(ref.repository, "library/") {
		return false
	}
	return isNetworkOrTimeoutError(err)
}

func isDockerHubAuthError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "denied") || strings.Contains(message, "unauthorized")
}

// isNetworkOrTimeoutError reports whether err is a connectivity failure that a
// read-only mirror fallback can help with. Caller cancellation and registry
// auth/not-found errors are never treated as fallback-worthy.
func isNetworkOrTimeoutError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	message := strings.ToLower(err.Error())
	if isRegistryAccessOrMissingError(message) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && (netErr.Timeout() || netErr.Temporary()) {
		return true
	}
	for _, token := range []string{
		"timeout",
		"deadline exceeded",
		"connection refused",
		"connection reset",
		"no such host",
		"eof",
		"tls handshake",
		"network is unreachable",
		"i/o timeout",
		"proxyconnect",
		"dial tcp",
	} {
		if strings.Contains(message, token) {
			return true
		}
	}
	return false
}

func isSyntheticLocalImageError(p *pendingContainerUpdate, ref registryImageRef, resolution updateGroupResolution) bool {
	if resolution.authProvided || resolution.err == nil {
		return false
	}
	if ref.host != "registry-1.docker.io" || !strings.HasPrefix(ref.repository, "library/") {
		return false
	}
	if p.localImageID == "" || len(p.localDigests) != 1 || !p.hasDigest(p.localImageID) {
		return false
	}
	return isRegistryAccessOrMissingError(strings.ToLower(resolution.err.Error()))
}

func isRegistryAccessOrMissingError(message string) bool {
	for _, token := range []string{"denied", "unauthorized", "not found", "manifest unknown", "name unknown"} {
		if strings.Contains(message, token) {
			return true
		}
	}
	return false
}

func sanitizeRegistryError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, errDockerHubCredentialMirrorIsolation) {
		return errDockerHubCredentialMirrorIsolation.Error()
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "registry request timed out"
	}
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "timeout") || strings.Contains(message, "deadline exceeded") || strings.Contains(message, "context canceled"):
		return "registry request timed out"
	case isRegistryAccessOrMissingError(message):
		if strings.Contains(message, "denied") || strings.Contains(message, "unauthorized") || strings.Contains(message, "forbidden") || strings.Contains(message, "authentication") {
			return "registry authentication failed"
		}
		return "registry image not found"
	case strings.Contains(message, "no such host") || strings.Contains(message, "connection refused") || strings.Contains(message, "network") || strings.Contains(message, "dial tcp") || strings.Contains(message, "eof"):
		return "registry request failed: network error"
	default:
		return "registry request failed"
	}
}

func (s *Service) getUpdateCache(key string, now time.Time) (imageUpdateCacheEntry, bool) {
	s.updateCacheMu.Lock()
	defer s.updateCacheMu.Unlock()
	entry, ok := s.updateCache[key]
	if !ok {
		return imageUpdateCacheEntry{}, false
	}
	if !now.Before(entry.expiresAt) {
		delete(s.updateCache, key)
		return imageUpdateCacheEntry{}, false
	}
	entry.platformDigests = cloneDigestMap(entry.platformDigests)
	return entry, true
}

func (s *Service) setUpdateCache(key string, entry imageUpdateCacheEntry, now time.Time) {
	s.updateCacheMu.Lock()
	defer s.updateCacheMu.Unlock()
	if s.updateCache == nil {
		s.updateCache = make(map[string]imageUpdateCacheEntry)
	}
	if _, exists := s.updateCache[key]; !exists && len(s.updateCache) >= imageUpdateCacheMaxEntries {
		for existingKey, existing := range s.updateCache {
			if !now.Before(existing.expiresAt) {
				delete(s.updateCache, existingKey)
			}
		}
	}
	if _, exists := s.updateCache[key]; !exists && len(s.updateCache) >= imageUpdateCacheMaxEntries {
		oldestKey := ""
		var oldestExpiry time.Time
		for existingKey, existing := range s.updateCache {
			if oldestKey == "" || existing.expiresAt.Before(oldestExpiry) {
				oldestKey = existingKey
				oldestExpiry = existing.expiresAt
			}
		}
		if oldestKey != "" {
			delete(s.updateCache, oldestKey)
		}
	}
	entry.platformDigests = cloneDigestMap(entry.platformDigests)
	entry.expiresAt = now.Add(imageUpdateCacheTTL)
	s.updateCache[key] = entry
}

func cloneDigestMap(src map[string]string) map[string]string {
	if src == nil {
		return nil
	}
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func (s *Service) defaultResolvePlatformDigest(ctx context.Context, ref registryImageRef, remoteDigest, localOS, localArch, encodedAuth string) (string, error) {
	if !imageDigestPattern.MatchString(remoteDigest) {
		return "", errors.New("invalid manifest digest")
	}
	localOS = strings.ToLower(strings.TrimSpace(localOS))
	localArch = strings.ToLower(strings.TrimSpace(localArch))
	if localOS == "" || localArch == "" {
		return "", errors.New("local platform unknown")
	}
	if ref.host == "registry-1.docker.io" && encodedAuth != "" && s.hasDockerHubMirrors(ctx) {
		encodedAuth = ""
	}
	username, password := decodeRegistryAuth(encodedAuth)
	allowHTTP := isLoopbackRegistryHost(ref.host)
	client := newPlatformDigestHTTPClient(ref.host, allowHTTP)
	resolveCtx, cancel := context.WithTimeout(ctx, platformDigestResolveTimeout)
	defer cancel()

	manifestURL := platformRegistryBaseURL(ref, allowHTTP) + "/v2/" + ref.repository + "/manifests/" + url.PathEscape(remoteDigest)
	body, err := fetchManifestIndexBody(resolveCtx, client, ref, manifestURL, username, password, allowHTTP)
	if err != nil {
		return "", err
	}
	var index struct {
		Manifests []struct {
			Digest   string `json:"digest"`
			Platform struct {
				OS           string `json:"os"`
				Architecture string `json:"architecture"`
				Variant      string `json:"variant"`
			} `json:"platform"`
		} `json:"manifests"`
	}
	if err := json.Unmarshal(body, &index); err != nil {
		return "", errors.New("registry manifest index invalid")
	}
	for _, manifest := range index.Manifests {
		osName := strings.ToLower(strings.TrimSpace(manifest.Platform.OS))
		architecture := strings.ToLower(strings.TrimSpace(manifest.Platform.Architecture))
		if osName != localOS || architecture != localArch {
			continue
		}
		digest := strings.TrimSpace(manifest.Digest)
		if imageDigestPattern.MatchString(digest) {
			return digest, nil
		}
	}
	return "", errors.New("matching platform manifest not found")
}

func decodeRegistryAuth(encodedAuth string) (username, password string) {
	encodedAuth = strings.TrimSpace(encodedAuth)
	if encodedAuth == "" {
		return "", ""
	}
	var raw []byte
	var err error
	for _, encoding := range []*base64.Encoding{base64.URLEncoding, base64.StdEncoding, base64.RawURLEncoding, base64.RawStdEncoding} {
		if raw, err = encoding.DecodeString(encodedAuth); err == nil {
			break
		}
	}
	if err != nil || len(raw) == 0 {
		return "", ""
	}
	var payload struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", ""
	}
	return payload.Username, payload.Password
}

func platformRegistryBaseURL(ref registryImageRef, allowHTTP bool) string {
	scheme := "https"
	if allowHTTP {
		scheme = "http"
	}
	return scheme + "://" + ref.host
}

func fetchManifestIndexBody(ctx context.Context, client *http.Client, ref registryImageRef, manifestURL, username, password string, allowHTTP bool) ([]byte, error) {
	resp, err := doPlatformManifestRequest(ctx, client, manifestURL, "", username, password, false)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		challenge := resp.Header.Get("Www-Authenticate")
		_ = resp.Body.Close()
		token, useBasic, authErr := authenticatePlatformRegistry(ctx, client, ref, challenge, username, password, allowHTTP)
		if authErr != nil {
			return nil, authErr
		}
		resp, err = doPlatformManifestRequest(ctx, client, manifestURL, token, username, password, useBasic)
		if err != nil {
			return nil, err
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("registry manifest index returned status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRegistryIndexBytes+1))
	if err != nil {
		return nil, errors.New("registry manifest index request failed")
	}
	if int64(len(body)) > maxRegistryIndexBytes {
		return nil, errors.New("registry manifest index exceeded size limit")
	}
	return body, nil
}

func doPlatformManifestRequest(ctx context.Context, client *http.Client, manifestURL, bearerToken, username, password string, useBasic bool) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return nil, errors.New("registry request failed")
	}
	req.Header.Set("Accept", manifestAcceptHeader)
	switch {
	case bearerToken != "":
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	case useBasic:
		req.SetBasicAuth(username, password)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("registry request failed: %w", err)
	}
	return resp, nil
}

func authenticatePlatformRegistry(ctx context.Context, client *http.Client, ref registryImageRef, challenge, username, password string, allowHTTP bool) (string, bool, error) {
	scheme, params := parseAuthChallenge(challenge)
	switch scheme {
	case "bearer":
		token, err := exchangePlatformBearerToken(ctx, client, ref, params, username, password, allowHTTP)
		if err != nil {
			return "", false, err
		}
		return token, false, nil
	case "basic":
		if username == "" && password == "" {
			return "", false, errors.New("registry authentication failed")
		}
		return "", true, nil
	default:
		return "", false, errors.New("registry authentication failed")
	}
}

func parseAuthChallenge(header string) (string, map[string]string) {
	trimmed := strings.TrimSpace(header)
	scheme, rest, found := strings.Cut(trimmed, " ")
	params := map[string]string{}
	if !found {
		return strings.ToLower(scheme), params
	}
	for _, part := range splitChallengeParams(rest) {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.Trim(strings.TrimSpace(value), `"`)
		if key != "" {
			params[key] = value
		}
	}
	return strings.ToLower(strings.TrimSpace(scheme)), params
}

func splitChallengeParams(raw string) []string {
	parts := make([]string, 0)
	start := 0
	inQuotes := false
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case '"':
			inQuotes = !inQuotes
		case ',':
			if !inQuotes {
				parts = append(parts, raw[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, raw[start:])
	return parts
}

func exchangePlatformBearerToken(ctx context.Context, client *http.Client, ref registryImageRef, params map[string]string, username, password string, allowHTTP bool) (string, error) {
	realmURL, err := validatePlatformRealmURL(ref.host, params["realm"], allowHTTP)
	if err != nil {
		return "", err
	}
	query := realmURL.Query()
	if service := strings.TrimSpace(params["service"]); service != "" {
		query.Set("service", service)
	}
	scope := strings.TrimSpace(params["scope"])
	if scope == "" {
		scope = "repository:" + ref.repository + ":pull"
	}
	query.Set("scope", scope)
	realmURL.RawQuery = query.Encode()
	realmURL.Fragment = ""

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, realmURL.String(), nil)
	if err != nil {
		return "", errors.New("registry authentication failed")
	}
	if username != "" || password != "" {
		req.SetBasicAuth(username, password)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("registry authentication failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New("registry authentication failed")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRegistryTokenBytes+1))
	if err != nil || int64(len(body)) > maxRegistryTokenBytes {
		return "", errors.New("registry authentication failed")
	}
	var payload struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", errors.New("registry authentication failed")
	}
	token := payload.Token
	if token == "" {
		token = payload.AccessToken
	}
	if token == "" {
		return "", errors.New("registry authentication failed")
	}
	return token, nil
}

func validatePlatformRealmURL(registryHost, realmRaw string, allowHTTP bool) (*url.URL, error) {
	realmRaw = strings.TrimSpace(realmRaw)
	if realmRaw == "" {
		return nil, errors.New("registry authentication failed")
	}
	realmURL, err := url.Parse(realmRaw)
	if err != nil || realmURL.Host == "" || realmURL.Hostname() == "" || realmURL.User != nil {
		return nil, errors.New("registry authentication failed")
	}
	scheme := strings.ToLower(realmURL.Scheme)
	if scheme != "https" && scheme != "http" {
		return nil, errors.New("registry authentication requires HTTPS")
	}
	if scheme == "http" {
		allowRealmHTTP := allowHTTP && isLoopbackHostname(realmURL.Hostname())
		if !allowRealmHTTP {
			return nil, errors.New("registry authentication requires HTTPS")
		}
	}
	if !isTrustedPlatformAuthHost(registryHost, realmURL.Host, scheme) {
		return nil, errors.New("registry authentication realm is not trusted")
	}
	if hostnameOf(realmURL.Hostname()) != hostnameOf(registryHost) && isBlockedRealmHost(realmURL.Hostname()) {
		return nil, errors.New("registry authentication realm is not trusted")
	}
	return realmURL, nil
}

func isTrustedPlatformAuthHost(registryHost, realmHost, realmScheme string) bool {
	if sameRegistryHostWithScheme(registryHost, realmHost, realmScheme) {
		return true
	}
	registryName := hostnameOf(registryHost)
	realmName := hostnameOf(realmHost)
	if canonicalPort(registryHost, "https") != "443" || canonicalPort(realmHost, realmScheme) != "443" {
		return false
	}
	switch registryName {
	case "registry-1.docker.io", "docker.io", "index.docker.io":
		return realmName == "auth.docker.io"
	default:
		return false
	}
}

func newPlatformDigestHTTPClient(registryHost string, allowInsecureHTTP bool) *http.Client {
	transport := http.RoundTripper(http.DefaultTransport)
	allowedHostPort := canonicalHostPort(registryHost, platformScheme(allowInsecureHTTP))
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		guarded := base.Clone()
		// Proxy routing would bypass DialContext destination validation.
		guarded.Proxy = nil
		guarded.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialAddr, err := validateDialAddress(ctx, net.DefaultResolver.LookupIPAddr, addr, allowedHostPort)
			if err != nil {
				return nil, err
			}
			return (&net.Dialer{Timeout: platformDigestResolveTimeout}).DialContext(ctx, network, dialAddr)
		}
		transport = guarded
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   platformDigestResolveTimeout,
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > maxRegistryRedirects {
			return errors.New("too many redirects")
		}
		scheme := strings.ToLower(req.URL.Scheme)
		if scheme != "http" && scheme != "https" {
			return errors.New("unsupported redirect scheme")
		}
		if req.URL.User != nil {
			return errors.New("unsupported redirect URL")
		}
		if len(via) > 0 {
			for _, hop := range via {
				if strings.EqualFold(hop.URL.Scheme, "https") && scheme == "http" {
					return errors.New("redirect scheme downgrade rejected")
				}
			}
			baseOrigin := canonicalOrigin(via[0].URL)
			stripCredentials := canonicalOrigin(req.URL) != baseOrigin
			if !stripCredentials {
				for _, hop := range via {
					if canonicalOrigin(hop.URL) != baseOrigin {
						stripCredentials = true
						break
					}
				}
			}
			if stripCredentials {
				req.Header.Del("Authorization")
				req.Header.Del("Proxy-Authorization")
				req.Header.Del("Cookie")
			}
		}
		targetHostname := strings.ToLower(strings.Trim(req.URL.Hostname(), "[]"))
		if isBlockedRedirectHostname(targetHostname) {
			targetHostPort := canonicalHostPort(req.URL.Host, scheme)
			if targetHostPort == "" || targetHostPort != allowedHostPort {
				return errors.New("redirect to internal address rejected")
			}
		}
		return nil
	}
	return client
}

func platformScheme(allowInsecureHTTP bool) string {
	if allowInsecureHTTP {
		return "http"
	}
	return "https"
}

func isLoopbackRegistryHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if splitHost, _, err := net.SplitHostPort(host); err == nil {
		host = splitHost
	}
	return isLoopbackHostname(host)
}

func isLoopbackHostname(host string) bool {
	host = strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	if host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func isInternalIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	if v4 := ip.To4(); v4 != nil && v4[0] == 0 {
		return true
	}
	return false
}

// validateDialAddress resolves addr and rejects any internal resolved IP unless
// the dial target canonical host:port exactly matches the allowed registry
// host:port. It returns the validated resolved IP as host:port so DNS
// rebinding cannot bypass the check.
func validateDialAddress(ctx context.Context, lookupFn func(context.Context, string) ([]net.IPAddr, error), addr, allowedPrivateHostPort string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" || port == "" {
		return "", errors.New("registry dial address invalid")
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		return "", errors.New("registry dial address invalid")
	}
	if lookupFn == nil {
		lookupFn = net.DefaultResolver.LookupIPAddr
	}
	addrs, err := lookupFn(ctx, host)
	if err != nil {
		return "", fmt.Errorf("registry host resolve failed: %w", err)
	}
	dialHostPort := net.JoinHostPort(strings.ToLower(strings.Trim(host, "[]")), port)
	allowPrivate := allowedPrivateHostPort != "" && strings.EqualFold(dialHostPort, strings.TrimSpace(allowedPrivateHostPort))
	var validIP net.IP
	for _, entry := range addrs {
		ip := entry.IP
		if ip == nil {
			continue
		}
		if isInternalIP(ip) && !allowPrivate {
			return "", errors.New("registry dial to internal address rejected")
		}
		if validIP == nil {
			validIP = ip
		}
	}
	if validIP == nil {
		return "", errors.New("registry host resolve failed")
	}
	return net.JoinHostPort(validIP.String(), port), nil
}

func hostnameOf(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if splitHost, _, err := net.SplitHostPort(host); err == nil {
		return strings.Trim(splitHost, "[]")
	}
	return strings.Trim(host, "[]")
}

func hostPortOf(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if _, port, err := net.SplitHostPort(host); err == nil {
		return port
	}
	return ""
}

func canonicalPort(host, scheme string) string {
	if port := hostPortOf(host); port != "" {
		return port
	}
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "http":
		return "80"
	default:
		return "443"
	}
}

func canonicalHostPort(host, scheme string) string {
	hostname := hostnameOf(host)
	if hostname == "" {
		return ""
	}
	return net.JoinHostPort(hostname, canonicalPort(host, scheme))
}

func canonicalOrigin(u *url.URL) string {
	if u == nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	return scheme + "://" + canonicalHostPort(u.Host, scheme)
}

func isBlockedRedirectHostname(hostname string) bool {
	hostname = strings.ToLower(strings.Trim(strings.TrimSpace(hostname), "[]"))
	if hostname == "localhost" || strings.HasSuffix(hostname, ".localhost") {
		return true
	}
	if ip := net.ParseIP(hostname); ip != nil {
		return isInternalIP(ip)
	}
	return false
}

func isBlockedRealmHost(hostname string) bool {
	hostname = strings.ToLower(strings.Trim(strings.TrimSpace(hostname), "[]"))
	if hostname == "" {
		return true
	}
	if isBlockedRedirectHostname(hostname) {
		return true
	}
	if net.ParseIP(hostname) != nil {
		return false
	}
	lookupCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(lookupCtx, hostname)
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		if isInternalIP(addr.IP) {
			return true
		}
	}
	return false
}

func sameRegistryHostWithScheme(registryHost, realmHost, realmScheme string) bool {
	registryCanonical := canonicalHostPort(registryHost, "https")
	realmCanonical := canonicalHostPort(realmHost, realmScheme)
	return registryCanonical != "" && registryCanonical == realmCanonical
}
