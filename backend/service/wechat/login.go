package wechat

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strings"
	"time"

	"github.com/skip2/go-qrcode"

	"rabbit-panel/internal/retry"
	model "rabbit-panel/model/agent"
)

type qrCreateBody struct {
	QRCode string `json:"qrcode"`
	Img    string `json:"qrcode_img_content"`
}

type qrStatusBody struct {
	Status       string `json:"status"`
	BotToken     string `json:"bot_token"`
	ILinkBotID   string `json:"ilink_bot_id"`
	ILinkUserID  string `json:"ilink_user_id"`
	BaseURL      string `json:"baseurl"`
	RedirectHost string `json:"redirect_host"`
}

// QR 返回当前二维码的扫码进度。
func (s *Service) QR() WeChatQR {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.qr.Status == "" {
		return WeChatQR{Status: "idle"}
	}
	return s.qr
}

// StartQR 向微信要一张登录二维码，并在后台等用户扫码确认。
func (s *Service) StartQR(ctx context.Context) (WeChatQR, error) {
	s.mu.Lock()
	if s.store.Token != "" {
		s.mu.Unlock()
		return WeChatQR{}, errors.New("已绑定，请先解除绑定")
	}
	s.mu.Unlock()

	var created qrCreateBody
	err := s.postJSON(ctx, s.apiBase, "/ilink/bot/get_bot_qrcode?bot_type=3", map[string]any{
		"local_token_list": []string{},
	}, "", 15*time.Second, &created)
	if err != nil {
		return WeChatQR{}, fmt.Errorf("获取二维码失败：%s", err.Error())
	}
	if created.QRCode == "" || created.Img == "" {
		return WeChatQR{}, errors.New("微信没有返回二维码")
	}
	png, err := qrcode.Encode(created.Img, qrcode.Medium, 256)
	if err != nil {
		return WeChatQR{}, errors.New("生成二维码图片失败")
	}
	view := WeChatQR{
		Image:  "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
		Status: "pending",
	}

	s.mu.Lock()
	if s.store.Token != "" {
		s.mu.Unlock()
		return WeChatQR{}, errors.New("已绑定，请先解除绑定")
	}
	s.qrGen++
	gen := s.qrGen
	if s.qrCancel != nil {
		s.qrCancel()
	}
	qrCtx, cancel := context.WithCancel(context.Background())
	s.qrCancel = cancel
	s.qr = view
	s.sessionExpired = false
	s.mu.Unlock()

	go s.watchQR(qrCtx, gen, created.QRCode, strings.TrimRight(s.apiBase, "/"))
	return view, nil
}

// SubmitVerify 提交微信配对验证码。
func (s *Service) SubmitVerify(code string) error {
	code = strings.TrimSpace(code)
	if code == "" {
		return errors.New("请输入验证码")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.qr.Status != "verify" || s.verifyWait == nil {
		return errors.New("当前不需要验证码")
	}
	s.verifyCode = code
	close(s.verifyWait)
	s.verifyWait = nil
	return nil
}

func (s *Service) watchQR(ctx context.Context, gen int, qrcodeToken, pollBase string) {
	verify := ""
	fails := 0
	for {
		if ctx.Err() != nil || !s.qrCurrent(gen) {
			return
		}
		status, err := s.pollQR(ctx, pollBase, qrcodeToken, verify)
		verify = ""
		if ctx.Err() != nil || !s.qrCurrent(gen) {
			return
		}
		if err != nil {
			fails++
			if fails >= 5 {
				s.setQRStatus(gen, "error", "连接微信失败")
				return
			}
			if !retry.Wait(ctx, s.qrEvery) {
				return
			}
			continue
		}
		fails = 0
		switch status.Status {
		case "wait", "":
			s.setQRStatus(gen, "pending", "")
		case "scaned":
			s.setQRStatus(gen, "scanned", "")
		case "confirmed":
			if err := s.finishLogin(status); err != nil {
				s.setQRStatus(gen, "error", err.Error())
				return
			}
			s.setQRStatus(gen, "linked", "")
			return
		case "expired":
			s.setQRStatus(gen, "expired", "")
			return
		case "need_verifycode":
			s.armVerify(gen)
			code, ok := s.waitVerify(ctx)
			if !ok || !s.qrCurrent(gen) {
				return
			}
			verify = code
			continue
		case "verify_code_blocked":
			s.setQRStatus(gen, "blocked", "")
			return
		case "scaned_but_redirect":
			if host := strings.TrimSpace(status.RedirectHost); host != "" {
				host = strings.TrimPrefix(strings.TrimPrefix(host, "https://"), "http://")
				pollBase = "https://" + host
			}
			s.setQRStatus(gen, "scanned", "")
		case "binded_redirect":
			s.setQRStatus(gen, "error", "这个微信已经绑定在本机，请先解除绑定")
			return
		default:
			s.setQRStatus(gen, "pending", "")
		}
		if !retry.Wait(ctx, s.qrEvery) {
			return
		}
	}
}

func (s *Service) pollQR(ctx context.Context, base, qrcodeToken, verify string) (qrStatusBody, error) {
	path := "/ilink/bot/get_qrcode_status?qrcode=" + url.QueryEscape(qrcodeToken)
	if verify != "" {
		path += "&verify_code=" + url.QueryEscape(verify)
	}
	var status qrStatusBody
	err := s.getJSON(ctx, base, path, 15*time.Second, &status)
	return status, err
}

func (s *Service) finishLogin(status qrStatusBody) error {
	if status.BotToken == "" || status.ILinkBotID == "" || status.ILinkUserID == "" {
		return errors.New("登录成功但微信没有返回凭证")
	}
	base := strings.TrimRight(status.BaseURL, "/")
	if base == "" {
		base = strings.TrimRight(s.apiBase, "/")
	}
	s.mu.Lock()
	s.store.Token = status.BotToken
	s.store.BaseURL = base
	s.store.AccountID = status.ILinkBotID
	s.store.UserID = status.ILinkUserID
	s.store.SavedAt = time.Now().Format("2006-01-02 15:04")
	s.store.Cursor = ""
	s.store.ProcessedIDs = nil
	s.store.ContextTokens = map[string]string{}
	s.store.History = map[string][]model.ChatMessage{}
	s.sessionExpired = false
	err := s.persistLocked()
	s.mu.Unlock()
	if err != nil {
		return err
	}
	log.Printf("[WeChat] linked account %s", status.ILinkBotID)
	s.startPoller()
	return nil
}

func (s *Service) qrCurrent(gen int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.qrGen == gen
}

func (s *Service) setQRStatus(gen int, status, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.qrGen != gen {
		return
	}
	s.qr.Status = status
	s.qr.Message = message
}

func (s *Service) armVerify(gen int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.qrGen != gen {
		return
	}
	s.qr.Status = "verify"
	s.qr.Message = ""
	s.verifyCode = ""
	s.verifyWait = make(chan struct{})
}

func (s *Service) waitVerify(ctx context.Context) (string, bool) {
	s.mu.Lock()
	ch := s.verifyWait
	s.mu.Unlock()
	if ch == nil {
		return "", false
	}
	select {
	case <-ctx.Done():
		return "", false
	case <-ch:
	}
	s.mu.Lock()
	code := s.verifyCode
	s.verifyCode = ""
	s.mu.Unlock()
	return code, code != ""
}
