package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	updateManifestURL         = "https://reisen7.github.io/rabbit-panel/latest.json"
	updateManifestFallbackURL = "https://raw.githubusercontent.com/reisen7/rabbit-panel/gh-pages/latest.json"
	updateManifestMirrorURL   = "https://cdn.jsdelivr.net/gh/reisen7/rabbit-panel@gh-pages/latest.json"
)

type Manifest struct {
	Version      string            `json:"version"`
	VersionNoV   string            `json:"version_number"`
	ReleaseURL   string            `json:"release_url"`
	ReleaseName  string            `json:"release_name"`
	ReleaseNotes string            `json:"release_notes"`
	PublishedAt  string            `json:"published_at"`
	DockerImage  string            `json:"docker_image"`
	DockerTag    string            `json:"docker_tag"`
	DockerTags   []string          `json:"docker_tags"`
	Assets       map[string]string `json:"assets"`
	SHA256       map[string]string `json:"sha256"`
	Signature    string            `json:"signature,omitempty"`
}

type manifestCacheEntry struct {
	manifest  *Manifest
	err       error
	expiresAt time.Time
}

type manifestFetch struct {
	done     chan struct{}
	manifest *Manifest
	err      error
}

func (s *Service) getManifest(ctx context.Context, force bool) (*Manifest, error) {
	s.manifestMu.Lock()
	if !force && s.manifestCache != nil && time.Now().Before(s.manifestCache.expiresAt) {
		cached := s.manifestCache
		s.manifestMu.Unlock()
		return cached.manifest, cached.err
	}
	if s.manifestInflight != nil {
		fetch := s.manifestInflight
		s.manifestMu.Unlock()
		select {
		case <-fetch.done:
			return fetch.manifest, fetch.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	fetch := &manifestFetch{done: make(chan struct{})}
	s.manifestInflight = fetch
	s.manifestMu.Unlock()

	// Individual waiters may cancel without aborting a fetch shared by other callers.
	finished := false
	defer func() { s.finishManifestFetch(fetch, finished) }()
	fetchCtx, cancel := context.WithTimeout(context.Background(), s.manifestFetchTimeout)
	defer cancel()
	fetch.manifest, fetch.err = s.fetchManifest(fetchCtx)
	finished = true
	return fetch.manifest, fetch.err
}

func (s *Service) finishManifestFetch(fetch *manifestFetch, finished bool) {
	s.manifestMu.Lock()
	if s.manifestInflight == fetch {
		s.manifestInflight = nil
	}
	if !finished {
		fetch.err = errors.New("manifest fetch aborted unexpectedly")
	} else {
		ttl := s.manifestSuccessTTL
		if fetch.err != nil {
			ttl = s.manifestFailureTTL
		}
		s.manifestCache = &manifestCacheEntry{manifest: fetch.manifest, err: fetch.err, expiresAt: time.Now().Add(ttl)}
	}
	s.manifestMu.Unlock()
	// Always release waiters, even when a panic prevented caching the result.
	close(fetch.done)
}

func (s *Service) fetchManifest(ctx context.Context) (*Manifest, error) {
	const allowMirrorForCheck = true
	return s.fetchFirstManifest(ctx, manifestSources(allowMirrorForCheck))
}

// fetchManifestForUpdate 拉取用于实际二进制更新的 manifest：
// 若配置了 Ed25519 公钥，则允许所有镜像源（随后强制验签）；
// 若尚未配置公钥，则仅向官方主/备源拉取，不信任第三方 CDN 镜像。
func (s *Service) fetchManifestForUpdate(ctx context.Context) (*Manifest, error) {
	_, hasKey, err := s.resolveUpdatePublicKey()
	if err != nil {
		return nil, err
	}
	return s.fetchFirstManifest(ctx, manifestSources(hasKey))
}

func manifestSources(allowMirror bool) []string {
	primaryURL := getEnv("RABBIT_UPDATE_MANIFEST_URL", updateManifestURL)
	fallbackURL := getEnv("RABBIT_UPDATE_MANIFEST_FALLBACK_URL", updateManifestFallbackURL)
	mirrorURL := ""
	if allowMirror {
		mirrorURL = getEnv("RABBIT_UPDATE_MANIFEST_MIRROR_URL", updateManifestMirrorURL)
		if lower := strings.ToLower(strings.TrimSpace(mirrorURL)); lower == "off" || lower == "-" {
			mirrorURL = ""
		}
	}

	var urls []string
	seen := make(map[string]bool)
	for _, manifestURL := range []string{primaryURL, fallbackURL, mirrorURL} {
		manifestURL = strings.TrimSpace(manifestURL)
		if manifestURL == "" || seen[manifestURL] {
			continue
		}
		seen[manifestURL] = true
		urls = append(urls, manifestURL)
	}

	return urls
}

func (s *Service) fetchFirstManifest(ctx context.Context, urls []string) (*Manifest, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type fetchResult struct {
		manifest *Manifest
		err      error
	}
	results := make(chan fetchResult, len(urls))
	for _, manifestURL := range urls {
		go func(url string) {
			manifest, err := s.fetchManifestFromURL(ctx, url)
			select {
			case results <- fetchResult{manifest: manifest, err: err}:
			case <-ctx.Done():
			}
		}(manifestURL)
	}

	var errs []string
	for range urls {
		select {
		case res := <-results:
			if res.err == nil {
				cancel()
				return res.manifest, nil
			}
			errs = append(errs, res.err.Error())
		case <-ctx.Done():
			return nil, fmt.Errorf("failed to fetch update manifest: %s", ctx.Err())
		}
	}

	return nil, fmt.Errorf("failed to fetch update manifest: %s", strings.Join(errs, "; "))
}

func (s *Service) fetchManifestFromURL(ctx context.Context, manifestURL string) (*Manifest, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "rabbit-panel")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request manifest from %s failed: %w", manifestURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("request manifest from %s failed: %s %s", manifestURL, resp.Status, strings.TrimSpace(string(body)))
	}

	var manifest Manifest
	if err := json.NewDecoder(resp.Body).Decode(&manifest); err != nil {
		return nil, fmt.Errorf("decode manifest from %s failed: %w", manifestURL, err)
	}
	if manifest.Version == "" {
		return nil, fmt.Errorf("manifest from %s missing version", manifestURL)
	}
	return &manifest, nil
}
