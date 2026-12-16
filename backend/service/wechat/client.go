package wechat

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (s *Service) notify(ctx context.Context, base, token, path string) {
	if token == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := s.postJSON(ctx, base, path, map[string]any{"base_info": s.baseInfo()}, token, 10*time.Second, nil); err != nil {
		log.Printf("[WeChat] %s: %v", path, err)
	}
}

func (s *Service) baseInfo() map[string]string {
	return map[string]string{
		"channel_version": ilinkChannelVersion,
		"bot_agent":       "RabbitPanel/2.3.0",
	}
}

func (s *Service) postJSON(ctx context.Context, base, path string, body any, token string, timeout time.Duration, out any) error {
	return s.do(ctx, http.MethodPost, base, path, body, token, timeout, out)
}

func (s *Service) getJSON(ctx context.Context, base, path string, timeout time.Duration, out any) error {
	return s.do(ctx, http.MethodGet, base, path, nil, "", timeout, out)
}

func (s *Service) do(ctx context.Context, method, base, path string, body any, token string, timeout time.Duration, out any) error {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("iLink-App-Id", "bot")
	req.Header.Set("iLink-App-ClientVersion", ilinkClientVersion)
	if token != "" {
		req.Header.Set("AuthorizationType", "ilink_bot_token")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-WECHAT-UIN", randomWeChatUIN())
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("微信接口 HTTP %d", resp.StatusCode)
	}
	if err := checkILink(payload); err != nil {
		return err
	}
	if out != nil && len(bytes.TrimSpace(payload)) > 0 {
		return json.Unmarshal(payload, out)
	}
	return nil
}

func checkILink(payload []byte) error {
	if len(bytes.TrimSpace(payload)) == 0 {
		return nil
	}
	var env struct {
		Ret     *int   `json:"ret"`
		ErrCode *int   `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(payload, &env); err != nil {
		return err
	}
	code := 0
	if env.ErrCode != nil && *env.ErrCode != 0 {
		code = *env.ErrCode
	} else if env.Ret != nil && *env.Ret != 0 {
		code = *env.Ret
	}
	if code == 0 {
		return nil
	}
	if code == -14 {
		return errSessionExpired
	}
	if env.ErrMsg == "" {
		return fmt.Errorf("微信接口错误 %d", code)
	}
	return errors.New(env.ErrMsg)
}

func randomWeChatUIN() string {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return base64.StdEncoding.EncodeToString([]byte("1"))
	}
	n := binary.BigEndian.Uint32(buf[:])
	return base64.StdEncoding.EncodeToString([]byte(strconv.FormatUint(uint64(n), 10)))
}
