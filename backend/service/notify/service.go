package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"rabbit-panel/internal/atomicfile"
	"rabbit-panel/repository/sqlite"
)

const showdocPushHost = "https://push.showdoc.com.cn/server/api/push/"

var showdocTokenPattern = regexp.MustCompile(`^[A-Za-z0-9]{8,128}$`)

// NotifyConfig stores channel settings and the shared alert rules. Enabled controls Showdoc.
type NotifyConfig struct {
	Webhook         *WebhookConfig `json:"webhook,omitempty"`
	Enabled         bool           `json:"enabled"`
	Token           string         `json:"token,omitempty"`
	TokenMask       string         `json:"token_mask"`
	HasToken        bool           `json:"has_token"`
	AllContainers   bool           `json:"all_containers"`
	Containers      []string       `json:"containers"`
	ExitNonZero     bool           `json:"exit_nonzero"`
	Unhealthy       bool           `json:"unhealthy"`
	RestartStorm    bool           `json:"restart_storm"`
	Recovery        bool           `json:"recovery"`
	CooldownMinutes int            `json:"cooldown_minutes"`
}

// Service stores notification settings, evaluates events, and delivers alerts.
type Service struct {
	mu            sync.RWMutex
	path          string
	pushHost      string
	config        NotifyConfig
	client        *http.Client
	webhookClient *http.Client

	alertRepo sqlite.INotifyAlertRepository

	queueMu          sync.Mutex
	eventQueue       chan ContainerAlertEvent
	deliveryDone     chan struct{}
	deliveryCancel   context.CancelFunc
	eventQueueClosed bool
	deliveryPolicy   deliveryPolicy

	stateMu          sync.Mutex
	cooldowns        map[string]time.Time
	dieHistory       map[string][]time.Time
	lastDieAt        map[string]time.Time
	recentOOM        map[string]time.Time
	expectedStops    map[string]time.Time
	activeAbnormal   map[string]map[string]bool
	recoveryMinQuiet time.Duration
	nowFunc          func() time.Time
}

// New 从 data/notify.json 读取绑定。文件不存在时使用默认规则。
func New() *Service {
	service := &Service{
		path:             "./data/notify.json",
		pushHost:         showdocPushHost,
		config:           defaultNotifyConfig(),
		client:           &http.Client{Timeout: 15 * time.Second},
		cooldowns:        make(map[string]time.Time),
		dieHistory:       make(map[string][]time.Time),
		lastDieAt:        make(map[string]time.Time),
		recentOOM:        make(map[string]time.Time),
		expectedStops:    make(map[string]time.Time),
		activeAbnormal:   make(map[string]map[string]bool),
		recoveryMinQuiet: 5 * time.Second,
		nowFunc:          time.Now,
	}
	_ = service.load()
	return service
}

// SetAlertRepository 注入告警历史仓储（SQLite）。
func (s *Service) SetAlertRepository(repo sqlite.INotifyAlertRepository) {
	s.mu.Lock()
	s.alertRepo = repo
	s.mu.Unlock()
}

// History 返回最近推送的告警历史记录。
func (s *Service) History(limit int) ([]*sqlite.NotifyAlertRecord, error) {
	s.mu.RLock()
	repo := s.alertRepo
	s.mu.RUnlock()
	if repo == nil {
		return []*sqlite.NotifyAlertRecord{}, nil
	}
	return repo.ListNotifyAlerts(limit)
}

// ClearHistory 清空告警历史记录。
func (s *Service) ClearHistory() error {
	s.mu.RLock()
	repo := s.alertRepo
	s.mu.RUnlock()
	if repo == nil {
		return nil
	}
	return repo.ClearNotifyAlerts()
}

func defaultNotifyConfig() NotifyConfig {
	return NotifyConfig{
		AllContainers:   true,
		ExitNonZero:     true,
		Unhealthy:       true,
		RestartStorm:    true,
		Recovery:        true,
		CooldownMinutes: 10,
		Containers:      []string{},
	}
}

// Settings 返回给页面的配置。Token 原文不会带出去。
func (s *Service) Settings() NotifyConfig {
	s.mu.RLock()
	cfg := s.config
	s.mu.RUnlock()
	return publicNotifyConfig(cfg)
}

// Save 写入绑定。Token 留空或仍是掩码时，沿用已经保存的值。
func (s *Service) Save(input NotifyConfig) (NotifyConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	next := s.config
	if input.Webhook != nil {
		webhook, err := normalizeWebhook(*input.Webhook, next.webhook())
		if err != nil {
			return NotifyConfig{}, err
		}
		next.Webhook = &webhook
	}
	token, keep, err := normalizeShowdocToken(input.Token)
	if err != nil {
		return NotifyConfig{}, err
	}
	if !keep {
		next.Token = token
	}
	names, err := normalizeContainerNames(input.Containers)
	if err != nil {
		return NotifyConfig{}, err
	}
	next.Enabled = input.Enabled
	next.AllContainers = input.AllContainers
	next.Containers = names
	next.ExitNonZero = input.ExitNonZero
	next.Unhealthy = input.Unhealthy
	next.RestartStorm = input.RestartStorm
	next.Recovery = input.Recovery
	next.CooldownMinutes = input.CooldownMinutes
	if next.CooldownMinutes < 1 {
		next.CooldownMinutes = 1
	}
	if next.CooldownMinutes > 1440 {
		next.CooldownMinutes = 1440
	}
	if err := s.persistLocked(next); err != nil {
		return NotifyConfig{}, err
	}
	s.config = next
	return publicNotifyConfig(next), nil
}

type TestRequest struct {
	Channel string         `json:"channel"`
	Token   string         `json:"token"`
	Webhook *WebhookConfig `json:"webhook,omitempty"`
}

// Test preserves the original Showdoc-only call and request format.
func (s *Service) Test(ctx context.Context, token string) error {
	s.mu.RLock()
	savedToken := s.config.Token
	s.mu.RUnlock()
	return s.testShowdoc(ctx, token, savedToken)
}

func (s *Service) TestChannels(ctx context.Context, input TestRequest) error {
	s.mu.RLock()
	saved := s.config
	s.mu.RUnlock()
	switch input.Channel {
	case "", "showdoc":
		return s.testShowdoc(ctx, input.Token, saved.Token)
	case "webhook":
		return s.testWebhook(ctx, input.Webhook, saved.webhook())
	case "all":
		if !saved.Enabled && !saved.webhook().Enabled {
			return errors.New("请先启用通知渠道")
		}
		var showdoc, webhook error
		if saved.Enabled {
			showdoc = s.testShowdoc(ctx, input.Token, saved.Token)
		}
		if saved.webhook().Enabled {
			webhook = s.testWebhook(ctx, input.Webhook, saved.webhook())
		}
		return errors.Join(showdoc, webhook)
	default:
		return errors.New("不支持的通知渠道")
	}
}

var testAlert = pendingAlert{
	eventType: "test", title: "Rabbit Panel 测试",
	content: "这是一条测试消息。收到它，说明通知绑定已经接通。",
}

func (s *Service) testShowdoc(ctx context.Context, token, savedToken string) error {
	normalized, keep, err := normalizeShowdocToken(token)
	if err != nil {
		return err
	}
	if keep {
		normalized = savedToken
	}
	if normalized == "" {
		return errors.New("请先填写 Showdoc Token")
	}
	return s.push(ctx, normalized, testAlert.title, testAlert.content)
}

func (s *Service) testWebhook(ctx context.Context, input *WebhookConfig, saved WebhookConfig) error {
	ev := ContainerAlertEvent{Timestamp: s.now()}
	return s.deliverAlert(ctx, webhookChannel, ev, testAlert, func(ctx context.Context) error {
		cfg := saved
		if input != nil {
			var err error
			cfg, err = normalizeWebhook(*input, saved)
			if err != nil {
				return err
			}
		}
		return s.pushWebhook(ctx, cfg, ev, testAlert)
	})
}

func (s *Service) push(ctx context.Context, token, title, content string) error {
	payload, err := json.Marshal(map[string]string{"title": title, "content": content})
	if err != nil {
		return err
	}
	host := s.pushHost
	if host == "" {
		host = showdocPushHost
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, host+token, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return transientDeliveryError{fmt.Errorf("发送失败，请检查面板能否访问 push.showdoc.com.cn")}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return deliveryHTTPError(resp.StatusCode, fmt.Errorf("Showdoc 推送返回 %d", resp.StatusCode))
	}
	var result struct {
		ErrorCode    int    `json:"error_code"`
		ErrorMessage string `json:"error_message"`
	}
	if err := json.Unmarshal(body, &result); err != nil || result.ErrorCode != 0 {
		message := strings.TrimSpace(result.ErrorMessage)
		if message == "" {
			message = "推送被拒绝"
		}
		return fmt.Errorf("Showdoc：%s", message)
	}
	return nil
}

func (s *Service) load() error {
	file, err := os.Open(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer file.Close()
	var cfg NotifyConfig
	if err := json.NewDecoder(file).Decode(&cfg); err != nil {
		return err
	}
	if cfg.Containers == nil {
		cfg.Containers = []string{}
	}
	if cfg.CooldownMinutes <= 0 {
		cfg.CooldownMinutes = 10
	}
	s.config = cfg
	return nil
}

func (s *Service) persistLocked(cfg NotifyConfig) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(s.path, append(payload, '\n'), 0600)
}

func (cfg NotifyConfig) webhook() WebhookConfig {
	if cfg.Webhook != nil {
		return *cfg.Webhook
	}
	return WebhookConfig{}
}

func publicNotifyConfig(cfg NotifyConfig) NotifyConfig {
	webhook := cfg.webhook().withDefaults()
	if len(webhook.Headers) != 0 {
		webhook.Headers = make(map[string]string, len(webhook.Headers))
		for key := range cfg.Webhook.Headers {
			webhook.Headers[key] = webhookHeaderMask
		}
	}
	cfg.Webhook = &webhook
	cfg.HasToken = cfg.Token != ""
	cfg.TokenMask = maskToken(cfg.Token)
	cfg.Token = ""
	if cfg.Containers == nil {
		cfg.Containers = []string{}
	}
	return cfg
}

func maskToken(token string) string {
	if token == "" {
		return ""
	}
	if len(token) <= 8 {
		return "****"
	}
	return token[:4] + "****" + token[len(token)-4:]
}

// normalizeShowdocToken 取出 push/ 后面的一段。空字符串和掩码表示保留原 Token。
func normalizeShowdocToken(raw string) (string, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.Contains(raw, "****") {
		return "", true, nil
	}
	if i := strings.LastIndex(strings.ToLower(raw), "/push/"); i >= 0 {
		raw = raw[i+len("/push/"):]
	}
	raw = strings.Trim(raw, "/")
	raw = strings.TrimSpace(raw)
	if !showdocTokenPattern.MatchString(raw) {
		return "", false, fmt.Errorf("Token 只能是数字和字母，请只填写 push/ 后面的那一串")
	}
	return raw, false, nil
}

func normalizeContainerNames(names []string) ([]string, error) {
	if len(names) > 100 {
		return nil, fmt.Errorf("选择的容器太多")
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if len(name) > 128 || strings.ContainsAny(name, " /\t\r\n") {
			return nil, fmt.Errorf("容器名无效：%s", name)
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out, nil
}
