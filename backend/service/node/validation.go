package node

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

// ValidateNodeAddress 校验节点自报地址的格式。
// 注册端点只凭 NODE_SECRET 认证，地址若不校验，攻击者可借 userinfo/路径变形
// 伪装或混淆代理目标。合法形式为 [http(s)://]host:port，不允许用户信息、路径、查询串。
func ValidateNodeAddress(address string) error {
	raw := strings.TrimSpace(address)
	if raw == "" {
		return fmt.Errorf("节点地址为空")
	}
	rest := raw
	if idx := strings.Index(rest, "://"); idx >= 0 {
		scheme := strings.ToLower(rest[:idx])
		if scheme != "http" && scheme != "https" {
			return fmt.Errorf("节点地址协议仅支持 http/https")
		}
		rest = rest[idx+3:]
	}
	if rest == "" {
		return fmt.Errorf("节点地址缺少主机")
	}
	if strings.ContainsAny(rest, "/?#@") {
		return fmt.Errorf("节点地址只能包含主机与端口")
	}
	host, port, err := net.SplitHostPort(rest)
	if err != nil {
		return fmt.Errorf("节点地址必须是 host:port 形式")
	}
	if strings.TrimSpace(host) == "" {
		return fmt.Errorf("节点地址缺少主机")
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return fmt.Errorf("节点端口无效")
	}
	if ip := net.ParseIP(host); ip != nil {
		if isBlockedNodeIP(ip, allowLoopbackNodeAddr()) {
			return fmt.Errorf("节点地址指向受限或元数据网段，已拒绝")
		}
	} else {
		if !validNodeHostname(host) {
			return fmt.Errorf("节点主机名无效")
		}
		if !allowLoopbackNodeAddr() && isLoopbackHostname(host) {
			return fmt.Errorf("节点地址不允许使用本地环回主机名")
		}
	}
	return nil
}

var awsIPv6MetadataIP = net.ParseIP("fd00:ec2::254")

// allowLoopbackNodeAddr 仅在显式配置 NODE_ALLOW_LOOPBACK=true（本机联调/单测）时允许环回节点地址。
// 链路本地与云元数据地址（169.254.0.0/16、fe80::/10、fd00:ec2::254 等）始终禁止。
func allowLoopbackNodeAddr() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("NODE_ALLOW_LOOPBACK"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func isLoopbackHostname(host string) bool {
	lower := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	return lower == "localhost" || strings.HasSuffix(lower, ".localhost")
}

// isBlockedNodeIP 拦截 SSRF 高危目标：未指定地址、链路本地/云元数据、组播；
// 默认同时拦截环回地址（127.0.0.0/8、::1），局域网私网（10/172.16/192.168）保持放行。
func isBlockedNodeIP(ip net.IP, allowLoopback bool) bool {
	if ip == nil {
		return true
	}
	if ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return true
	}
	if awsIPv6MetadataIP != nil && ip.Equal(awsIPv6MetadataIP) {
		return true
	}
	if !allowLoopback && ip.IsLoopback() {
		return true
	}
	return false
}

// validNodeHostname 放宽版主机名校验：字母/数字/点/连字符/下划线（兼容 docker 服务名），
// 不允许空白与控制字符。
func validNodeHostname(host string) bool {
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	for _, r := range host {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// ValidateNodeID 校验节点自报 ID：非空、限长、无空白与控制字符。
// 节点 ID 是节点 map 的键，出现在 HMAC 令牌消息与 HTTP 头中，
// 不能携带路径/URL 语义字符（/ \ @ ? # & = %），
// 避免被用于路径穿越、URL 解析混淆或头/查询串拼接攻击。
// 冒号、点、横线、下划线与 Unicode 字母仍然合法（如 worker-1、hostname:10001）。
func ValidateNodeID(id string) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("节点 ID 为空")
	}
	if len(id) > 255 {
		return fmt.Errorf("节点 ID 过长")
	}
	if strings.ContainsAny(id, `/\@?#&=%`) {
		return fmt.Errorf("节点 ID 含非法字符")
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f || r == ' ' {
			return fmt.Errorf("节点 ID 含非法字符")
		}
	}
	return nil
}
