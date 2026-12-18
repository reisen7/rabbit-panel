export interface LoginRequest {
  password: string
  captcha_id?: string
  captcha?: string
}

export interface LoginFailure {
  error: string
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
}

export interface ChangePasswordRequest {
  old_password: string
  new_password: string
}

export interface UserInfo {
  username: string
  need_change_password: boolean
}
