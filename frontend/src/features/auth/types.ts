export interface LoginRequest {
  password: string
  captcha_id?: string
  captcha?: string
}

export interface LoginFailure {
  error: string
  challenge_expired?: boolean
  captcha_required?: boolean
  retry_after_seconds?: number
}

export interface CaptchaResponse {
  captcha_id: string
  image: string
}

export interface LoginResponse extends UserInfo {
  token: string
  message: string
  totp_required?: boolean
  challenge_token?: string
  recovery_code_used?: boolean
  recovery_codes_remaining?: number
}

export interface TotpStatusResponse {
  enabled: boolean
  recovery_codes_remaining: number
}

export interface TotpSetupResponse {
  setup_token: string
  secret: string
  otpauth_uri: string
  qr_code: string
}

export interface TotpVerifyLoginRequest {
  challenge_token: string
  code: string
}

export interface TotpEnableRequest {
  setup_token: string
  password: string
  code: string
}

export interface TotpEnableResponse extends TotpRecoveryCodesResponse {
  enabled: boolean
}

export interface TotpDisableRequest {
  password: string
  code: string
}

export interface TotpRegenerateRecoveryRequest {
  password: string
  code: string
}

export interface TotpRecoveryCodesResponse {
  recovery_codes: string[]
  recovery_codes_remaining: number
}

export interface ChangePasswordRequest {
  old_password: string
  new_password: string
}

export interface UserInfo {
  username: string
  need_change_password: boolean
}
