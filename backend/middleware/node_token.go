package middleware

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"strconv"
	"strings"
	"sync"
	"time"
)

// nodeTokenTolerance 是节点令牌的时间容忍窗。
// 与文档约定的主/工作节点时钟偏差上限（1 小时）一致：
// 令牌只在签发前后 1 小时内有效，过期或来自更远未来的令牌一律拒绝。
const nodeTokenTolerance = time.Hour

const (
	nodeTokenV2Prefix   = "v2"
	nodeReplayMaxEntry  = 100000
	nodeNonceByteLength = 16
)

// nodeNonceCache 记录已消费过的节点请求 nonce，防止令牌在时间窗内被重放。
type nodeNonceCache struct {
	mu          sync.Mutex
	seen        map[string]time.Time
	lastCleanup time.Time
}

var defaultNodeNonceCache = &nodeNonceCache{
	seen: make(map[string]time.Time),
}

// checkAndMark 在未见过时写入并返回 true；若已使用过（重放）返回 false。
func (c *nodeNonceCache) checkAndMark(key string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	ttl := 2 * nodeTokenTolerance
	if now.Sub(c.lastCleanup) > 5*time.Minute || len(c.seen) >= nodeReplayMaxEntry {
		for k, exp := range c.seen {
			if now.After(exp) {
				delete(c.seen, k)
			}
		}
		c.lastCleanup = now
		// 极端高并发下防止内存无限增长（4GB 设备防护）
		if len(c.seen) >= nodeReplayMaxEntry {
			c.seen = make(map[string]time.Time)
		}
	}

	if exp, exists := c.seen[key]; exists && !now.After(exp) {
		return false
	}
	c.seen[key] = now.Add(ttl)
	return true
}

// ResetNodeNonceCache 仅用于单元测试重置重放缓存。
func ResetNodeNonceCache() {
	defaultNodeNonceCache.mu.Lock()
	defaultNodeNonceCache.seen = make(map[string]time.Time)
	defaultNodeNonceCache.lastCleanup = time.Time{}
	defaultNodeNonceCache.mu.Unlock()
}

// GenerateNodeRequestToken 生成绑定请求要素（方法、路径、查询串）与一次性随机 nonce 的 v2 节点令牌。
// 格式：v2.<unix秒>.<hex(nonce)>.<hex(HMAC-SHA256(secret, "v2\n"+nodeID+"\n"+ts+"\n"+nonce+"\n"+METHOD+"\n"+path+"\n"+rawQuery))>
//
// 相比 v1：
// 1. 携带随机 nonce 并由接收端做一次性去重，捕获后无法重放；
// 2. 绑定请求方法/路径/查询串，无法把读请求令牌跨端点复用到写/exec 接口。
func GenerateNodeRequestToken(nodeID, secret, method, path, rawQuery string) string {
	b := make([]byte, nodeNonceByteLength)
	_, _ = rand.Read(b)
	return GenerateNodeRequestTokenAt(nodeID, secret, method, path, rawQuery, time.Now(), hex.EncodeToString(b))
}

// GenerateNodeRequestTokenAt 与 GenerateNodeRequestToken 相同，允许注入时间与 nonce（供测试使用）。
func GenerateNodeRequestTokenAt(nodeID, secret, method, path, rawQuery string, at time.Time, nonce string) string {
	ts := strconv.FormatInt(at.Unix(), 10)
	mac := nodeRequestTokenMAC(nodeID, ts, nonce, method, path, rawQuery, secret)
	return nodeTokenV2Prefix + "." + ts + "." + nonce + "." + mac
}

func nodeRequestTokenMAC(nodeID, ts, nonce, method, path, rawQuery, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(nodeTokenV2Prefix))
	mac.Write([]byte{'\n'})
	mac.Write([]byte(nodeID))
	mac.Write([]byte{'\n'})
	mac.Write([]byte(ts))
	mac.Write([]byte{'\n'})
	mac.Write([]byte(nonce))
	mac.Write([]byte{'\n'})
	mac.Write([]byte(strings.ToUpper(strings.TrimSpace(method))))
	mac.Write([]byte{'\n'})
	mac.Write([]byte(path))
	mac.Write([]byte{'\n'})
	mac.Write([]byte(rawQuery))
	return hex.EncodeToString(mac.Sum(nil))
}

// ValidateNodeRequestToken 校验 v2 节点请求令牌（时间窗 + 请求绑定 HMAC + 一次性 nonce 防重放）。
func ValidateNodeRequestToken(nodeID, token, secret, method, path, rawQuery string) bool {
	if nodeID == "" || token == "" || secret == "" {
		return false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 4 || parts[0] != nodeTokenV2Prefix {
		return false
	}
	tsPart, noncePart, macPart := parts[1], parts[2], parts[3]
	if tsPart == "" || !isValidNonceHex(noncePart) || macPart == "" {
		return false
	}
	ts, err := strconv.ParseInt(tsPart, 10, 64)
	if err != nil {
		return false
	}
	now := time.Now()
	issuedAt := time.Unix(ts, 0)
	if issuedAt.Before(now.Add(-nodeTokenTolerance)) || issuedAt.After(now.Add(nodeTokenTolerance)) {
		return false
	}
	expected := nodeRequestTokenMAC(nodeID, tsPart, noncePart, method, path, rawQuery, secret)
	if len(expected) != len(macPart) {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(expected), []byte(macPart)) != 1 {
		return false
	}
	// 验签通过后再记录 nonce，避免未认证垃圾请求污染重放表
	return defaultNodeNonceCache.checkAndMark(nodeID+":"+noncePart, now)
}

func isValidNonceHex(s string) bool {
	if len(s) < 16 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

// GenerateNodeToken 生成带时间戳的 HMAC-SHA256 节点令牌（v1 兼容辅助；生产请求认证已升级至 GenerateNodeRequestToken）。
func GenerateNodeToken(nodeID, secret string) string {
	return GenerateNodeTokenAt(nodeID, secret, time.Now())
}

// GenerateNodeTokenAt 与 GenerateNodeToken 相同，但使用指定时间（供测试与调用方注入时钟）。
func GenerateNodeTokenAt(nodeID, secret string, at time.Time) string {
	ts := strconv.FormatInt(at.Unix(), 10)
	return ts + "." + nodeTokenMAC(nodeID, ts, secret)
}

func nodeTokenMAC(nodeID, ts, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(nodeID))
	mac.Write([]byte{'.'})
	mac.Write([]byte(ts))
	return hex.EncodeToString(mac.Sum(nil))
}

// ValidateNodeToken 校验 v1 节点令牌的时间戳与 HMAC（仅保留兼容辅助；中间件已强制校验 v2 请求绑定令牌）。
func ValidateNodeToken(nodeID, token, secret string) bool {
	if nodeID == "" || token == "" || secret == "" {
		return false
	}
	tsPart, macPart, ok := strings.Cut(token, ".")
	if !ok || tsPart == "" || macPart == "" {
		return false
	}
	ts, err := strconv.ParseInt(tsPart, 10, 64)
	if err != nil {
		return false
	}
	issuedAt := time.Unix(ts, 0)
	now := time.Now()
	if issuedAt.Before(now.Add(-nodeTokenTolerance)) || issuedAt.After(now.Add(nodeTokenTolerance)) {
		return false
	}
	expected := nodeTokenMAC(nodeID, tsPart, secret)
	if len(expected) != len(macPart) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(macPart)) == 1
}
