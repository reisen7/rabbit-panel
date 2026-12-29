package container

import (
	"context"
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

	imageUpdateCacheTTL              = 5 * time.Minute
	imageUpdateCacheMaxEntries       = 500
	maxContainerUpdateScan           = 100
	maxImageUpdateWorkers            = 4
	registryRequestTimeout           = 10 * time.Second
	maxRegistryTokenBytes      int64 = 64 << 10
	maxRegistryIndexBytes      int64 = 512 << 10
	maxRegistryRedirects             = 3
)

// ErrContainerNotFound is returned when a single-container update check targets a missing container.
var ErrContainerNotFound = errors.New("容器不存在")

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
	contentType     string
	platformDigests map[string]string
	expiresAt       time.Time
}

type pendingContainerUpdate struct {
	item         model.ContainerUpdateItem
	ref          registryImageRef
	localDigests map[string]struct{}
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
	pending.ref = ref
	pending.localDigests = localDigests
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
	key     string
	ref     registryImageRef
	indices []int
}

type updateGroupResolution struct {
	entry   imageUpdateCacheEntry
	matched map[int]string
	err     error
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
		groups = append(groups, updateKeyGroup{key: key, ref: pending[i].ref, indices: []int{i}})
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
				p.item.Status = updateStatusError
				p.item.Error = resolution.err.Error()
				continue
			}
			p.item.RemoteDigest = resolution.entry.digest
			if digest, ok := resolution.matched[pendingIndex]; ok && digest != "" {
				p.item.Status = updateStatusUpToDate
				p.item.LocalDigest = digest
				continue
			}
			p.item.Status = updateStatusUpdateAvailable
		}
	}
	return nil
}

func (s *Service) resolveUpdateGroup(ctx context.Context, registrySvc *dockerservice.RegistryService, group updateKeyGroup, pending []pendingContainerUpdate, refresh bool) updateGroupResolution {
	now := time.Now()
	var entry imageUpdateCacheEntry
	fromCache := false
	if !refresh {
		if cached, ok := s.getUpdateCache(group.key, now); ok {
			entry = cached
			fromCache = true
		}
	}
	var session registryAuthSession
	if !fromCache {
		fetched, err := s.fetchManifest(ctx, registrySvc, group.ref)
		if err != nil {
			return updateGroupResolution{err: err}
		}
		entry = fetched.entry
		session = fetched.session
		s.setUpdateCache(group.key, entry, now)
	}

	needsPlatform := false
	for _, pendingIndex := range group.indices {
		if !pending[pendingIndex].hasDigest(entry.digest) {
			needsPlatform = true
			break
		}
	}
	if needsPlatform && isIndexContentType(entry.contentType) && entry.platformDigests == nil {
		if fromCache {
			fetched, err := s.fetchManifest(ctx, registrySvc, group.ref)
			if err != nil {
				return updateGroupResolution{err: err}
			}
			entry = fetched.entry
			session = fetched.session
		}
		platformDigests, err := s.fetchIndexPlatformDigests(ctx, session)
		if err != nil {
			return updateGroupResolution{err: err}
		}
		entry.platformDigests = platformDigests
		s.setUpdateCache(group.key, entry, time.Now())
	}

	matched := make(map[int]string)
	for _, pendingIndex := range group.indices {
		p := &pending[pendingIndex]
		if p.hasDigest(entry.digest) {
			matched[pendingIndex] = entry.digest
			continue
		}
		if isIndexContentType(entry.contentType) {
			if digest := entry.platformDigests[p.platformKey]; digest != "" && p.hasDigest(digest) {
				matched[pendingIndex] = digest
			}
		}
	}
	return updateGroupResolution{entry: entry, matched: matched}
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

type remoteManifestResult struct {
	entry   imageUpdateCacheEntry
	session registryAuthSession
}

type registryAuthSession struct {
	client       *http.Client
	manifestURL  string
	bearerToken  string
	username     string
	password     string
	useBasicAuth bool
}

func (a registryAuthSession) apply(req *http.Request) {
	if a.bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+a.bearerToken)
		return
	}
	if a.useBasicAuth {
		req.SetBasicAuth(a.username, a.password)
	}
}

func (s *Service) fetchManifest(ctx context.Context, registrySvc *dockerservice.RegistryService, ref registryImageRef) (remoteManifestResult, error) {
	var username, password string
	var insecureHTTP bool
	if registrySvc != nil {
		username, password, insecureHTTP, _ = registrySvc.CredentialsForImage(ref.cacheKey())
	}
	allowHTTP := insecureHTTP || isLoopbackRegistryHost(ref.host)
	client := s.newRegistryHTTPClient(ref.host, insecureHTTP)
	manifestURL := s.registryBaseURL(ref, allowHTTP) + "/v2/" + ref.repository + "/manifests/" + url.PathEscape(ref.tag)
	session := registryAuthSession{
		client:      client,
		manifestURL: manifestURL,
		username:    username,
		password:    password,
	}

	resp, err := s.sendManifestHEAD(ctx, &session)
	if err != nil {
		return remoteManifestResult{}, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		challenge := resp.Header.Get("Www-Authenticate")
		_ = resp.Body.Close()
		if err := s.authenticateRegistry(ctx, &session, ref, challenge, username, password, insecureHTTP); err != nil {
			return remoteManifestResult{}, err
		}
		resp, err = s.sendManifestHEAD(ctx, &session)
		if err != nil {
			return remoteManifestResult{}, err
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return remoteManifestResult{}, errors.New("registry authentication failed")
		}
		return remoteManifestResult{}, fmt.Errorf("registry returned status %d", resp.StatusCode)
	}
	digest := strings.TrimSpace(resp.Header.Get("Docker-Content-Digest"))
	if !imageDigestPattern.MatchString(digest) {
		return remoteManifestResult{}, errors.New("registry did not return a valid manifest digest")
	}
	entry := imageUpdateCacheEntry{
		digest:      digest,
		contentType: normalizeContentType(resp.Header.Get("Content-Type")),
	}
	return remoteManifestResult{entry: entry, session: session}, nil
}

func (s *Service) sendManifestHEAD(ctx context.Context, session *registryAuthSession) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, session.manifestURL, nil)
	if err != nil {
		return nil, errors.New("registry request failed")
	}
	req.Header.Set("Accept", manifestAcceptHeader)
	session.apply(req)
	resp, err := doRegistryRequest(ctx, session.client, req)
	if err != nil {
		return nil, fmt.Errorf("registry request failed: %w", err)
	}
	return resp, nil
}

func (s *Service) fetchIndexPlatformDigests(ctx context.Context, session registryAuthSession) (map[string]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, session.manifestURL, nil)
	if err != nil {
		return nil, errors.New("registry request failed")
	}
	req.Header.Set("Accept", manifestAcceptHeader)
	session.apply(req)
	resp, err := doRegistryRequest(ctx, session.client, req)
	if err != nil {
		return nil, fmt.Errorf("registry request failed: %w", err)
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
	var index struct {
		Manifests []struct {
			Digest   string `json:"digest"`
			Platform struct {
				Architecture string `json:"architecture"`
				OS           string `json:"os"`
			} `json:"platform"`
		} `json:"manifests"`
	}
	if err := json.Unmarshal(body, &index); err != nil {
		return nil, errors.New("registry manifest index invalid")
	}
	platformDigests := map[string]string{}
	for _, manifest := range index.Manifests {
		if !imageDigestPattern.MatchString(manifest.Digest) || manifest.Platform.OS == "" || manifest.Platform.Architecture == "" {
			continue
		}
		key := platformDigestKey(manifest.Platform.OS, manifest.Platform.Architecture)
		if _, exists := platformDigests[key]; !exists {
			platformDigests[key] = manifest.Digest
		}
	}
	return platformDigests, nil
}

func (s *Service) authenticateRegistry(ctx context.Context, session *registryAuthSession, ref registryImageRef, challenge, username, password string, insecureHTTP bool) error {
	scheme, params := parseAuthChallenge(challenge)
	switch scheme {
	case "bearer":
		token, err := s.exchangeBearerToken(ctx, session.client, ref, params, username, password, insecureHTTP)
		if err != nil {
			return err
		}
		session.bearerToken = token
		session.useBasicAuth = false
		return nil
	case "basic":
		if username == "" && password == "" {
			return errors.New("registry authentication failed")
		}
		session.useBasicAuth = true
		return nil
	default:
		return errors.New("registry authentication failed")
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

func (s *Service) exchangeBearerToken(ctx context.Context, client *http.Client, ref registryImageRef, params map[string]string, username, password string, insecureHTTP bool) (string, error) {
	realmURL, err := s.validateTrustedRealmURL(ref.host, params["realm"], insecureHTTP, strings.TrimSpace(s.registryBaseOverride) != "")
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
	resp, err := doRegistryRequest(ctx, client, req)
	if err != nil {
		return "", fmt.Errorf("registry authentication failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New("registry authentication failed")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRegistryTokenBytes))
	if err != nil {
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

func (s *Service) registryBaseURL(ref registryImageRef, allowHTTP bool) string {
	if override := strings.TrimSpace(s.registryBaseOverride); override != "" {
		return strings.TrimRight(override, "/")
	}
	scheme := "https"
	if allowHTTP {
		scheme = "http"
	}
	return scheme + "://" + ref.host
}

func (s *Service) newRegistryHTTPClient(registryHost string, allowInsecureHTTP bool) *http.Client {
	transport := http.RoundTripper(http.DefaultTransport)
	switch {
	case s.updateHTTPClient != nil:
		if s.updateHTTPClient.Transport != nil {
			transport = s.updateHTTPClient.Transport
		}
	case strings.TrimSpace(s.registryBaseOverride) == "":
		if base, ok := http.DefaultTransport.(*http.Transport); ok {
			guarded := base.Clone()
			// Proxy routing would bypass DialContext destination validation.
			guarded.Proxy = nil
			allowedPrivateHostPort := allowedPrivateRegistryHostPort(registryHost, allowInsecureHTTP)
			guarded.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				dialAddr, err := validateDialAddress(ctx, net.DefaultResolver.LookupIPAddr, addr, allowedPrivateHostPort)
				if err != nil {
					return nil, err
				}
				return (&net.Dialer{}).DialContext(ctx, network, dialAddr)
			}
			transport = guarded
		}
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   registryRequestTimeout,
	}
	registryHostPort := allowedPrivateRegistryHostPort(registryHost, allowInsecureHTTP)
	overrideHostPort := ""
	if overrideHost := s.registryOverrideHost(); overrideHost != "" {
		overrideHostPort = canonicalHostPort(overrideHost, s.registryOverrideScheme())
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
			allowed := targetHostPort != "" &&
				(targetHostPort == registryHostPort || (overrideHostPort != "" && targetHostPort == overrideHostPort))
			if !allowed {
				return errors.New("redirect to internal address rejected")
			}
		}
		return nil
	}
	return client
}

type cancelOnCloseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelOnCloseBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

func doRegistryRequest(ctx context.Context, client *http.Client, req *http.Request) (*http.Response, error) {
	callCtx, cancel := context.WithTimeout(ctx, registryRequestTimeout)
	resp, err := client.Do(req.WithContext(callCtx))
	if err != nil {
		cancel()
		return nil, err
	}
	resp.Body = &cancelOnCloseBody{ReadCloser: resp.Body, cancel: cancel}
	return resp, nil
}

func normalizeContentType(contentType string) string {
	value := strings.TrimSpace(contentType)
	if semi := strings.Index(value, ";"); semi >= 0 {
		value = value[:semi]
	}
	return strings.ToLower(strings.TrimSpace(value))
}

func isIndexContentType(contentType string) bool {
	switch normalizeContentType(contentType) {
	case "application/vnd.docker.distribution.manifest.list.v2+json",
		"application/vnd.oci.image.index.v1+json":
		return true
	default:
		return false
	}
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

func isBlockedIP(ip net.IP) bool {
	return isInternalIP(ip)
}

// validateDialAddress resolves addr and rejects any internal resolved IP unless
// the dial target canonical host:port exactly matches the explicitly configured
// private registry host:port. It returns the validated resolved IP as host:port so
// DNS rebinding cannot bypass the check.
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

func allowedPrivateRegistryHostPort(registryHost string, allowInsecureHTTP bool) string {
	scheme := "https"
	if allowInsecureHTTP {
		scheme = "http"
	}
	return canonicalHostPort(registryHost, scheme)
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

func canonicalHost(host string) string {
	return strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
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
		return isBlockedIP(ip)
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
		if isBlockedIP(addr.IP) {
			return true
		}
	}
	return false
}

func (s *Service) registryOverrideHost() string {
	override := strings.TrimSpace(s.registryBaseOverride)
	if override == "" {
		return ""
	}
	parsed, err := url.Parse(override)
	if err != nil {
		return ""
	}
	return strings.ToLower(parsed.Host)
}

func (s *Service) registryOverrideScheme() string {
	override := strings.TrimSpace(s.registryBaseOverride)
	if override == "" {
		return ""
	}
	parsed, err := url.Parse(override)
	if err != nil {
		return ""
	}
	return strings.ToLower(parsed.Scheme)
}

func (s *Service) registryOverrideMatches(host, scheme string) bool {
	overrideHost := s.registryOverrideHost()
	if overrideHost == "" {
		return false
	}
	if s.registryOverrideScheme() == "" {
		return canonicalHostPort(host, scheme) == canonicalHostPort(overrideHost, scheme)
	}
	return canonicalHostPort(host, scheme) == canonicalHostPort(overrideHost, s.registryOverrideScheme())
}

func (s *Service) validateTrustedRealmURL(registryHost, realmRaw string, allowInsecureHTTP, allowTestOverride bool) (*url.URL, error) {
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
	overrideMatch := allowTestOverride && s.registryOverrideMatches(realmURL.Host, scheme)
	if scheme == "http" {
		allowRealmHTTP := allowInsecureHTTP || (isLoopbackRegistryHost(registryHost) && isLoopbackHostname(realmURL.Hostname())) || overrideMatch
		if !allowRealmHTTP {
			return nil, errors.New("registry authentication requires HTTPS")
		}
	}
	if !s.isTrustedAuthHostWithScheme(registryHost, realmURL.Host, scheme, allowTestOverride) {
		return nil, errors.New("registry authentication realm is not trusted")
	}
	if !overrideMatch && hostnameOf(realmURL.Hostname()) != hostnameOf(registryHost) && isBlockedRealmHost(realmURL.Hostname()) {
		return nil, errors.New("registry authentication realm is not trusted")
	}
	return realmURL, nil
}

func (s *Service) isTrustedAuthHost(registryHost, realmHost string, allowTestOverride bool) bool {
	return s.isTrustedAuthHostWithScheme(registryHost, realmHost, "https", allowTestOverride)
}

func (s *Service) isTrustedAuthHostWithScheme(registryHost, realmHost, realmScheme string, allowTestOverride bool) bool {
	if allowTestOverride && s.registryOverrideMatches(realmHost, realmScheme) {
		return true
	}
	if sameRegistryHostWithScheme(registryHost, realmHost, realmScheme) {
		return true
	}
	registryName := hostnameOf(registryHost)
	realmName := hostnameOf(realmHost)
	if canonicalPort(registryHost, "https") != "443" || canonicalPort(realmHost, realmScheme) != "443" {
		return false
	}
	switch {
	case registryName == "registry-1.docker.io" || registryName == "docker.io" || registryName == "index.docker.io":
		return realmName == "auth.docker.io"
	case strings.HasSuffix(registryName, ".amazonaws.com") && strings.Contains(registryName, ".dkr.ecr."):
		return realmName == registryName
	case registryName == "gcr.io" || strings.HasSuffix(registryName, ".gcr.io") || strings.HasSuffix(registryName, "-docker.pkg.dev"):
		return realmName == registryName || realmName == "gcr.io"
	case registryName == "quay.io":
		return realmName == "quay.io"
	case registryName == "mcr.microsoft.com":
		return realmName == "mcr.microsoft.com"
	case registryName == "registry.gitlab.com":
		return realmName == "gitlab.com" || realmName == "registry.gitlab.com"
	case strings.HasSuffix(registryName, ".aliyuncs.com") || registryName == "aliyuncs.com":
		return strings.HasSuffix(realmName, ".aliyuncs.com") || realmName == "aliyuncs.com"
	case strings.HasSuffix(registryName, ".tencentyun.com") || registryName == "tencentyun.com":
		return realmName == registryName
	case strings.HasPrefix(registryName, "swr.") && strings.HasSuffix(registryName, ".myhuaweicloud.com"):
		return realmName == registryName
	default:
		return false
	}
}

func sameRegistryHost(registryHost, realmHost string) bool {
	return sameRegistryHostWithScheme(registryHost, realmHost, "https")
}

func sameRegistryHostWithScheme(registryHost, realmHost, realmScheme string) bool {
	registryCanonical := canonicalHostPort(registryHost, "https")
	realmCanonical := canonicalHostPort(realmHost, realmScheme)
	return registryCanonical != "" && registryCanonical == realmCanonical
}

func isDefaultHTTPSPort(host string) bool {
	return canonicalPort(host, "https") == "443"
}
