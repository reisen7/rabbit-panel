package container

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"

	dockerrepo "rabbit-panel/repository/docker"
	filerepo "rabbit-panel/repository/file"
	dockerservice "rabbit-panel/service/docker"
)

type updatesTestRegistryRepo struct {
	filerepo.Repository
	records map[string]*filerepo.RegistryRecord
}

func (r *updatesTestRegistryRepo) LoadRegistries() (map[string]*filerepo.RegistryRecord, error) {
	result := make(map[string]*filerepo.RegistryRecord, len(r.records))
	for key, record := range r.records {
		copied := *record
		result[key] = &copied
	}
	return result, nil
}

func (r *updatesTestRegistryRepo) SaveRegistries(registries map[string]*filerepo.RegistryRecord) error {
	r.records = make(map[string]*filerepo.RegistryRecord, len(registries))
	for key, record := range registries {
		copied := *record
		r.records[key] = &copied
	}
	return nil
}

type updatesTestDocker struct {
	dockerrepo.Repository
	list         []types.Container
	inspects     map[string]types.ContainerJSON
	inspectErrs  map[string]error
	images       map[string]types.ImageInspect
	imageErrs    map[string]error
	listErr      error
	inspectCalls atomic.Int32
}

func (d *updatesTestDocker) ContainerList(context.Context, types.ContainerListOptions) ([]types.Container, error) {
	if d.listErr != nil {
		return nil, d.listErr
	}
	return d.list, nil
}

func (d *updatesTestDocker) ContainerInspect(_ context.Context, id string) (types.ContainerJSON, error) {
	d.inspectCalls.Add(1)
	if err := d.inspectErrs[id]; err != nil {
		return types.ContainerJSON{}, err
	}
	info, ok := d.inspects[id]
	if !ok {
		return types.ContainerJSON{}, errors.New("No such container")
	}
	return info, nil
}

func (d *updatesTestDocker) ImageInspectWithRaw(_ context.Context, imageID string) (types.ImageInspect, []byte, error) {
	if err := d.imageErrs[imageID]; err != nil {
		return types.ImageInspect{}, nil, err
	}
	image, ok := d.images[imageID]
	if !ok {
		return types.ImageInspect{}, nil, errors.New("No such image")
	}
	return image, nil, nil
}

func testDigest(fill string) string {
	return "sha256:" + strings.Repeat(fill, 64)
}

func testContainerInfo(id, name, image, imageID string) types.ContainerJSON {
	return types.ContainerJSON{
		ContainerJSONBase: &types.ContainerJSONBase{
			ID:         id,
			Name:       "/" + name,
			Image:      imageID,
			State:      &types.ContainerState{},
			HostConfig: &container.HostConfig{},
		},
		Config: &container.Config{Image: image},
	}
}

func TestParseRegistryImageRefNormalizesAndRejectsInvalidRefs(t *testing.T) {
	valid := []struct {
		raw  string
		host string
		repo string
		tag  string
	}{
		{"nginx", "registry-1.docker.io", "library/nginx", "latest"},
		{"nginx:1.25", "registry-1.docker.io", "library/nginx", "1.25"},
		{"user/app:v1", "registry-1.docker.io", "user/app", "v1"},
		{"docker.io/nginx", "registry-1.docker.io", "library/nginx", "latest"},
		{"index.docker.io/user/app:tag", "registry-1.docker.io", "user/app", "tag"},
		{"ghcr.io/org/app:tag", "ghcr.io", "org/app", "tag"},
		{"localhost:5000/app:dev", "localhost:5000", "app", "dev"},
		{"registry.example.com:5000/org/app", "registry.example.com:5000", "org/app", "latest"},
	}
	for _, tc := range valid {
		ref, err := parseRegistryImageRef(tc.raw)
		if err != nil {
			t.Fatalf("%q: unexpected error %v", tc.raw, err)
		}
		if ref.host != tc.host || ref.repository != tc.repo || ref.tag != tc.tag || ref.pinnedDigest {
			t.Fatalf("%q: got %+v", tc.raw, ref)
		}
	}

	pinned, err := parseRegistryImageRef("nginx@sha256:" + strings.Repeat("a", 64))
	if err != nil || !pinned.pinnedDigest {
		t.Fatalf("pinned reference rejected: %+v %v", pinned, err)
	}

	invalid := []string{
		"",
		" ",
		"sha256:" + strings.Repeat("a", 64),
		"nginx:latest?x=1",
		"nginx#tag",
		"../nginx",
		"nginx:../evil",
		"ghcr.io/Org/App:tag",
		"nginx:",
		"nginx@sha512:abc",
		"nginx@sha256:",
		"http://ghcr.io/org/app:tag",
		"nginx latest",
		"nginx:latest\n",
		"ghcr.io/org//app",
		"ghcr.io/org/app:../tag",
	}
	for _, raw := range invalid {
		if _, err := parseRegistryImageRef(raw); err == nil {
			t.Fatalf("%q: expected parse error", raw)
		}
	}
}

func TestCheckContainerUpdatesSkipsLocalPinnedAndInvalidWithoutRegistry(t *testing.T) {
	var remoteHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remoteHits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	localImage := testDigest("a")
	info := testContainerInfo("local", "local", "nginx:latest", "img-local")
	pinned := testContainerInfo("pinned", "pinned", "nginx@sha256:"+strings.Repeat("b", 64), "img-pinned")
	invalid := testContainerInfo("invalid", "invalid", "sha256:"+strings.Repeat("c", 64), "img-invalid")

	docker := &updatesTestDocker{
		list: []types.Container{
			{ID: "local", Names: []string{"/local"}, Image: "nginx:latest"},
			{ID: "pinned", Names: []string{"/pinned"}, Image: pinned.Config.Image},
			{ID: "invalid", Names: []string{"/invalid"}, Image: invalid.Config.Image},
		},
		inspects: map[string]types.ContainerJSON{
			"local":   info,
			"pinned":  pinned,
			"invalid": invalid,
		},
		images: map[string]types.ImageInspect{
			"img-local": {Os: "linux", Architecture: "amd64", RepoDigests: nil},
		},
	}
	svc := New(docker, nil)
	svc.registryBaseOverride = server.URL

	response, err := svc.CheckContainerUpdates(context.Background(), nil, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if remoteHits.Load() != 0 {
		t.Fatalf("local-only scan hit registry %d times", remoteHits.Load())
	}
	if len(response.Items) != 3 || response.Summary.Skipped != 3 || response.Summary.UpdateAvailable != 0 {
		t.Fatalf("unexpected response: %+v", response)
	}
	if response.Items[0].Status != "skipped" || response.Items[0].Reason != "local_image" || response.Items[0].LocalDigest != "" {
		t.Fatalf("local item: %+v", response.Items[0])
	}
	if response.Items[1].Status != "skipped" || response.Items[1].Reason != "pinned_digest" {
		t.Fatalf("pinned item: %+v", response.Items[1])
	}
	if response.Items[2].Status != "skipped" || response.Items[2].Reason != "invalid_ref" {
		t.Fatalf("invalid item: %+v", response.Items[2])
	}
	if response.CheckedAt == "" || response.Items[0].CheckedAt != response.CheckedAt {
		t.Fatalf("checkedAt missing: %+v", response)
	}
	_ = localImage
}

func TestCheckContainerUpdatesAnonymousBearerToken(t *testing.T) {
	localDigest := testDigest("a")
	remoteDigest := testDigest("b")
	var server *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("anonymous token request unexpectedly sent auth")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"token":"anon-token"}`)
	})
	mux.HandleFunc("/v2/library/nginx/manifests/latest", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead {
			t.Errorf("unexpected method %s", r.Method)
		}
		for _, accept := range []string{
			"application/vnd.oci.image.index.v1+json",
			"application/vnd.docker.distribution.manifest.list.v2+json",
			"application/vnd.oci.image.manifest.v1+json",
			"application/vnd.docker.distribution.manifest.v2+json",
		} {
			if !strings.Contains(r.Header.Get("Accept"), accept) {
				t.Errorf("missing accept header %s", accept)
			}
		}
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("Www-Authenticate", fmt.Sprintf(`Bearer realm="%s/token",service="registry",scope="repository:library/nginx:pull"`, server.URL))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get("Authorization") != "Bearer anon-token" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Docker-Content-Digest", remoteDigest)
		w.Header().Set("Content-Type", "application/vnd.docker.distribution.manifest.v2+json")
		w.WriteHeader(http.StatusOK)
	})
	server = httptest.NewServer(mux)
	defer server.Close()

	docker := &updatesTestDocker{
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "web", "nginx:latest", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {Os: "linux", Architecture: "amd64", RepoDigests: []string{"nginx@" + localDigest}},
		},
	}
	svc := New(docker, nil)
	svc.registryBaseOverride = server.URL

	response, err := svc.CheckContainerUpdates(context.Background(), nil, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Status != "update_available" || response.Summary.UpdateAvailable != 1 {
		t.Fatalf("unexpected response: %+v", response)
	}
	if response.Items[0].LocalDigest != localDigest || response.Items[0].RemoteDigest != remoteDigest {
		t.Fatalf("digests: %+v", response.Items[0])
	}
}

func TestCheckContainerUpdatesAuthenticatedBearerTokenAndCredentialLookup(t *testing.T) {
	localDigest := testDigest("c")
	registryRepo := &updatesTestRegistryRepo{records: map[string]*filerepo.RegistryRecord{
		"https://ghcr.io": {URL: "https://ghcr.io", Username: "robot", Password: "s3cret-pass"},
	}}
	registrySvc := dockerservice.NewRegistryService(registryRepo)
	username, password, insecure, found := registrySvc.CredentialsForImage("ghcr.io/org/app:v1")
	if !found || username != "robot" || password != "s3cret-pass" || insecure {
		t.Fatalf("credentials lookup: %q %q %v %v", username, password, insecure, found)
	}
	stored, _ := registryRepo.LoadRegistries()
	if stored["https://ghcr.io"].Password != "s3cret-pass" {
		t.Fatal("credential lookup mutated stored secret")
	}

	var server *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "robot" || pass != "s3cret-pass" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"token":"auth-token"}`)
	})
	mux.HandleFunc("/v2/org/app/manifests/v1", func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "":
			w.Header().Set("Www-Authenticate", fmt.Sprintf(`Bearer realm="%s/token",service="registry",scope="repository:org/app:pull"`, server.URL))
			w.WriteHeader(http.StatusUnauthorized)
		case "Bearer auth-token":
			w.Header().Set("Docker-Content-Digest", localDigest)
			w.Header().Set("Content-Type", "application/vnd.docker.distribution.manifest.v2+json")
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	})
	server = httptest.NewServer(mux)
	defer server.Close()

	docker := &updatesTestDocker{
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "app", "ghcr.io/org/app:v1", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {Os: "linux", Architecture: "amd64", RepoDigests: []string{"ghcr.io/org/app@" + localDigest}},
		},
	}
	svc := New(docker, nil)
	svc.registryBaseOverride = server.URL

	response, err := svc.CheckContainerUpdates(context.Background(), registrySvc, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Status != "up_to_date" || response.Summary.UpToDate != 1 {
		t.Fatalf("unexpected response: %+v", response)
	}
	if response.Items[0].LocalDigest != localDigest || response.Items[0].RemoteDigest != localDigest {
		t.Fatalf("digests: %+v", response.Items[0])
	}
}

func TestCheckContainerUpdatesMultiArchIndexPreventsFalsePositive(t *testing.T) {
	for _, tc := range []struct {
		name         string
		localDigest  string
		indexDigests []string
		contentType  string
		wantStatus   string
		wantGetCount int32
		directMatch  bool
	}{
		{
			name:         "matching platform digest is up to date",
			localDigest:  testDigest("a"),
			indexDigests: []string{testDigest("a"), testDigest("c")},
			contentType:  "application/vnd.oci.image.index.v1+json",
			wantStatus:   "up_to_date",
			wantGetCount: 1,
		},
		{
			name:         "unmatched platform digest reports update",
			localDigest:  testDigest("d"),
			indexDigests: []string{testDigest("e"), testDigest("f")},
			contentType:  "application/vnd.docker.distribution.manifest.list.v2+json",
			wantStatus:   "update_available",
			wantGetCount: 1,
		},
		{
			name:         "direct index digest match skips index download",
			localDigest:  testDigest("9"),
			contentType:  "application/vnd.oci.image.index.v1+json",
			wantStatus:   "up_to_date",
			wantGetCount: 0,
			directMatch:  true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			indexDigest := testDigest("8")
			if tc.directMatch {
				indexDigest = tc.localDigest
			}
			var getCount atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodHead:
					w.Header().Set("Docker-Content-Digest", indexDigest)
					w.Header().Set("Content-Type", tc.contentType)
					w.WriteHeader(http.StatusOK)
				case http.MethodGet:
					getCount.Add(1)
					w.Header().Set("Content-Type", tc.contentType)
					manifests := make([]map[string]any, 0, len(tc.indexDigests))
					platforms := []string{"linux/amd64", "linux/arm64"}
					for i, digest := range tc.indexDigests {
						osName, arch, _ := strings.Cut(platforms[i], "/")
						manifests = append(manifests, map[string]any{
							"digest":   digest,
							"platform": map[string]string{"os": osName, "architecture": arch},
						})
					}
					encoded, err := json.Marshal(manifests)
					if err != nil {
						t.Fatal(err)
					}
					fmt.Fprintf(w, `{"manifests":%s}`, encoded)
				default:
					w.WriteHeader(http.StatusMethodNotAllowed)
				}
			}))
			defer server.Close()

			docker := &updatesTestDocker{
				inspects: map[string]types.ContainerJSON{
					"c1": testContainerInfo("c1", "web", "nginx:latest", "img-1"),
				},
				images: map[string]types.ImageInspect{
					"img-1": {Os: "linux", Architecture: "amd64", RepoDigests: []string{"nginx@" + tc.localDigest}},
				},
			}
			svc := New(docker, nil)
			svc.registryBaseOverride = server.URL

			response, err := svc.CheckContainerUpdates(context.Background(), nil, "c1", false)
			if err != nil {
				t.Fatal(err)
			}
			if len(response.Items) != 1 || response.Items[0].Status != tc.wantStatus {
				t.Fatalf("unexpected response: %+v", response)
			}
			if response.Items[0].RemoteDigest != indexDigest {
				t.Fatalf("remote digest = %q, want %q", response.Items[0].RemoteDigest, indexDigest)
			}
			if getCount.Load() != tc.wantGetCount {
				t.Fatalf("index GET count = %d, want %d", getCount.Load(), tc.wantGetCount)
			}
		})
	}
}

func TestCheckContainerUpdatesCacheRefreshAndDedup(t *testing.T) {
	localDigest := testDigest("a")
	remoteDigest := testDigest("b")
	var headCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead {
			t.Errorf("unexpected method %s", r.Method)
		}
		headCount.Add(1)
		w.Header().Set("Docker-Content-Digest", remoteDigest)
		w.Header().Set("Content-Type", "application/vnd.docker.distribution.manifest.v2+json")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	docker := &updatesTestDocker{
		list: []types.Container{
			{ID: "c1", Names: []string{"/one"}, Image: "nginx:latest"},
			{ID: "c2", Names: []string{"/two"}, Image: "docker.io/library/nginx:latest"},
		},
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "one", "nginx:latest", "img-1"),
			"c2": testContainerInfo("c2", "two", "docker.io/library/nginx:latest", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {Os: "linux", Architecture: "amd64", RepoDigests: []string{"nginx@" + localDigest}},
		},
	}
	svc := New(docker, nil)
	svc.registryBaseOverride = server.URL

	first, err := svc.CheckContainerUpdates(context.Background(), nil, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if headCount.Load() != 1 || len(first.Items) != 2 || first.Summary.UpdateAvailable != 2 {
		t.Fatalf("first scan: heads=%d summary=%+v items=%+v", headCount.Load(), first.Summary, first.Items)
	}
	for _, item := range first.Items {
		if item.Status != "update_available" || item.RemoteDigest != remoteDigest || item.LocalDigest != localDigest {
			t.Fatalf("first scan item: %+v", item)
		}
		// Different raw references share one cached remote lookup.
		if item.ContainerID == "c1" && item.Image != "nginx:latest" {
			t.Fatalf("unexpected image %q", item.Image)
		}
	}

	second, err := svc.CheckContainerUpdates(context.Background(), nil, "", false)
	if err != nil || headCount.Load() != 1 || second.Summary.UpdateAvailable != 2 {
		t.Fatalf("cache hit: err=%v heads=%d summary=%+v", err, headCount.Load(), second.Summary)
	}
	third, err := svc.CheckContainerUpdates(context.Background(), nil, "", true)
	if err != nil || headCount.Load() != 2 || third.Summary.UpdateAvailable != 2 {
		t.Fatalf("refresh bypass: err=%v heads=%d summary=%+v", err, headCount.Load(), third.Summary)
	}
	svc.InvalidateImageUpdateCache("docker.io/library/nginx:latest")
	fourth, err := svc.CheckContainerUpdates(context.Background(), nil, "", false)
	if err != nil || headCount.Load() != 3 || fourth.Summary.UpdateAvailable != 2 {
		t.Fatalf("cache invalidation: err=%v heads=%d summary=%+v", err, headCount.Load(), fourth.Summary)
	}
}

// hostMappedTransport routes virtual test hostnames to real local listeners so
// redirect tests can exercise cross-host behavior without using blocked loopback
// host:port origins.
func hostMappedTransport(routes map[string]string) *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if target, ok := routes[addr]; ok {
				addr = target
			}
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}
}

func TestCheckContainerUpdatesRedirectStripsAuthorization(t *testing.T) {
	const primaryURL = "http://registry.example.test"
	const redirectURL = "http://redirect.example.test"
	localDigest := testDigest("a")
	var forwardedAuth atomic.Value
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwardedAuth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Docker-Content-Digest", localDigest)
		w.Header().Set("Content-Type", "application/vnd.docker.distribution.manifest.v2+json")
		w.WriteHeader(http.StatusOK)
	}))
	defer redirectTarget.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"token":"redirect-token"}`)
	})
	mux.HandleFunc("/v2/library/nginx/manifests/latest", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("Www-Authenticate", fmt.Sprintf(`Bearer realm="%s/token",service="registry",scope="repository:library/nginx:pull"`, primaryURL))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get("Authorization") != "Bearer redirect-token" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		http.Redirect(w, r, redirectURL+r.URL.Path, http.StatusFound)
	})
	primary := httptest.NewServer(mux)
	defer primary.Close()

	docker := &updatesTestDocker{
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "web", "nginx:latest", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {Os: "linux", Architecture: "amd64", RepoDigests: []string{"nginx@" + localDigest}},
		},
	}
	svc := New(docker, nil)
	svc.registryBaseOverride = primaryURL
	svc.updateHTTPClient = &http.Client{Transport: hostMappedTransport(map[string]string{
		"registry.example.test:80": primary.Listener.Addr().String(),
		"redirect.example.test:80": redirectTarget.Listener.Addr().String(),
	})}

	response, err := svc.CheckContainerUpdates(context.Background(), nil, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Status != "up_to_date" {
		t.Fatalf("unexpected response: %+v", response)
	}
	if got := forwardedAuth.Load(); got != "" {
		t.Fatalf("Authorization header was forwarded across hosts: %v", got)
	}
}

func TestCheckContainerUpdatesRedirectLimitsAndSanitizedErrors(t *testing.T) {
	t.Run("redirect to non-http scheme is rejected", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "ftp://example.com/manifest", http.StatusFound)
		}))
		defer server.Close()
		status, errorText := checkSingleOutcome(t, server.URL, "nginx:latest", nil)
		if status != "error" || !strings.Contains(errorText, "unsupported redirect scheme") {
			t.Fatalf("unexpected result: status=%s error=%q", status, errorText)
		}
	})

	t.Run("too many redirects are rejected", func(t *testing.T) {
		var hits atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			http.Redirect(w, r, r.URL.Path, http.StatusFound)
		}))
		defer server.Close()
		status, errorText := checkSingleOutcome(t, server.URL, "nginx:latest", nil)
		if status != "error" || !strings.Contains(errorText, "too many redirects") {
			t.Fatalf("unexpected result: status=%s error=%q", status, errorText)
		}
		if hits.Load() > 5 {
			t.Fatalf("redirect chain was not bounded: %d", hits.Load())
		}
	})

	t.Run("token and password are never included in errors", func(t *testing.T) {
		var server *httptest.Server
		mux := http.NewServeMux()
		mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"error":"bad password top-secret-password leaked-token-xyz"}`)
		})
		mux.HandleFunc("/v2/org/app/manifests/v1", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Www-Authenticate", fmt.Sprintf(`Bearer realm="%s/token",service="registry"`, server.URL))
			w.WriteHeader(http.StatusUnauthorized)
		})
		server = httptest.NewServer(mux)
		defer server.Close()

		registryRepo := &updatesTestRegistryRepo{records: map[string]*filerepo.RegistryRecord{
			"https://registry.example.com": {URL: "https://registry.example.com", Username: "user", Password: "top-secret-password"},
		}}
		registrySvc := dockerservice.NewRegistryService(registryRepo)
		status, errorText := checkSingleOutcome(t, server.URL, "registry.example.com/org/app:v1", registrySvc)
		if status != "error" || errorText == "" {
			t.Fatalf("unexpected result: status=%s error=%q", status, errorText)
		}
		if strings.Contains(errorText, "top-secret-password") || strings.Contains(errorText, "leaked-token-xyz") {
			t.Fatalf("error leaked secret: %q", errorText)
		}
	})
}

func checkSingleOutcome(t *testing.T, baseURL, image string, registrySvc *dockerservice.RegistryService) (string, string) {
	t.Helper()
	localDigest := testDigest("a")
	repoDigest := "nginx@" + localDigest
	if strings.Contains(image, "registry.example.com") {
		repoDigest = "registry.example.com/org/app@" + localDigest
	}
	docker := &updatesTestDocker{
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "web", image, "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {Os: "linux", Architecture: "amd64", RepoDigests: []string{repoDigest}},
		},
	}
	svc := New(docker, nil)
	svc.registryBaseOverride = baseURL
	response, err := svc.CheckContainerUpdates(context.Background(), registrySvc, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 {
		t.Fatalf("unexpected items: %+v", response.Items)
	}
	return response.Items[0].Status, response.Items[0].Error
}

func TestCheckContainerUpdatesBoundedWorkersAndScanCap(t *testing.T) {
	t.Run("worker pool is bounded to four", func(t *testing.T) {
		const containerCount = 8
		digestByPath := map[string]string{}
		list := make([]types.Container, 0, containerCount)
		inspects := map[string]types.ContainerJSON{}
		images := map[string]types.ImageInspect{}
		for i := 0; i < containerCount; i++ {
			id := fmt.Sprintf("c%d", i)
			imageID := fmt.Sprintf("img-%d", i)
			repo := fmt.Sprintf("ghcr.io/org/app%d", i)
			localDigest := fmt.Sprintf("sha256:%064x", i+1)
			list = append(list, types.Container{ID: id, Names: []string{"/app"}, Image: repo + ":v1"})
			inspects[id] = testContainerInfo(id, "app", repo+":v1", imageID)
			images[imageID] = types.ImageInspect{Os: "linux", Architecture: "amd64", RepoDigests: []string{repo + "@" + localDigest}}
			digestByPath[fmt.Sprintf("/v2/org/app%d/manifests/v1", i)] = localDigest
		}
		var current, peak atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			now := current.Add(1)
			for {
				seen := peak.Load()
				if now <= seen || peak.CompareAndSwap(seen, now) {
					break
				}
			}
			time.Sleep(25 * time.Millisecond)
			current.Add(-1)
			w.Header().Set("Docker-Content-Digest", digestByPath[r.URL.Path])
			w.Header().Set("Content-Type", "application/vnd.docker.distribution.manifest.v2+json")
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		docker := &updatesTestDocker{list: list, inspects: inspects, images: images}
		svc := New(docker, nil)
		svc.registryBaseOverride = server.URL
		response, err := svc.CheckContainerUpdates(context.Background(), nil, "", false)
		if err != nil {
			t.Fatal(err)
		}
		if len(response.Items) != containerCount || response.Summary.UpToDate != containerCount {
			t.Fatalf("unexpected response: %+v", response)
		}
		if peak.Load() > maxImageUpdateWorkers {
			t.Fatalf("worker peak = %d, want <= %d", peak.Load(), maxImageUpdateWorkers)
		}
	})

	t.Run("scan is capped at one hundred containers", func(t *testing.T) {
		list := make([]types.Container, 0, 105)
		inspects := map[string]types.ContainerJSON{}
		for i := 0; i < 105; i++ {
			id := fmt.Sprintf("c%d", i)
			list = append(list, types.Container{ID: id, Names: []string{"/app"}, Image: "nginx:latest"})
			inspects[id] = testContainerInfo(id, "app", "nginx:latest", "shared-img")
		}
		docker := &updatesTestDocker{
			list:     list,
			inspects: inspects,
			images: map[string]types.ImageInspect{
				"shared-img": {Os: "linux", Architecture: "amd64", RepoDigests: nil},
			},
		}
		response, err := New(docker, nil).CheckContainerUpdates(context.Background(), nil, "", false)
		if err != nil {
			t.Fatal(err)
		}
		if len(response.Items) != maxContainerUpdateScan || docker.inspectCalls.Load() != maxContainerUpdateScan {
			t.Fatalf("scanned %d items, %d inspects", len(response.Items), docker.inspectCalls.Load())
		}
	})
}

func TestCheckContainerUpdatesMissingSingleContainerReturnsNotFound(t *testing.T) {
	docker := &updatesTestDocker{}
	_, err := New(docker, nil).CheckContainerUpdates(context.Background(), nil, "missing", false)
	if !errors.Is(err, ErrContainerNotFound) {
		t.Fatalf("err = %v, want ErrContainerNotFound", err)
	}
}

type updatesRecordingTransport struct {
	base      http.RoundTripper
	mu        sync.Mutex
	hosts     []string
	authHosts []string
}

func (t *updatesRecordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.mu.Lock()
	t.hosts = append(t.hosts, req.URL.Host)
	if req.Header.Get("Authorization") != "" {
		t.authHosts = append(t.authHosts, req.URL.Host)
	}
	t.mu.Unlock()
	return t.base.RoundTrip(req)
}

func TestCheckContainerUpdatesRejectsUntrustedHTTPSRealmWithoutCredentials(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Www-Authenticate", `Bearer realm="https://evil.example.com/token",service="registry"`)
		w.WriteHeader(http.StatusUnauthorized)
		_ = server
	}))
	defer server.Close()

	docker := &updatesTestDocker{
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "app", "registry.example.com/org/app:v1", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {Os: "linux", Architecture: "amd64", RepoDigests: []string{"registry.example.com/org/app@" + testDigest("a")}},
		},
	}
	registryRepo := &updatesTestRegistryRepo{records: map[string]*filerepo.RegistryRecord{
		"https://registry.example.com": {URL: "https://registry.example.com", Username: "user", Password: "secret-pass"},
	}}
	registrySvc := dockerservice.NewRegistryService(registryRepo)
	recorder := &updatesRecordingTransport{base: http.DefaultTransport}
	svc := New(docker, nil)
	svc.registryBaseOverride = server.URL
	svc.updateHTTPClient = &http.Client{Transport: recorder}

	response, err := svc.CheckContainerUpdates(context.Background(), registrySvc, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Status != updateStatusError {
		t.Fatalf("unexpected response: %+v", response)
	}
	if !strings.Contains(response.Items[0].Error, "not trusted") {
		t.Fatalf("unexpected error: %q", response.Items[0].Error)
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	for _, host := range recorder.hosts {
		if strings.Contains(host, "evil.example.com") {
			t.Fatalf("request sent to untrusted realm host %q", host)
		}
	}
	if len(recorder.authHosts) != 0 {
		t.Fatalf("credentials were sent to %v", recorder.authHosts)
	}
}

func TestCheckContainerUpdatesRejectsLoopbackHTTPRealmFromRemoteRegistry(t *testing.T) {
	var tokenHits atomic.Int32
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenHits.Add(1)
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, `{"token":"leaked-token"}`)
	}))
	defer tokenServer.Close()

	var registryServer *httptest.Server
	registryServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Www-Authenticate", fmt.Sprintf(`Bearer realm="%s/token",service="registry"`, tokenServer.URL))
		w.WriteHeader(http.StatusUnauthorized)
		_ = registryServer
	}))
	defer registryServer.Close()

	docker := &updatesTestDocker{
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "app", "ghcr.io/org/app:v1", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {Os: "linux", Architecture: "amd64", RepoDigests: []string{"ghcr.io/org/app@" + testDigest("a")}},
		},
	}
	recorder := &updatesRecordingTransport{base: http.DefaultTransport}
	svc := New(docker, nil)
	svc.registryBaseOverride = registryServer.URL
	svc.updateHTTPClient = &http.Client{Transport: recorder}

	response, err := svc.CheckContainerUpdates(context.Background(), nil, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Status != updateStatusError {
		t.Fatalf("unexpected response: %+v", response)
	}
	if tokenHits.Load() != 0 {
		t.Fatalf("loopback realm received %d requests", tokenHits.Load())
	}
	if _, err := svc.validateTrustedRealmURL("ghcr.io", tokenServer.URL+"/token", false, false); err == nil {
		t.Fatal("remote registry accepted loopback HTTP realm")
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if len(recorder.authHosts) != 0 {
		t.Fatalf("credentials were sent to %v", recorder.authHosts)
	}
}

func TestCheckContainerUpdatesRejectsRedirectSchemeDowngrade(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	primary := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusFound)
	}))
	defer primary.Close()

	docker := &updatesTestDocker{
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "web", "nginx:latest", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {Os: "linux", Architecture: "amd64", RepoDigests: []string{"nginx@" + testDigest("a")}},
		},
	}
	svc := New(docker, nil)
	svc.registryBaseOverride = primary.URL
	svc.updateHTTPClient = &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}

	response, err := svc.CheckContainerUpdates(context.Background(), nil, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Status != updateStatusError || !strings.Contains(response.Items[0].Error, "redirect") {
		t.Fatalf("unexpected response: %+v", response)
	}
	if targetHits.Load() != 0 {
		t.Fatalf("downgraded redirect target received %d requests", targetHits.Load())
	}

	svc.registryBaseOverride = ""
	client := svc.newRegistryHTTPClient("ghcr.io", false)
	from, _ := http.NewRequest(http.MethodGet, "https://ghcr.io/v2/", nil)
	to, _ := http.NewRequest(http.MethodGet, "https://127.0.0.1/token", nil)
	if err := client.CheckRedirect(to, []*http.Request{from}); err == nil || !strings.Contains(err.Error(), "internal address") {
		t.Fatalf("loopback redirect not rejected: %v", err)
	}
}

func TestCheckContainerUpdatesRejectsRedirectToInternalIP(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
	}))
	defer primary.Close()

	docker := &updatesTestDocker{
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "app", "ghcr.io/org/app:v1", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {Os: "linux", Architecture: "amd64", RepoDigests: []string{"ghcr.io/org/app@" + testDigest("a")}},
		},
	}
	svc := New(docker, nil)
	svc.registryBaseOverride = primary.URL

	response, err := svc.CheckContainerUpdates(context.Background(), nil, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Status != updateStatusError || !strings.Contains(response.Items[0].Error, "redirect") {
		t.Fatalf("unexpected response: %+v", response)
	}
}

func TestRegistryValidationTrustedHostsAndPrivateRealmRejection(t *testing.T) {
	svc := New(&updatesTestDocker{}, nil)
	cases := []struct {
		registryHost string
		realm        string
		wantErr      bool
	}{
		{"registry.example.com", "https://evil.example.com/token", true},
		{"registry.example.com", "https://169.254.169.254/token", true},
		{"registry.example.com", "https://registry.example.com/token", false},
		{"registry.example.com", "https://registry.example.com:5000/token", true},
		{"registry.example.com:443", "https://registry.example.com/token", false},
		{"registry.example.com:5000", "https://registry.example.com/token", true},
		{"registry.example.com:5000", "https://registry.example.com:8443/token", true},
		{"registry.example.com:5000", "https://registry.example.com:5000/token", false},
		{"registry-1.docker.io", "https://auth.docker.io/token", false},
		{"registry.gitlab.com", "https://gitlab.com/token", false},
		{"ghcr.io", "https://evil.example.com/token", true},
		{"ghcr.io", "https://user:pass@ghcr.io/token", true},
	}
	for _, tc := range cases {
		if _, err := svc.validateTrustedRealmURL(tc.registryHost, tc.realm, false, false); (err != nil) != tc.wantErr {
			t.Fatalf("%s -> %s: err = %v, wantErr %v", tc.registryHost, tc.realm, err, tc.wantErr)
		}
	}
	if !HasMatchingRepoDigest([]string{"docker.io/library/nginx@" + testDigest("a")}, "nginx:latest") {
		t.Fatal("normalized Docker Hub repo digest did not match")
	}
	if HasMatchingRepoDigest([]string{"ghcr.io/other/app@" + testDigest("a")}, "ghcr.io/org/app:v1") {
		t.Fatal("mismatched repository digest matched")
	}
}

func TestCheckContainerUpdatesMultiHopRedirectNeverRestoresAuthorization(t *testing.T) {
	localDigest := testDigest("a")
	const primaryURL = "http://primary.example.test"
	const secondaryURL = "http://secondary.example.test"
	var finalAuth atomic.Value
	var secondaryAuth atomic.Value
	secondaryMux := http.NewServeMux()
	secondaryMux.HandleFunc("/v2/library/nginx/manifests/latest", func(w http.ResponseWriter, r *http.Request) {
		secondaryAuth.Store(r.Header.Get("Authorization"))
		if r.URL.Query().Get("step") == "2" {
			http.Redirect(w, r, primaryURL+"/v2/library/nginx/manifests/latest?back=1", http.StatusFound)
			return
		}
		http.Redirect(w, r, secondaryURL+"/v2/library/nginx/manifests/latest?step=2", http.StatusFound)
	})
	primaryMux := http.NewServeMux()
	primaryMux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"token":"hop-token"}`)
	})
	primaryMux.HandleFunc("/v2/library/nginx/manifests/latest", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("back") == "1" {
			finalAuth.Store(r.Header.Get("Authorization"))
			w.Header().Set("Docker-Content-Digest", localDigest)
			w.Header().Set("Content-Type", "application/vnd.docker.distribution.manifest.v2+json")
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("Www-Authenticate", fmt.Sprintf(`Bearer realm="%s/token",service="registry",scope="repository:library/nginx:pull"`, primaryURL))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get("Authorization") != "Bearer hop-token" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		http.Redirect(w, r, secondaryURL+r.URL.Path, http.StatusFound)
	})
	primary := httptest.NewServer(primaryMux)
	defer primary.Close()
	secondary := httptest.NewServer(secondaryMux)
	defer secondary.Close()

	docker := &updatesTestDocker{
		inspects: map[string]types.ContainerJSON{
			"c1": testContainerInfo("c1", "web", "nginx:latest", "img-1"),
		},
		images: map[string]types.ImageInspect{
			"img-1": {Os: "linux", Architecture: "amd64", RepoDigests: []string{"nginx@" + localDigest}},
		},
	}
	svc := New(docker, nil)
	svc.registryBaseOverride = primaryURL
	svc.updateHTTPClient = &http.Client{Transport: hostMappedTransport(map[string]string{
		"primary.example.test:80":   primary.Listener.Addr().String(),
		"secondary.example.test:80": secondary.Listener.Addr().String(),
	})}

	response, err := svc.CheckContainerUpdates(context.Background(), nil, "c1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 1 || response.Items[0].Status != "up_to_date" {
		t.Fatalf("unexpected response: %+v", response)
	}
	if got := secondaryAuth.Load(); got != "" {
		t.Fatalf("Authorization was forwarded to secondary hop: %v", got)
	}
	if got := finalAuth.Load(); got != "" {
		t.Fatalf("Authorization was restored on hop back to primary: %v", got)
	}

	client := svc.newRegistryHTTPClient("ghcr.io", false)
	fromA, _ := http.NewRequest(http.MethodGet, "https://a.example.com/v2/", nil)
	fromB, _ := http.NewRequest(http.MethodGet, "https://b.example.com/v2/", nil)
	backToA, _ := http.NewRequest(http.MethodGet, "https://a.example.com/v2/library/app/manifests/latest", nil)
	backToA.Header.Set("Authorization", "Bearer secret")
	backToA.Header.Set("Cookie", "session=secret")
	backToA.Header.Set("Proxy-Authorization", "Basic secret")
	if err := client.CheckRedirect(backToA, []*http.Request{fromA, fromB}); err != nil {
		t.Fatal(err)
	}
	for _, header := range []string{"Authorization", "Cookie", "Proxy-Authorization"} {
		if backToA.Header.Get(header) != "" {
			t.Fatalf("%s was kept across multi-hop redirect: %q", header, backToA.Header.Get(header))
		}
	}
}

func TestValidateDialAddressRejectsInternalResolvedIPs(t *testing.T) {
	const publicIP = "93.184.216.34"
	lookupReturning := func(ip string) func(context.Context, string) ([]net.IPAddr, error) {
		return func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP(ip)}}, nil
		}
	}
	for _, internal := range []string{"127.0.0.1", "169.254.169.254", "10.0.0.5", "172.16.0.1", "192.168.1.5", "0.0.0.0", "224.0.0.1"} {
		if _, err := validateDialAddress(context.Background(), lookupReturning(internal), "registry.example.com:443", "ghcr.io"); err == nil {
			t.Fatalf("resolved internal IP %s was accepted for unrelated host", internal)
		}
	}
	dialAddr, err := validateDialAddress(context.Background(), lookupReturning(publicIP), "registry.example.com:443", "ghcr.io")
	if err != nil || dialAddr != publicIP+":443" {
		t.Fatalf("public dial address = %q err=%v", dialAddr, err)
	}
	dialAddr, err = validateDialAddress(context.Background(), lookupReturning("10.0.0.5"), "10.0.0.5:5000", "10.0.0.5:5000")
	if err != nil || dialAddr != "10.0.0.5:5000" {
		t.Fatalf("explicit private registry dial address = %q err=%v", dialAddr, err)
	}
	dialAddr, err = validateDialAddress(context.Background(), lookupReturning("127.0.0.1"), "localhost:5000", "localhost:5000")
	if err != nil || dialAddr != "127.0.0.1:5000" {
		t.Fatalf("explicit localhost registry dial address = %q err=%v", dialAddr, err)
	}
	if _, err := validateDialAddress(context.Background(), lookupReturning("10.0.0.5"), "10.0.0.5:8080", "10.0.0.5:5000"); err == nil {
		t.Fatal("private registry dial to different port on allowed host was accepted")
	}
}

func TestGuardedRegistryTransportDisablesProxy(t *testing.T) {
	svc := New(&updatesTestDocker{}, nil)
	client := svc.newRegistryHTTPClient("ghcr.io", false)
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("expected guarded *http.Transport, got %T", client.Transport)
	}
	if transport.Proxy != nil {
		t.Fatal("guarded registry transport kept proxy routing")
	}
}

func TestRegistryRedirectToDifferentPortOnInternalHostRejected(t *testing.T) {
	svc := New(&updatesTestDocker{}, nil)
	svc.registryBaseOverride = ""
	client := svc.newRegistryHTTPClient("127.0.0.1:5000", true)
	from, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:5000/v2/org/app/manifests/latest", nil)
	to, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:8080/v2/org/app/manifests/latest", nil)
	if err := client.CheckRedirect(to, []*http.Request{from}); err == nil || !strings.Contains(err.Error(), "internal address") {
		t.Fatalf("internal host redirect to different port not rejected: %v", err)
	}
	samePort, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:5000/token", nil)
	if err := client.CheckRedirect(samePort, []*http.Request{from}); err != nil {
		t.Fatalf("internal host redirect to same port rejected: %v", err)
	}
}
