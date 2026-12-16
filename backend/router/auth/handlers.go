package auth

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"rabbit-panel/middleware"
	authmodel "rabbit-panel/model/auth"
)

func (r *handlers) handleCaptcha(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	captchaID, imgBase64, err := middleware.GetCaptchaManager().Generate()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "生成验证码失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"captcha_id": captchaID,
		"image":      "data:image/png;base64," + imgBase64,
	})
}

func (r *handlers) handleLogin(c *gin.Context) {
	var reqBody authmodel.LoginRequest
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	ip := c.ClientIP()
	client := r.attempts.begin(ip, time.Now())
	if client == nil {
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "请求过于频繁，请稍后再试"})
		return
	}
	defer r.attempts.finish(ip)

	// 旧客户端主动提交的验证码也按一次性规则校验。
	if client.needsCaptcha() || reqBody.CaptchaID != "" || reqBody.Captcha != "" {
		if !middleware.GetCaptchaManager().Verify(reqBody.CaptchaID, reqBody.Captcha) {
			c.JSON(http.StatusBadRequest, gin.H{
				"error":            "请输入有效的图片验证码",
				"captcha_required": client.needsCaptcha(),
			})
			return
		}
	}

	if reqBody.Username == "" {
		reqBody.Username = authmodel.AdminUsername
	}
	user, err := r.app.SQLiteRepo.GetUser(reqBody.Username)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "登录服务暂不可用"})
		return
	}
	if user == nil || r.app.SQLiteRepo.VerifyPassword(user.ID, reqBody.Password) != nil {
		client.recordFailure(time.Now())
		c.JSON(http.StatusUnauthorized, gin.H{
			"error":            "密码错误",
			"captcha_required": client.needsCaptcha(),
		})
		return
	}

	token, err := middleware.GenerateToken(user.Username, user.NeedChangePassword, r.app.JWTSecret)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "创建登录会话失败"})
		return
	}
	client.failures = 0
	r.setAuthCookie(c, token, 86400)
	c.JSON(http.StatusOK, authmodel.LoginResponse{
		Username:           user.Username,
		Token:              token,
		NeedChangePassword: user.NeedChangePassword,
		Message:            "登录成功",
	})
}

func (r *handlers) handleChangePassword(c *gin.Context) {
	var reqBody struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	username, _ := c.Get("username")
	usernameStr, ok := username.(string)
	if !ok || usernameStr == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "未授权"})
		return
	}

	err := r.app.SQLiteRepo.ChangePassword(usernameStr, reqBody.OldPassword, reqBody.NewPassword)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	token, _ := middleware.GenerateToken(usernameStr, false, r.app.JWTSecret)
	r.setAuthCookie(c, token, 86400)
	c.JSON(http.StatusOK, gin.H{"message": "密码修改成功", "token": token})
}

// setAuthCookie 写入登录态 Cookie。
//
// Secure 标志随实际连接协议自动决定：原生 HTTPS、TLS 终止于反向代理
// （X-Forwarded-Proto: https）或请求本身是 TLS 时置为 true，避免明文链路携带 token。
func (r *handlers) setAuthCookie(c *gin.Context, value string, maxAge int) {
	secure := r.app.TLS.Enabled ||
		c.Request.TLS != nil ||
		strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
	// SameSite=Lax：跨站子请求不携带登录态，CSRF 纵深防御（面板 API 均为同源）
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie("token", value, maxAge, "/", "", secure, true)
}

func (r *handlers) handleLogout(c *gin.Context) {
	r.setAuthCookie(c, "", -1)
	c.JSON(http.StatusOK, gin.H{"message": "登出成功"})
}

func (r *handlers) handleGetCurrentUser(c *gin.Context) {
	username, _ := c.Get("username")
	needChangePassword, _ := c.Get("need_change_password")
	c.JSON(http.StatusOK, gin.H{
		"username":             username,
		"need_change_password": needChangePassword == true,
	})
}
