package wechat

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"

	"rabbit-panel/internal/retry"
)

type wireMessage struct {
	MessageID    int64      `json:"message_id"`
	FromUserID   string     `json:"from_user_id"`
	ToUserID     string     `json:"to_user_id"`
	MessageType  int        `json:"message_type"`
	MessageState int        `json:"message_state"`
	ContextToken string     `json:"context_token"`
	GroupID      string     `json:"group_id"`
	ItemList     []wireItem `json:"item_list"`
}

type wireItem struct {
	Type      int            `json:"type"`
	TextItem  *wireTextItem  `json:"text_item"`
	VoiceItem *wireVoiceItem `json:"voice_item"`
}

type wireTextItem struct {
	Text string `json:"text"`
}

type wireVoiceItem struct {
	Text string `json:"text"`
}

type updatesBody struct {
	Msgs []wireMessage `json:"msgs"`
	Buf  string        `json:"get_updates_buf"`
}

func (s *Service) pollLoop(ctx context.Context) {
	s.pollLoopMu.Lock()
	defer s.pollLoopMu.Unlock()

	s.mu.Lock()
	s.online = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.online = false
		s.mu.Unlock()
	}()

	base, token, _ := s.creds()
	s.notify(ctx, base, token, "/ilink/bot/msg/notifystart")
	defer s.notify(context.Background(), base, token, "/ilink/bot/msg/notifystop")

	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		base, token, cursor := s.creds()
		if token == "" {
			return
		}
		var updates updatesBody
		err := s.postJSON(ctx, base, "/ilink/bot/getupdates", map[string]any{
			"get_updates_buf": cursor,
			"base_info":       s.baseInfo(),
		}, token, 40*time.Second, &updates)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, context.DeadlineExceeded) {
			continue
		}
		if err != nil {
			if errors.Is(err, errSessionExpired) {
				s.expireSession()
				return
			}
			log.Printf("[WeChat] getupdates: %v", err)
			if !retry.Wait(ctx, backoff) {
				return
			}
			if backoff < 10*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
		dirty := false
		if updates.Buf != "" && updates.Buf != cursor {
			if s.setCursorInMemory(updates.Buf) {
				dirty = true
			}
		}
		for _, msg := range updates.Msgs {
			if ctx.Err() != nil {
				break
			}
			if s.handleIncoming(ctx, msg) {
				dirty = true
			}
		}
		if dirty {
			s.flushStore()
		}
		if ctx.Err() != nil {
			return
		}
	}
}

func (s *Service) expireSession() {
	s.mu.Lock()
	s.store = newWeChatStore()
	s.sessionExpired = true
	s.qr = WeChatQR{}
	s.seen = map[int64]time.Time{}
	if err := s.persistLocked(); err != nil {
		log.Printf("[WeChat] clear session: %v", err)
	}
	s.mu.Unlock()
	s.stopPoller()
	log.Printf("[WeChat] iLink session expired")
}

// allowsBoundUser 只放行扫码绑定时记下的那个微信账号。
func (s *Service) allowsBoundUser(userID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	bound := strings.TrimSpace(s.store.UserID)
	return bound != "" && userID == bound
}

func (s *Service) handleIncoming(ctx context.Context, msg wireMessage) bool {
	dirty := false
	userID := msg.FromUserID
	if msg.MessageType == 2 {
		userID = msg.ToUserID
	}
	if userID == "" {
		return false
	}
	if !s.allowsBoundUser(userID) {
		log.Printf("[WeChat] 拒绝非绑定账号的消息")
		return false
	}
	if msg.ContextToken != "" {
		if s.rememberContextInMemory(userID, msg.ContextToken) {
			dirty = true
		}
	}
	if msg.MessageType != 1 || msg.GroupID != "" || msg.MessageState == 1 {
		return dirty
	}
	if msg.MessageID != 0 && !s.markSeen(msg.MessageID) {
		return dirty
	}
	text := messageText(msg)
	if strings.TrimSpace(text) == "" {
		_ = s.reply(ctx, userID, "目前只支持文字消息。")
		return dirty
	}
	if s.agent == nil {
		_ = s.reply(ctx, userID, "智能体暂时无法回复，请稍后再试。")
		return dirty
	}
	timeout := s.agentTimeout
	if timeout <= 0 {
		timeout = wechatAgentTimeout
	}
	agentCtx, cancel := context.WithTimeout(ctx, timeout)
	reply, err := s.agent.Complete(agentCtx, text, s.history(userID))
	cancel()
	if err != nil {
		log.Printf("[WeChat] agent: %v", err)
		_ = s.reply(ctx, userID, "智能体暂时无法回复，请稍后再试。")
		return dirty
	}
	reply = strings.TrimSpace(reply)
	if reply == "" {
		reply = "（没有生成回复）"
	}
	if err := s.reply(ctx, userID, reply); err != nil {
		log.Printf("[WeChat] send: %v", err)
		return dirty
	}
	s.appendHistoryInMemory(userID, text, reply)
	return true
}

func (s *Service) reply(ctx context.Context, userID, text string) error {
	base, token, contextToken := s.replyCreds(userID)
	if token == "" || contextToken == "" {
		return errors.New("缺少会话凭证")
	}
	for _, chunk := range chunkWeChatText(text, wechatTextLimit) {
		body := map[string]any{
			"msg": map[string]any{
				"from_user_id":  "",
				"to_user_id":    userID,
				"client_id":     uuid.NewString(),
				"message_type":  2,
				"message_state": 2,
				"context_token": contextToken,
				"item_list": []any{
					map[string]any{"type": 1, "text_item": map[string]string{"text": chunk}},
				},
			},
			"base_info": s.baseInfo(),
		}
		if err := s.postJSON(ctx, base, "/ilink/bot/sendmessage", body, token, 15*time.Second, nil); err != nil {
			return err
		}
	}
	return nil
}

func messageText(msg wireMessage) string {
	var parts []string
	for _, item := range msg.ItemList {
		if item.Type == 1 && item.TextItem != nil {
			if text := strings.TrimSpace(item.TextItem.Text); text != "" {
				parts = append(parts, text)
			}
		}
		if item.Type == 3 && item.VoiceItem != nil {
			if text := strings.TrimSpace(item.VoiceItem.Text); text != "" {
				parts = append(parts, text)
			}
		}
	}
	return strings.Join(parts, "\n")
}

func chunkWeChatText(text string, limit int) []string {
	runes := []rune(text)
	if len(runes) == 0 {
		return nil
	}
	if limit <= 0 || len(runes) <= limit {
		return []string{text}
	}
	var parts []string
	for len(runes) > 0 {
		n := limit
		if n > len(runes) {
			n = len(runes)
		}
		parts = append(parts, string(runes[:n]))
		runes = runes[n:]
	}
	return parts
}
