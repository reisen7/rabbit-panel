package auth

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"rabbit-panel/middleware"
	authmodel "rabbit-panel/model/auth"
	"rabbit-panel/repository/sqlite"
	"rabbit-panel/router/respond"
	authsvc "rabbit-panel/service/auth"
)

// Workers share the cluster signing key but must never issue panel sessions.
func (r *handlers) rejectWorker(c *gin.Context) bool {
	if r.app == nil || r.app.Mode != "worker" {
		return false
	}
	c.AbortWithStatusJSON(http.StatusForbidden, respond.ErrorBody{Error: "Worker 节点不提供面板登录或账户管理"})
	return true
}

func (r *handlers) handleCaptcha(c *gin.Context) {
	if r.rejectWorker(c) {
		return
	}
	c.Header("Cache-Control", "no-store")
	captchaID, imgBase64, err := middleware.GetCaptchaManager().Generate()
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, "生成验证码失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"captcha_id": captchaID,
		"image":      "data:image/png;base64," + imgBase64,
	})
}

func (r *handlers) handleLogin(c *gin.Context) {
	if r.rejectWorker(c) {
		return
	}
	var reqBody authmodel.LoginRequest
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}

	ip := c.ClientIP()
	client := r.attempts.begin(ip, time.Now())
	if client == nil {
		respond.Error(c, http.StatusTooManyRequests, "请求过于频繁，请稍后再试")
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
		respond.Error(c, http.StatusInternalServerError, "登录服务暂不可用")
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

	if r.app.TOTPService != nil {
		challenge, err := r.app.TOTPService.BeginLogin(user)
		if err != nil {
			respondTOTPError(c, err)
			return
		}
		if challenge != "" {
			client.failures = 0
			c.Header("Cache-Control", "no-store")
			c.JSON(http.StatusOK, authmodel.LoginChallengeResponse{
				Username: user.Username, TOTPRequired: true, ChallengeToken: challenge, Message: "请输入两步验证码",
			})
			return
		}
	} else if user.TOTPEnabled {
		respond.Error(c, http.StatusServiceUnavailable, "两步验证服务暂不可用")
		return
	}

	if r.issueSession(c, user, authmodel.LoginResponse{}) {
		client.failures = 0
	}
}

func (r *handlers) issueSession(c *gin.Context, user *sqlite.UserRecord, response authmodel.LoginResponse) bool {
	response.Username = user.Username
	response.NeedChangePassword = user.NeedChangePassword
	response.Token = r.issueSessionCookie(c, user.Username, user.NeedChangePassword, user.TokenVersion)
	if response.Token == "" {
		return false
	}
	response.Message = "登录成功"
	c.JSON(http.StatusOK, response)
	return true
}

func (r *handlers) issueSessionCookie(c *gin.Context, username string, needChangePassword bool, version int64) string {
	token, err := middleware.GenerateTokenWithVersion(username, needChangePassword, version, r.app.JWTSecret)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, "创建登录会话失败")
		return ""
	}
	r.setAuthCookie(c, token, 86400)
	return token
}

// Password and TOTP writes rotate the version atomically. Never adopt a later
// generation if another request revoked this session during the change.
func (r *handlers) refreshSession(c *gin.Context) string {
	username := c.GetString("username")
	version, err := r.app.SQLiteRepo.GetTokenVersion(username)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, "刷新登录会话失败")
		return ""
	}
	if previous := c.GetInt64("token_version"); previous > 0 && version != previous+1 {
		respond.Error(c, http.StatusUnauthorized, "token 无效或已过期")
		return ""
	}
	return r.issueSessionCookie(c, username, false, version)
}

func (r *handlers) handleChangePassword(c *gin.Context) {
	if r.rejectWorker(c) {
		return
	}
	var reqBody struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}

	username, _ := c.Get("username")
	usernameStr, ok := username.(string)
	if !ok || usernameStr == "" {
		respond.Error(c, http.StatusUnauthorized, "未授权")
		return
	}

	changePassword := r.app.SQLiteRepo.ChangePassword
	if r.app.TOTPService != nil {
		changePassword = r.app.TOTPService.ChangePassword
	}
	err := changePassword(usernameStr, reqBody.OldPassword, reqBody.NewPassword)
	if err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	token := r.refreshSession(c)
	if token == "" {
		return
	}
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
	if r.rejectWorker(c) {
		return
	}
	r.setAuthCookie(c, "", -1)
	if _, err := r.app.SQLiteRepo.IncrementTokenVersion(c.GetString("username")); err != nil {
		respond.Error(c, http.StatusInternalServerError, "注销登录会话失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "登出成功"})
}

func (r *handlers) handleGetCurrentUser(c *gin.Context) {
	if r.rejectWorker(c) {
		return
	}
	username, _ := c.Get("username")
	needChangePassword, _ := c.Get("need_change_password")
	c.JSON(http.StatusOK, gin.H{
		"username":             username,
		"need_change_password": needChangePassword == true,
	})
}

func respondTOTPError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, authsvc.ErrAlreadyEnabled), errors.Is(err, authsvc.ErrNotEnabled):
		respond.Error(c, http.StatusConflict, err.Error())
	case errors.Is(err, authsvc.ErrInvalidCredentials):
		respond.Error(c, http.StatusBadRequest, err.Error())
	case errors.Is(err, authsvc.ErrStoreFull):
		respond.Error(c, http.StatusTooManyRequests, err.Error())
	default:
		respond.Error(c, http.StatusInternalServerError, "两步验证服务暂不可用")
	}
}

func (r *handlers) handleVerifyLogin(c *gin.Context) {
	if r.rejectWorker(c) {
		return
	}
	var req authmodel.TOTPVerifyLoginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusUnauthorized, authmodel.TOTPVerifyLoginError{Error: authsvc.ErrInvalidChallenge.Error(), ChallengeExpired: true})
		return
	}
	result, err := r.app.TOTPService.VerifyLogin(req.ChallengeToken, req.Code)
	if errors.Is(err, authsvc.ErrInvalidChallenge) {
		c.JSON(http.StatusUnauthorized, authmodel.TOTPVerifyLoginError{Error: err.Error(), ChallengeExpired: result.ChallengeExpired})
		return
	}
	if err != nil {
		respondTOTPError(c, err)
		return
	}
	user, err := r.app.SQLiteRepo.GetUser(result.Username)
	if err != nil {
		respondTOTPError(c, err)
		return
	}
	if user == nil || !user.TOTPEnabled || user.NeedChangePassword != result.NeedChangePassword {
		c.JSON(http.StatusUnauthorized, authmodel.TOTPVerifyLoginError{Error: authsvc.ErrInvalidChallenge.Error(), ChallengeExpired: true})
		return
	}
	r.issueSession(c, user, authmodel.LoginResponse{
		RecoveryCodeUsed: &result.RecoveryCodeUsed, RecoveryCodesRemaining: &result.RecoveryCodesRemaining,
	})
}

func (r *handlers) handleTOTPStatus(c *gin.Context) {
	if r.rejectWorker(c) {
		return
	}
	user, err := r.app.SQLiteRepo.GetUser(c.GetString("username"))
	if err != nil {
		respondTOTPError(c, err)
		return
	}
	if user == nil {
		respond.Error(c, http.StatusUnauthorized, "未授权")
		return
	}
	c.JSON(http.StatusOK, authmodel.TOTPStatusResponse{Enabled: user.TOTPEnabled, RecoveryCodesRemaining: len(user.TOTPRecoveryHashes)})
}

func (r *handlers) handleTOTPSetup(c *gin.Context) {
	if r.rejectWorker(c) {
		return
	}
	setup, err := r.app.TOTPService.Setup(c.GetString("username"))
	if err != nil {
		respondTOTPError(c, err)
		return
	}
	c.JSON(http.StatusOK, setup)
}

func (r *handlers) handleTOTPEnable(c *gin.Context) {
	if r.rejectWorker(c) {
		return
	}
	var req authmodel.TOTPEnableRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	codes, err := r.app.TOTPService.Enable(c.GetString("username"), req)
	if err != nil {
		respondTOTPError(c, err)
		return
	}
	if r.refreshSession(c) == "" {
		return
	}
	c.JSON(http.StatusOK, authmodel.TOTPEnableResponse{Enabled: true, RecoveryCodesResponse: authmodel.RecoveryCodesResponse{
		RecoveryCodes: codes, RecoveryCodesRemaining: len(codes),
	}})
}

func (r *handlers) handleTOTPDisable(c *gin.Context) {
	if r.rejectWorker(c) {
		return
	}
	var req authmodel.TOTPCredentials
	if err := c.ShouldBindJSON(&req); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	if err := r.app.TOTPService.Disable(c.GetString("username"), req); err != nil {
		respondTOTPError(c, err)
		return
	}
	if r.refreshSession(c) == "" {
		return
	}
	c.JSON(http.StatusOK, authmodel.TOTPDisableResponse{Enabled: false, Message: "已关闭两步验证"})
}

func (r *handlers) handleRecoveryCodes(c *gin.Context) {
	if r.rejectWorker(c) {
		return
	}
	var req authmodel.TOTPCredentials
	if err := c.ShouldBindJSON(&req); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	codes, err := r.app.TOTPService.RegenerateRecoveryCodes(c.GetString("username"), req)
	if err != nil {
		respondTOTPError(c, err)
		return
	}
	c.JSON(http.StatusOK, authmodel.RecoveryCodesResponse{RecoveryCodes: codes, RecoveryCodesRemaining: len(codes)})
}
