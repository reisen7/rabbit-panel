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

type manifestSource struct {
	url    string
	mirror bool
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
	return s.fetchManifestSources(ctx, resolveManifestSources(allowMirrorForCheck))
}

// fetchManifestForUpdate 拉取用于实际二进制更新的 manifest：
// 若配置了 Ed25519 公钥，则允许所有镜像源（随后强制验签）；
// 若尚未配置公钥，则仅向官方主/备源拉取，不信任第三方 CDN 镜像。
func (s *Service) fetchManifestForUpdate(ctx context.Context) (*Manifest, error) {
	_, hasKey, err := s.resolveUpdatePublicKey()
	if err != nil {
		return nil, err
	}
	return s.fetchManifestSources(ctx, resolveManifestSources(hasKey))
}

func resolveManifestSources(allowMirror bool) []manifestSource {
	primaryURL := strings.TrimSpace(getEnv("RABBIT_UPDATE_MANIFEST_URL", updateManifestURL))
	fallbackURL := strings.TrimSpace(getEnv("RABBIT_UPDATE_MANIFEST_FALLBACK_URL", updateManifestFallbackURL))
	mirrorURL := ""
	if allowMirror {
		mirrorURL = strings.TrimSpace(getEnv("RABBIT_UPDATE_MANIFEST_MIRROR_URL", updateManifestMirrorURL))
		if lower := strings.ToLower(mirrorURL); lower == "off" || lower == "-" {
			mirrorURL = ""
		}
	}

	seen := make(map[string]bool)
	sources := make([]manifestSource, 0, 3)
	for _, manifestURL := range []string{primaryURL, fallbackURL} {
		if manifestURL == "" || seen[manifestURL] {
			continue
		}
		seen[manifestURL] = true
		sources = append(sources, manifestSource{url: manifestURL})
	}
	// A mirror that duplicates an official URL is treated as official so it
	// never delays or shadows the official source.
	if mirrorURL != "" && !seen[mirrorURL] {
		sources = append(sources, manifestSource{url: mirrorURL, mirror: true})
	}
	return sources
}

func (s *Service) fetchManifestSources(ctx context.Context, sources []manifestSource) (*Manifest, error) {
	if len(sources) == 0 {
		return nil, errors.New("failed to fetch update manifest: no manifest sources configured")
	}

	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	type fetchResult struct {
		source   manifestSource
		manifest *Manifest
		err      error
	}
	results := make(chan fetchResult, len(sources))
	officialRemaining := 0
	for _, source := range sources {
		if !source.mirror {
			officialRemaining++
		}
		go func(source manifestSource) {
			manifest, err := s.fetchManifestFromURL(reqCtx, source.url)
			select {
			case results <- fetchResult{source: source, manifest: manifest, err: err}:
			case <-reqCtx.Done():
			}
		}(source)
	}

	var (
		errs           []string
		bestManifest   *Manifest
		bestIsOfficial bool
		mirrorManifest *Manifest
		mirrorReceived bool
		graceTimer     *time.Timer
		graceC         <-chan time.Time
	)
	defer func() {
		if graceTimer != nil {
			graceTimer.Stop()
		}
	}()

	for received := 0; received < len(sources); {
		select {
		case res := <-results:
			received++
			if !res.source.mirror {
				officialRemaining--
			}
			if res.err != nil {
				errs = append(errs, res.err.Error())
				if bestManifest != nil && officialRemaining == 0 {
					return bestManifest, nil
				}
				continue
			}

			bestManifest, bestIsOfficial = pickBetterManifest(bestManifest, bestIsOfficial, res.manifest, !res.source.mirror)
			if !res.source.mirror {
				if !mirrorReceived || officialRemaining == 0 {
					return bestManifest, nil
				}
				if cmp, err := compareVersions(res.manifest.Version, mirrorManifest.Version); err == nil && cmp > 0 {
					return bestManifest, nil
				}
				continue
			}

			mirrorManifest = res.manifest
			mirrorReceived = true
			if officialRemaining == 0 || s.mirrorGraceTimeout <= 0 {
				return bestManifest, nil
			}
			if graceTimer == nil {
				graceTimer = time.NewTimer(s.mirrorGraceTimeout)
				graceC = graceTimer.C
			}
		case <-graceC:
			if ctx.Err() != nil {
				return nil, fmt.Errorf("failed to fetch update manifest: %s", ctx.Err())
			}
			return bestManifest, nil
		case <-ctx.Done():
			return nil, fmt.Errorf("failed to fetch update manifest: %s", ctx.Err())
		}
	}
	if bestManifest != nil {
		return bestManifest, nil
	}
	return nil, fmt.Errorf("failed to fetch update manifest: %s", strings.Join(errs, "; "))
}

func pickBetterManifest(current *Manifest, currentOfficial bool, candidate *Manifest, candidateOfficial bool) (*Manifest, bool) {
	if current == nil {
		return candidate, candidateOfficial
	}
	comparison, err := compareVersions(candidate.Version, current.Version)
	if err == nil {
		if comparison > 0 {
			return candidate, candidateOfficial
		}
		if comparison < 0 {
			return current, currentOfficial
		}
	}
	if candidateOfficial && !currentOfficial {
		return candidate, true
	}
	return current, currentOfficial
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
