package update

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testManifestBody = `{"version":"9.9.9","release_url":"https://example.com/release"}`

func newManifestTestService() *Service {
	return New(nil, BuildInfo{Version: "1.0.0"}, "")
}

func newManifestServer(t *testing.T, delay time.Duration, hits *atomic.Int32, status int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if delay > 0 {
			time.Sleep(delay)
		}
		if status != http.StatusOK {
			w.WriteHeader(status)
			fmt.Fprintln(w, "boom")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, testManifestBody)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchManifestRacesFallback(t *testing.T) {
	var primaryHits, fallbackHits atomic.Int32
	primary := newManifestServer(t, 3*time.Second, &primaryHits, http.StatusOK)
	fallback := newManifestServer(t, 0, &fallbackHits, http.StatusOK)

	t.Setenv("RABBIT_UPDATE_MANIFEST_URL", primary.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_FALLBACK_URL", fallback.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_MIRROR_URL", "off")

	svc := newManifestTestService()
	start := time.Now()
	manifest, err := svc.fetchManifest(context.Background())
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("fetchManifest: %v", err)
	}
	if manifest.Version != "9.9.9" {
		t.Fatalf("unexpected version %q", manifest.Version)
	}
	if elapsed >= 1500*time.Millisecond {
		t.Fatalf("fetch took %v, expected the fast fallback to win", elapsed)
	}
}

func newVersionManifestServer(t *testing.T, delay time.Duration, version string, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			hits.Add(1)
		}
		if delay > 0 {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"version":%q,"release_url":"https://example.com/release"}`, version)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchManifestPrefersNewerOfficialOverStaleMirror(t *testing.T) {
	var mirrorHits, officialHits, fallbackHits atomic.Int32
	mirror := newVersionManifestServer(t, 0, "v2.3.11", &mirrorHits)
	official := newVersionManifestServer(t, 80*time.Millisecond, "v2.3.12", &officialHits)
	fallback := newManifestServer(t, 0, &fallbackHits, http.StatusInternalServerError)

	t.Setenv("RABBIT_UPDATE_MANIFEST_URL", official.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_FALLBACK_URL", fallback.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_MIRROR_URL", mirror.URL)

	svc := newManifestTestService()
	svc.mirrorGraceTimeout = 500 * time.Millisecond
	manifest, err := svc.fetchManifest(context.Background())
	if err != nil {
		t.Fatalf("fetchManifest: %v", err)
	}
	if manifest.Version != "v2.3.12" {
		t.Fatalf("got version %q, want newer official v2.3.12", manifest.Version)
	}
	if mirrorHits.Load() != 1 || officialHits.Load() != 1 {
		t.Fatalf("expected mirror and official each hit once, got mirror=%d official=%d", mirrorHits.Load(), officialHits.Load())
	}
}

func TestFetchManifestFallsBackToMirrorWhenOfficialUnavailable(t *testing.T) {
	t.Run("all official sources fail", func(t *testing.T) {
		var mirrorHits, failHits atomic.Int32
		mirror := newVersionManifestServer(t, 0, "v2.3.11", &mirrorHits)
		failing := newManifestServer(t, 0, &failHits, http.StatusInternalServerError)
		t.Setenv("RABBIT_UPDATE_MANIFEST_URL", failing.URL)
		t.Setenv("RABBIT_UPDATE_MANIFEST_FALLBACK_URL", failing.URL)
		t.Setenv("RABBIT_UPDATE_MANIFEST_MIRROR_URL", mirror.URL)

		svc := newManifestTestService()
		svc.mirrorGraceTimeout = 500 * time.Millisecond
		manifest, err := svc.fetchManifest(context.Background())
		if err != nil {
			t.Fatalf("fetchManifest: %v", err)
		}
		if manifest.Version != "v2.3.11" {
			t.Fatalf("got version %q, want mirror fallback v2.3.11", manifest.Version)
		}
	})

	t.Run("official exceeds mirror grace window", func(t *testing.T) {
		var mirrorHits, officialHits atomic.Int32
		mirror := newVersionManifestServer(t, 0, "v2.3.11", &mirrorHits)
		official := newVersionManifestServer(t, 5*time.Second, "v2.3.12", &officialHits)
		t.Setenv("RABBIT_UPDATE_MANIFEST_URL", official.URL)
		t.Setenv("RABBIT_UPDATE_MANIFEST_FALLBACK_URL", official.URL)
		t.Setenv("RABBIT_UPDATE_MANIFEST_MIRROR_URL", mirror.URL)

		svc := newManifestTestService()
		svc.mirrorGraceTimeout = 100 * time.Millisecond
		start := time.Now()
		manifest, err := svc.fetchManifest(context.Background())
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("fetchManifest: %v", err)
		}
		if manifest.Version != "v2.3.11" {
			t.Fatalf("got version %q, want mirror fallback v2.3.11", manifest.Version)
		}
		if elapsed < 70*time.Millisecond {
			t.Fatalf("returned after %v, expected to wait for the mirror grace window", elapsed)
		}
		if elapsed > 2*time.Second {
			t.Fatalf("mirror fallback took %v, expected bounded grace timeout", elapsed)
		}
	})
}

func TestFetchManifestReturnsOfficialWithoutWaitingForSlowMirror(t *testing.T) {
	var officialHits, mirrorHits atomic.Int32
	official := newVersionManifestServer(t, 0, "v2.3.12", &officialHits)
	mirror := newVersionManifestServer(t, 5*time.Second, "v2.3.11", &mirrorHits)

	t.Setenv("RABBIT_UPDATE_MANIFEST_URL", official.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_FALLBACK_URL", official.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_MIRROR_URL", mirror.URL)

	svc := newManifestTestService()
	start := time.Now()
	manifest, err := svc.fetchManifest(context.Background())
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("fetchManifest: %v", err)
	}
	if manifest.Version != "v2.3.12" {
		t.Fatalf("got version %q, want official v2.3.12", manifest.Version)
	}
	if elapsed > time.Second {
		t.Fatalf("official response took %v, expected immediate return without waiting for mirror", elapsed)
	}
}

func TestFetchManifestKeepsNewerMirrorWithinGrace(t *testing.T) {
	var mirrorHits, officialHits atomic.Int32
	mirror := newVersionManifestServer(t, 0, "v2.3.12", &mirrorHits)
	official := newVersionManifestServer(t, 80*time.Millisecond, "v2.3.11", &officialHits)

	t.Setenv("RABBIT_UPDATE_MANIFEST_URL", official.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_FALLBACK_URL", official.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_MIRROR_URL", mirror.URL)

	svc := newManifestTestService()
	svc.mirrorGraceTimeout = 500 * time.Millisecond
	manifest, err := svc.fetchManifest(context.Background())
	if err != nil {
		t.Fatalf("fetchManifest: %v", err)
	}
	if manifest.Version != "v2.3.12" {
		t.Fatalf("got version %q, want newer mirror v2.3.12", manifest.Version)
	}
}

func TestSelectNewerManifestPrefersOfficialOnTie(t *testing.T) {
	cases := []struct {
		name     string
		official string
		mirror   string
		want     string
	}{
		{"official newer", "v2.3.12", "v2.3.11", "official"},
		{"mirror newer", "v2.3.11", "v2.3.12", "mirror"},
		{"same version prefers official", "v2.3.12", "v2.3.12", "official"},
		{"invalid official version falls back to official", "dev", "v2.3.12", "official"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			official := &Manifest{Version: tc.official, ReleaseName: "official"}
			mirror := &Manifest{Version: tc.mirror, ReleaseName: "mirror"}
			got, _ := pickBetterManifest(mirror, false, official, true)
			if got.ReleaseName != tc.want {
				t.Fatalf("selected %q, want %q", got.ReleaseName, tc.want)
			}
		})
	}
}

func TestResolveManifestSourcesTreatsDuplicateMirrorAsOfficial(t *testing.T) {
	t.Setenv("RABBIT_UPDATE_MANIFEST_URL", "https://official.example/latest.json")
	t.Setenv("RABBIT_UPDATE_MANIFEST_FALLBACK_URL", "https://fallback.example/latest.json")
	t.Setenv("RABBIT_UPDATE_MANIFEST_MIRROR_URL", "https://official.example/latest.json")

	sources := resolveManifestSources(true)
	if len(sources) != 2 {
		t.Fatalf("got %d sources, want 2 deduplicated sources", len(sources))
	}
	for i, source := range sources {
		if source.mirror {
			t.Fatalf("source %d (%s) must be treated as official", i, source.url)
		}
	}
}

func TestGetManifestCachesSuccess(t *testing.T) {
	var hits atomic.Int32
	srv := newManifestServer(t, 0, &hits, http.StatusOK)
	t.Setenv("RABBIT_UPDATE_MANIFEST_URL", srv.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_FALLBACK_URL", srv.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_MIRROR_URL", "off")

	svc := newManifestTestService()
	if _, err := svc.getManifest(context.Background(), false); err != nil {
		t.Fatalf("first getManifest: %v", err)
	}
	if _, err := svc.getManifest(context.Background(), false); err != nil {
		t.Fatalf("second getManifest: %v", err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("server hit %d times, expected 1 (cache)", got)
	}
}

func TestGetManifestForceBypassesCache(t *testing.T) {
	var hits atomic.Int32
	srv := newManifestServer(t, 0, &hits, http.StatusOK)
	t.Setenv("RABBIT_UPDATE_MANIFEST_URL", srv.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_FALLBACK_URL", srv.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_MIRROR_URL", "off")

	svc := newManifestTestService()
	if _, err := svc.getManifest(context.Background(), false); err != nil {
		t.Fatalf("first getManifest: %v", err)
	}
	if _, err := svc.getManifest(context.Background(), true); err != nil {
		t.Fatalf("forced getManifest: %v", err)
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("server hit %d times, expected 2 (force refetch)", got)
	}
}

func TestGetManifestCachesFailure(t *testing.T) {
	var hits atomic.Int32
	srv := newManifestServer(t, 0, &hits, http.StatusInternalServerError)
	t.Setenv("RABBIT_UPDATE_MANIFEST_URL", srv.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_FALLBACK_URL", srv.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_MIRROR_URL", "off")

	svc := newManifestTestService()
	if _, err := svc.getManifest(context.Background(), false); err == nil {
		t.Fatal("expected error from failing server")
	}
	if _, err := svc.getManifest(context.Background(), false); err == nil {
		t.Fatal("expected cached error within failure TTL")
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("server hit %d times, expected 1 (failure cache)", got)
	}
}

func TestGetManifestConcurrentSingleFetch(t *testing.T) {
	var hits atomic.Int32
	srv := newManifestServer(t, 50*time.Millisecond, &hits, http.StatusOK)
	t.Setenv("RABBIT_UPDATE_MANIFEST_URL", srv.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_FALLBACK_URL", srv.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_MIRROR_URL", "off")

	svc := newManifestTestService()
	const callers = 5
	var wg sync.WaitGroup
	errs := make([]error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = svc.getManifest(context.Background(), false)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("caller %d: %v", i, err)
		}
	}
	// 并发共享同一次抓取；首个成功即取消的竞争下主+备合计命中数 ≤2。
	if got := hits.Load(); got > 2 {
		t.Fatalf("server hit %d times, expected <=2 for %d concurrent callers", got, callers)
	}
}

func TestFetchManifestReturnsErrorWhenCallerCancelsDuringMirrorGrace(t *testing.T) {
	mirror := newVersionManifestServer(t, 0, "v2.3.11", nil)
	primary := newVersionManifestServer(t, 5*time.Second, "v2.3.12", nil)

	t.Setenv("RABBIT_UPDATE_MANIFEST_URL", primary.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_FALLBACK_URL", primary.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_MIRROR_URL", mirror.URL)

	svc := newManifestTestService()
	svc.mirrorGraceTimeout = 2 * time.Second

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(40 * time.Millisecond)
		cancel()
	}()

	manifest, err := svc.fetchManifest(ctx)
	if err == nil {
		t.Fatalf("expected cancellation error, got manifest %+v", manifest)
	}
}

func TestFetchManifestWaitsForSecondOfficialWhenFirstOfficialMatchesStaleMirror(t *testing.T) {
	mirror := newVersionManifestServer(t, 0, "v2.3.11", nil)
	primary := newVersionManifestServer(t, 30*time.Millisecond, "v2.3.11", nil)
	fallback := newVersionManifestServer(t, 80*time.Millisecond, "v2.3.12", nil)

	t.Setenv("RABBIT_UPDATE_MANIFEST_URL", primary.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_FALLBACK_URL", fallback.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_MIRROR_URL", mirror.URL)

	svc := newManifestTestService()
	svc.mirrorGraceTimeout = 500 * time.Millisecond

	manifest, err := svc.fetchManifest(context.Background())
	if err != nil {
		t.Fatalf("fetchManifest: %v", err)
	}
	if manifest.Version != "v2.3.12" {
		t.Fatalf("expected fallback v2.3.12 to beat stale primary/mirror, got %q", manifest.Version)
	}
}
