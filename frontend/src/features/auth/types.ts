export interface LoginRequest {
  username: string
  password: string
  captcha_id?: string
  captcha?: string
}

export interface CaptchaResponse {
  captcha_id: string
  image: string
}

export interface LoginResponse {
  token: string
  need_change_password: boolean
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
