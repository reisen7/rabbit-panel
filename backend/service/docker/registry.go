package docker

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"

	"rabbit-panel/internal/atomicfile"
	filerepo "rabbit-panel/repository/file"
)

// RegistryService 镜像仓库服务
type RegistryService struct {
	fileRepo filerepo.Repository
	mu       sync.Mutex
}

// NewRegistryService 创建仓库服务
func NewRegistryService(fr filerepo.Repository) *RegistryService {
	return &RegistryService{fileRepo: fr}
}

// ListRegistries 列出仓库。返回副本，避免把内存里的密码清掉。
func (s *RegistryService) ListRegistries() ([]*filerepo.RegistryRecord, error) {
	registries, err := s.fileRepo.LoadRegistries()
	if err != nil {
		return nil, err
	}

	result := make([]*filerepo.RegistryRecord, 0, len(registries))
	for _, r := range registries {
		copied := *r
		copied.Password = ""
		result = append(result, &copied)
	}
	return result, nil
}

// SaveRegistry 创建或更新仓库。密码留空时保留原密码；地址变更时删掉旧记录。
func (s *RegistryService) SaveRegistry(r *filerepo.RegistryRecord, previousURL string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	registries, err := s.fileRepo.LoadRegistries()
	if err != nil {
		return err
	}

	rec := *r
	rec.URL = strings.TrimSpace(rec.URL)
	previousURL = strings.TrimSpace(previousURL)
	if existing, ok := registries[rec.URL]; ok {
		if rec.Password == "" {
			rec.Password = existing.Password
		}
		if rec.CreatedAt == "" {
			rec.CreatedAt = existing.CreatedAt
		}
	}
	obsolete := ""
	if previousURL != "" && previousURL != rec.URL {
		if existing, ok := registries[previousURL]; ok {
			if rec.Password == "" {
				rec.Password = existing.Password
			}
			if rec.CreatedAt == "" {
				rec.CreatedAt = existing.CreatedAt
			}
		}
		delete(registries, previousURL)
		obsolete = previousURL
	}
	if rec.ID == "" {
		rec.ID = rec.URL
	}
	now := time.Now().Format(time.RFC3339)
	if rec.CreatedAt == "" {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now
	*r = rec

	registries[rec.URL] = &rec
	if err := s.fileRepo.SaveRegistries(registries); err != nil {
		return err
	}
	if err := s.syncDockerCLIAuth(registries, obsolete); err != nil {
		log.Printf("面板仓库配置已保存，但同步 Docker CLI 凭据失败: %v", err)
	}
	return nil
}

// CreateRegistry 创建仓库
func (s *RegistryService) CreateRegistry(r *filerepo.RegistryRecord) error {
	return s.SaveRegistry(r, "")
}

// DeleteRegistry 删除仓库
func (s *RegistryService) DeleteRegistry(rawURL string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	registries, err := s.fileRepo.LoadRegistries()
	if err != nil {
		return err
	}
	trimmed := strings.TrimSpace(rawURL)
	delete(registries, trimmed)
	if err := s.fileRepo.SaveRegistries(registries); err != nil {
		return err
	}
	if err := s.syncDockerCLIAuth(registries, trimmed); err != nil {
		log.Printf("面板仓库配置已保存，但同步 Docker CLI 凭据失败: %v", err)
	}
	return nil
}

// PullOptions 按镜像地址匹配已保存的仓库账号。
func (s *RegistryService) PullOptions(image string) types.ImagePullOptions {
	record := s.matchRegistry(image)
	if record == nil || record.Username == "" || record.Password == "" {
		return types.ImagePullOptions{}
	}
	host := imageRegistryHost(image)
	server := host
	if isDockerHub(host) {
		server = "https://index.docker.io/v1/"
	}
	payload, err := json.Marshal(map[string]string{
		"username":      record.Username,
		"password":      record.Password,
		"serveraddress": server,
	})
	if err != nil {
		return types.ImagePullOptions{}
	}
	return types.ImagePullOptions{RegistryAuth: base64.URLEncoding.EncodeToString(payload)}
}

// TestRegistry 测试仓库连接。未提交密码时使用已保存的密码。
func (s *RegistryService) TestRegistry(rawURL, username, password string) (bool, string) {
	if stored := s.lookup(rawURL); stored != nil {
		if username == "" {
			username = stored.Username
		}
		if password == "" {
			password = stored.Password
		}
	}

	_, bases := splitRegistryURL(rawURL)
	sawUnauthorized := false
	for _, base := range bases {
		ok, authRequired, failedAuth := probeRegistry(base, username, password)
		if ok {
			if username != "" {
				return true, "认证成功"
			}
			return true, "连接成功"
		}
		if failedAuth {
			sawUnauthorized = true
		}
		if authRequired && username == "" {
			return false, "仓库需要登录"
		}
	}
	if sawUnauthorized {
		return false, "用户名或密码错误"
	}
	return false, "连接失败，请检查地址和凭据"
}

func (s *RegistryService) lookup(rawURL string) *filerepo.RegistryRecord {
	registries, err := s.fileRepo.LoadRegistries()
	if err != nil {
		return nil
	}
	if record, ok := registries[strings.TrimSpace(rawURL)]; ok {
		return record
	}
	host, _ := splitRegistryURL(rawURL)
	for _, record := range registries {
		regHost, _ := splitRegistryURL(record.URL)
		if hostsMatch(host, regHost) {
			return record
		}
	}
	return nil
}

func (s *RegistryService) matchRegistry(image string) *filerepo.RegistryRecord {
	registries, err := s.fileRepo.LoadRegistries()
	if err != nil {
		return nil
	}
	host := imageRegistryHost(image)
	var fallback *filerepo.RegistryRecord
	for _, record := range registries {
		regHost, _ := splitRegistryURL(record.URL)
		if !hostsMatch(host, regHost) {
			continue
		}
		if record.Username != "" && record.Password != "" {
			return record
		}
		fallback = record
	}
	return fallback
}

func probeRegistry(base, username, password string) (ok, authRequired, failedAuth bool) {
	client := &http.Client{Timeout: 8 * time.Second}
	req, err := http.NewRequest(http.MethodGet, strings.TrimRight(base, "/")+"/v2/", nil)
	if err != nil {
		return false, false, false
	}
	if username != "" {
		req.SetBasicAuth(username, password)
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, false, false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	if resp.StatusCode == http.StatusOK {
		return true, false, false
	}
	if resp.StatusCode != http.StatusUnauthorized {
		return false, false, false
	}
	if username == "" {
		return false, true, false
	}
	if exchangeRegistryToken(client, resp.Header.Get("Www-Authenticate"), username, password) {
		return true, false, false
	}
	return false, false, true
}

func exchangeRegistryToken(client *http.Client, challenge, username, password string) bool {
	params := parseAuthParams(challenge)
	realm := params["realm"]
	if realm == "" || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(challenge)), "bearer") {
		return false
	}
	query := url.Values{}
	if params["service"] != "" {
		query.Set("service", params["service"])
	}
	if params["scope"] != "" {
		query.Set("scope", params["scope"])
	}
	tokenURL := realm
	if encoded := query.Encode(); encoded != "" {
		join := "?"
		if strings.Contains(realm, "?") {
			join = "&"
		}
		tokenURL += join + encoded
	}
	req, err := http.NewRequest(http.MethodGet, tokenURL, nil)
	if err != nil {
		return false
	}
	req.SetBasicAuth(username, password)
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode == http.StatusOK
}

func parseAuthParams(header string) map[string]string {
	params := map[string]string{}
	_, rest, ok := strings.Cut(header, " ")
	if !ok {
		return params
	}
	for _, part := range strings.Split(rest, ",") {
		key, val, found := strings.Cut(strings.TrimSpace(part), "=")
		if !found {
			continue
		}
		params[strings.ToLower(strings.TrimSpace(key))] = strings.Trim(strings.TrimSpace(val), `"`)
	}
	return params
}

func imageRegistryHost(image string) string {
	name := strings.TrimSpace(image)
	if i := strings.Index(name, "@"); i >= 0 {
		name = name[:i]
	}
	slash := strings.Index(name, "/")
	if slash < 0 {
		return "docker.io"
	}
	first := strings.ToLower(name[:slash])
	if first != "localhost" && !strings.Contains(first, ".") && !strings.Contains(first, ":") {
		return "docker.io"
	}
	return first
}

func splitRegistryURL(raw string) (string, []string) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimRight(raw, "/")
	scheme := ""
	switch {
	case strings.HasPrefix(strings.ToLower(raw), "https://"):
		scheme = "https"
		raw = raw[len("https://"):]
	case strings.HasPrefix(strings.ToLower(raw), "http://"):
		scheme = "http"
		raw = raw[len("http://"):]
	}
	if i := strings.Index(raw, "/"); i >= 0 {
		raw = raw[:i]
	}
	host := strings.ToLower(raw)
	if host == "" {
		return "", nil
	}
	if scheme == "http" {
		return host, []string{"http://" + host, "https://" + host}
	}
	return host, []string{"https://" + host, "http://" + host}
}

func hostsMatch(imageHost, registryHost string) bool {
	if imageHost == "" || registryHost == "" {
		return false
	}
	if imageHost == registryHost {
		return true
	}
	return isDockerHub(imageHost) && isDockerHub(registryHost)
}

func isDockerHub(host string) bool {
	switch host {
	case "docker.io", "index.docker.io", "registry-1.docker.io":
		return true
	default:
		return false
	}
}

func dockerAuthKey(rawURL string) string {
	host, _ := splitRegistryURL(rawURL)
	if isDockerHub(host) {
		return "https://index.docker.io/v1/"
	}
	return host
}

func dockerCLIConfigPath() string {
	if dir := strings.TrimSpace(os.Getenv("DOCKER_CONFIG")); dir != "" {
		return filepath.Join(dir, "config.json")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".docker", "config.json")
}

var dockerCLIConfigMu sync.Mutex

// The panel repository is authoritative. CLI sync is a separate, best-effort
// update shared by all RegistryService instances on this host.
func (s *RegistryService) syncDockerCLIAuth(registries map[string]*filerepo.RegistryRecord, obsolete ...string) error {
	dockerCLIConfigMu.Lock()
	defer dockerCLIConfigMu.Unlock()

	path := dockerCLIConfigPath()
	if path == "" {
		return errors.New("未找到 Docker CLI 配置目录")
	}
	existing, _, err := readDockerConfig(path)
	if err != nil {
		return err
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(existing, &root); err != nil {
		return fmt.Errorf("解析 %s 失败: %w", path, err)
	}
	if root == nil {
		return fmt.Errorf("%s 必须是 JSON 对象", path)
	}
	auths := make(map[string]json.RawMessage)
	if raw, ok := root["auths"]; ok {
		if err := json.Unmarshal(raw, &auths); err != nil {
			return fmt.Errorf("解析 %s 的 auths 失败: %w", path, err)
		}
		if auths == nil {
			return fmt.Errorf("%s 的 auths 必须是 JSON 对象", path)
		}
	}

	for _, raw := range obsolete {
		if key := dockerAuthKey(raw); key != "" {
			delete(auths, key)
		}
	}
	for _, record := range registries {
		key := dockerAuthKey(record.URL)
		if key == "" {
			continue
		}
		if record.Username == "" || record.Password == "" {
			delete(auths, key)
			continue
		}
		auths[key], err = json.Marshal(map[string]string{
			"auth": base64.StdEncoding.EncodeToString([]byte(record.Username + ":" + record.Password)),
		})
		if err != nil {
			return err
		}
	}
	root["auths"], err = json.Marshal(auths)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(path, append(data, '\n'), 0o600)
}
