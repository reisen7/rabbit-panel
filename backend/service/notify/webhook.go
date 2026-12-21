package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/http/httpguts"
)

const webhookHeaderMask = "****"

type WebhookConfig struct {
	Enabled         bool              `json:"enabled"`
	URL             string            `json:"url"`
	Method          string            `json:"method"`
	ContentType     string            `json:"content_type"`
	Headers         map[string]string `json:"headers,omitempty"`
	PayloadTemplate string            `json:"payload_template"`
	AllowPrivate    bool              `json:"allow_private"`
}

func (cfg WebhookConfig) withDefaults() WebhookConfig {
	if cfg.Method == "" {
		cfg.Method = http.MethodPost
	}
	if cfg.ContentType == "" {
		cfg.ContentType = "application/json"
	}
	return cfg
}

func normalizeWebhook(cfg, saved WebhookConfig) (WebhookConfig, error) {
	cfg.URL = strings.TrimSpace(cfg.URL)
	cfg = cfg.withDefaults()
	if cfg.URL != "" || cfg.Enabled {
		if _, err := parseWebhookURL(cfg.URL, cfg.AllowPrivate); err != nil {
			return cfg, err
		}
	}
	if cfg.Method != http.MethodPost && cfg.Method != http.MethodPut {
		return cfg, errors.New("Webhook 仅支持 POST 或 PUT")
	}
	if _, _, err := mime.ParseMediaType(cfg.ContentType); err != nil || !httpguts.ValidHeaderFieldValue(cfg.ContentType) {
		return cfg, errors.New("Webhook Content-Type 无效")
	}
	if len(cfg.PayloadTemplate) > 32*1024 {
		return cfg, errors.New("Webhook 模板过长")
	}
	if _, err := webhookPayload(cfg.PayloadTemplate, nil); err != nil {
		return cfg, err
	}
	headers, err := mergeWebhookHeaders(cfg.Headers, saved.Headers)
	cfg.Headers = headers
	return cfg, err
}

// A missing map preserves all headers. A supplied map replaces the header set;
// blank or masked values retain the previous value for that name.
func mergeWebhookHeaders(input, saved map[string]string) (map[string]string, error) {
	if input == nil {
		return saved, nil
	}
	if len(input) > 32 {
		return nil, errors.New("Webhook 请求头过多")
	}
	headers := make(map[string]string, len(input))
	for key, value := range input {
		if !httpguts.ValidHeaderFieldName(key) || !httpguts.ValidHeaderFieldValue(value) || len(value) > 8192 {
			return nil, errors.New("Webhook 请求头无效")
		}
		key = http.CanonicalHeaderKey(key)
		switch key {
		case "Host", "Content-Length", "Content-Type", "Connection", "Transfer-Encoding", "Upgrade", "Trailer", "Te", "Expect", "Proxy-Authorization", "Proxy-Connection":
			return nil, errors.New("Webhook 请求头由 HTTP 客户端管理")
		}
		if _, exists := headers[key]; exists {
			return nil, errors.New("Webhook 请求头重复")
		}
		if strings.TrimSpace(value) == "" || value == webhookHeaderMask {
			value = saved[key]
		}
		headers[key] = value
	}
	for key, value := range headers {
		if value == "" {
			delete(headers, key)
		}
	}
	return headers, nil
}

func parseWebhookURL(raw string, allowPrivate bool) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("Webhook 需要有效的 HTTP(S) URL，不支持用户信息或片段")
	}
	host := u.Hostname()
	normalizedHost := strings.ToLower(strings.TrimSuffix(host, "."))
	if normalizedHost == "localhost" || strings.HasSuffix(normalizedHost, ".localhost") {
		return nil, errors.New("Webhook 目标地址受限")
	}
	if ip, err := netip.ParseAddr(host); err == nil && !isWebhookIPAllowed(ip, allowPrivate) {
		return nil, errors.New("Webhook 目标地址受限")
	}
	return u, nil
}

func isWebhookIPAllowed(ip netip.Addr, allowPrivate bool) bool {
	ip = ip.Unmap()
	return ip.Zone() == "" && ip.IsGlobalUnicast() && !ip.IsLoopback() &&
		!webhookZeroNetwork.Contains(ip) && ip != webhookIPv6Metadata && ip != webhookCGNMetadata &&
		ip != webhookAzurePlatform && (allowPrivate || !ip.IsPrivate())
}

var (
	webhookZeroNetwork   = netip.MustParsePrefix("0.0.0.0/8")
	webhookIPv6Metadata  = netip.MustParseAddr("fd00:ec2::254")
	webhookCGNMetadata   = netip.MustParseAddr("100.100.100.200")
	webhookAzurePlatform = netip.MustParseAddr("168.63.129.16")
)

func newWebhookClient(allowPrivate bool) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	transport := &http.Transport{
		DisableKeepAlives:   true,
		TLSHandshakeTimeout: 10 * time.Second,
		// No proxy: the checked IP must be the address actually dialed.
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, errors.New("Webhook 主机没有可用地址")
			}
			for _, ip := range ips {
				if !isWebhookIPAllowed(ip, allowPrivate) {
					return nil, errors.New("Webhook 目标地址受限")
				}
			}
			for _, ip := range ips {
				var conn net.Conn
				conn, err = dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
				if err == nil {
					return conn, nil
				}
			}
			return nil, err
		},
	}
	return &http.Client{Transport: transport, Timeout: 15 * time.Second}
}

var webhookPlaceholder = regexp.MustCompile(`\{\{(title|content|level|event|node|container|time)\}\}`)

func webhookPayload(template string, fields map[string]string) ([]byte, error) {
	if strings.TrimSpace(template) == "" {
		return json.Marshal(map[string]string{
			"title": fields["title"], "content": fields["content"], "level": fields["level"],
			"event": fields["event"], "node": fields["node"], "container": fields["container"], "timestamp": fields["time"],
		})
	}
	if !json.Valid([]byte(template)) {
		return nil, errors.New("Webhook 模板必须是有效 JSON，占位符请写在字符串中")
	}
	decoder := json.NewDecoder(strings.NewReader(template))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, errors.New("Webhook 模板无效")
	}
	return json.Marshal(expandWebhookStrings(value, fields))
}

// Substitute only in decoded JSON string values and marshal once, so content
// cannot modify JSON structure and embedded placeholders are never expanded twice.
func expandWebhookStrings(value any, fields map[string]string) any {
	switch value := value.(type) {
	case string:
		return webhookPlaceholder.ReplaceAllStringFunc(value, func(match string) string {
			return fields[match[2:len(match)-2]]
		})
	case []any:
		for i, item := range value {
			value[i] = expandWebhookStrings(item, fields)
		}
	case map[string]any:
		for key, item := range value {
			value[key] = expandWebhookStrings(item, fields)
		}
	}
	return value
}

func (s *Service) pushWebhook(ctx context.Context, cfg WebhookConfig, ev ContainerAlertEvent, alert pendingAlert) error {
	cfg = cfg.withDefaults()
	u, err := parseWebhookURL(cfg.URL, cfg.AllowPrivate)
	if err != nil {
		return err
	}
	level := "warning"
	if alert.eventType == AlertEventRecovery || alert.eventType == "test" {
		level = "info"
	}
	payload, err := webhookPayload(cfg.PayloadTemplate, map[string]string{
		"title": alert.title, "content": alert.content, "level": level, "event": alert.eventType,
		"node": ev.NodeName, "container": ev.ContainerName, "time": ev.Timestamp.UTC().Format(time.RFC3339),
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, cfg.Method, u.String(), bytes.NewReader(payload))
	if err != nil {
		return errors.New("Webhook 请求无效")
	}
	req.Header.Set("Content-Type", cfg.ContentType)
	for name, value := range cfg.Headers {
		req.Header.Set(name, value)
	}
	client := s.webhookClient
	if client == nil {
		client = newWebhookClient(cfg.AllowPrivate)
	}
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := noRedirect.Do(req)
	if err != nil {
		// Transport errors include the URL, which may itself carry credentials.
		return transientDeliveryError{errors.New("Webhook 请求失败，请检查网络、TLS 和目标地址限制")}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return deliveryHTTPError(resp.StatusCode, fmt.Errorf("Webhook 返回 HTTP %d", resp.StatusCode))
	}
	return nil
}
