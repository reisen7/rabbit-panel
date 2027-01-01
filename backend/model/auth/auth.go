package auth

import "time"

const AdminUsername = "admin"

// Session 会话信息
type Session struct {
	Username           string    `json:"username"`
	ExpiresAt          time.Time `json:"expires_at"`
	NeedChangePassword bool      `json:"need_change_password"`
}

// User 用户信息
type User struct {
	ID                 int       `json:"id"`
	Username           string    `json:"username"`
	PasswordHash       string    `json:"-"`
	NeedChangePassword bool      `json:"need_change_password"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

// LoginRequest 登录请求
type LoginRequest struct {
	Username  string `json:"username,omitempty"` // 旧客户端可指定用户名，默认使用管理员账户。
	Password  string `json:"password"`
	CaptchaID string `json:"captcha_id"`
	Captcha   string `json:"captcha"`
}

// ChangePasswordRequest 修改密码请求
type ChangePasswordRequest struct {
	OldPassword string `json:"old_password"`
	NewPassword string `json:"new_password"`
}

// LoginResponse 登录响应
type LoginResponse struct {
	Username               string `json:"username"`
	Token                  string `json:"token,omitempty"`
	NeedChangePassword     bool   `json:"need_change_password"`
	TOTPRequired           bool   `json:"totp_required,omitempty"`
	ChallengeToken         string `json:"challenge_token,omitempty"`
	RecoveryCodeUsed       *bool  `json:"recovery_code_used,omitempty"`
	RecoveryCodesRemaining *int   `json:"recovery_codes_remaining,omitempty"`
	Message                string `json:"message"`
}

// CurrentUserResponse 当前用户信息响应
type CurrentUserResponse struct {
	Username           string `json:"username"`
	NeedChangePassword bool   `json:"need_change_password"`
}

// The challenge response deliberately has no session or password-change fields.
type LoginChallengeResponse struct {
	Username       string `json:"username"`
	TOTPRequired   bool   `json:"totp_required"`
	ChallengeToken string `json:"challenge_token"`
	Message        string `json:"message"`
}

type TOTPVerifyLoginRequest struct {
	ChallengeToken string `json:"challenge_token"`
	Code           string `json:"code"`
}

type TOTPVerifyLoginError struct {
	Error            string `json:"error"`
	ChallengeExpired bool   `json:"challenge_expired"`
}

type TOTPStatusResponse struct {
	Enabled                bool `json:"enabled"`
	RecoveryCodesRemaining int  `json:"recovery_codes_remaining"`
}

type TOTPSetupResponse struct {
	SetupToken string `json:"setup_token"`
	Secret     string `json:"secret"`
	OTPAuthURI string `json:"otpauth_uri"`
	QRCode     string `json:"qr_code"`
}

type TOTPCredentials struct {
	Password string `json:"password"`
	Code     string `json:"code"`
}

type TOTPEnableRequest struct {
	TOTPCredentials
	SetupToken string `json:"setup_token"`
}

type RecoveryCodesResponse struct {
	RecoveryCodes          []string `json:"recovery_codes"`
	RecoveryCodesRemaining int      `json:"recovery_codes_remaining"`
}

type TOTPEnableResponse struct {
	Enabled bool `json:"enabled"`
	RecoveryCodesResponse
}

type TOTPDisableResponse struct {
	Enabled bool   `json:"enabled"`
	Message string `json:"message"`
}
