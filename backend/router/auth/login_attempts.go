package auth

import (
	"sync"
	"time"
)

const (
	captchaThreshold = 3
	loginFailureTTL  = 15 * time.Minute
	maxLoginClients  = 50000
)

type loginAttempts struct {
	mu          sync.Mutex
	clients     map[string]*clientAttempts
	nextCleanup time.Time
}

type clientAttempts struct {
	busy      bool
	failures  int
	expiresAt time.Time
}

func (a *clientAttempts) needsCaptcha() bool {
	return a.failures >= captchaThreshold
}

func (a *clientAttempts) recordFailure(now time.Time) {
	a.failures++
	a.expiresAt = now.Add(loginFailureTTL)
}

// 每个 IP 同时只验证一次密码，避免并发请求一起通过验证码门槛。
// busy 期间只有当前请求可读写失败记录，密码校验不占用全局锁。
func (a *loginAttempts) begin(ip string, now time.Time) *clientAttempts {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.clients == nil {
		a.clients = make(map[string]*clientAttempts)
	}
	if !now.Before(a.nextCleanup) {
		for key, client := range a.clients {
			if !client.busy && !now.Before(client.expiresAt) {
				delete(a.clients, key)
			}
		}
		a.nextCleanup = now.Add(time.Minute)
	}

	client := a.clients[ip]
	if client == nil {
		if len(a.clients) >= maxLoginClients {
			return nil
		}
		client = &clientAttempts{}
		a.clients[ip] = client
	}
	if client.busy {
		return nil
	}
	if !now.Before(client.expiresAt) {
		client.failures = 0
	}
	client.busy = true
	return client
}

func (a *loginAttempts) finish(ip string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	client := a.clients[ip]
	client.busy = false
	if client.failures == 0 {
		delete(a.clients, ip)
	}
}
