package wechat

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	model "rabbit-panel/model/agent"
)

const (
	defaultILinkBase    = "https://ilinkai.weixin.qq.com"
	ilinkChannelVersion = "2.2.0"
	// iLink-App-ClientVersion：把 channel_version 编成 0x00MMNNPP。2.2.0 → 131584。
	ilinkClientVersion = "131584"
	wechatTextLimit    = 2000
	wechatHistoryLimit = 20
	wechatAgentTimeout = 3 * time.Minute
)

var errSessionExpired = errors.New("wechat session expired")

// agentRunner 是智能体的同步对话入口，通道只依赖这一个能力。
type agentRunner interface {
	Complete(ctx context.Context, message string, history []model.ChatMessage) (string, error)
}

// WeChatStatus 是设置页看到的连接状态。Token 已脱敏。
type WeChatStatus struct {
	Linked         bool      `json:"linked"`
	TokenMask      string    `json:"token_mask"`
	AccountID      string    `json:"account_id"`
	SavedAt        string    `json:"saved_at"`
	Online         bool      `json:"online"`
	SessionExpired bool      `json:"session_expired"`
	QR             *WeChatQR `json:"qr,omitempty"`
}

// WeChatQR 是当前这张登录二维码。
type WeChatQR struct {
	Image   string `json:"image,omitempty"`
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

// Service 用 iLink Bot API 把微信消息接到智能体。
// 扫码登录拿到 bot_token，长轮询 getupdates，再用入站 context_token 回复。
type Service struct {
	agent        agentRunner
	path         string
	apiBase      string
	qrEvery      time.Duration
	agentTimeout time.Duration
	httpClient   *http.Client

	mu             sync.Mutex
	store          wechatStore
	sessionExpired bool
	qr             WeChatQR
	qrGen          int
	qrCancel       context.CancelFunc
	verifyCode     string
	verifyWait     chan struct{}
	seen           map[int64]time.Time

	pollMu     sync.Mutex
	pollCancel context.CancelFunc
	pollWg     sync.WaitGroup
	pollLoopMu sync.Mutex
	online     bool
}

// New 创建微信通道。凭证保存在 data/wechat.json，重启后不用重新扫码。
func New(agent agentRunner) *Service {
	service := newWeChatService(agent, "./data/wechat.json")
	service.restore()
	return service
}

func newWeChatService(agent agentRunner, path string) *Service {
	service := &Service{
		agent:        agent,
		path:         path,
		apiBase:      defaultILinkBase,
		qrEvery:      2 * time.Second,
		agentTimeout: wechatAgentTimeout,
		httpClient:   &http.Client{},
		store:        newWeChatStore(),
		seen:         map[int64]time.Time{},
	}
	service.load()
	return service
}

func (s *Service) restore() {
	s.mu.Lock()
	linked := s.store.Token != ""
	s.mu.Unlock()
	if linked {
		s.startPoller()
	}
}

// Status 返回设置页需要的状态。
func (s *Service) Status() WeChatStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	linked := s.store.Token != ""
	status := WeChatStatus{
		Linked:         linked,
		TokenMask:      maskSecret(s.store.Token),
		AccountID:      s.store.AccountID,
		SavedAt:        s.store.SavedAt,
		Online:         s.online,
		SessionExpired: s.sessionExpired && !linked,
	}
	if !linked && s.qr.Status != "" {
		qr := s.qr
		status.QR = &qr
	}
	return status
}

// Unbind 清除登录凭证并停止收消息。
func (s *Service) Unbind() error {
	s.mu.Lock()
	s.qrGen++
	cancelQR := s.qrCancel
	s.qrCancel = nil
	s.qr = WeChatQR{}
	s.verifyWait = nil
	s.store = newWeChatStore()
	s.sessionExpired = false
	s.seen = map[int64]time.Time{}
	err := s.persistLocked()
	s.mu.Unlock()
	if cancelQR != nil {
		cancelQR()
	}
	s.stopPoller()
	return err
}

func (s *Service) startPoller() {
	s.pollMu.Lock()
	defer s.pollMu.Unlock()
	if s.pollCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.pollCancel = cancel
	s.pollWg.Add(1)
	go func() {
		defer s.pollWg.Done()
		s.pollLoop(ctx)
	}()
}

func (s *Service) stopPoller() {
	s.pollMu.Lock()
	cancel := s.pollCancel
	s.pollCancel = nil
	s.pollMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Close 优雅关闭微信通道：取消扫码轮询与消息长轮询，等待 notifystop 发送完成。
func (s *Service) Close(ctx context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	qrCancel := s.qrCancel
	s.qrCancel = nil
	s.mu.Unlock()
	if qrCancel != nil {
		qrCancel()
	}
	s.stopPoller()
	done := make(chan struct{})
	go func() {
		s.pollWg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}
