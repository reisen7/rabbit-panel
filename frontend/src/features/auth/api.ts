import request from '@/utils/request'
import type {
  CaptchaResponse, ChangePasswordRequest, LoginRequest, LoginResponse, UserInfo,
  TotpDisableRequest, TotpEnableRequest, TotpEnableResponse, TotpRecoveryCodesResponse,
  TotpRegenerateRecoveryRequest, TotpSetupResponse, TotpStatusResponse, TotpVerifyLoginRequest,
} from './types'

export const authApi = {
  /**
   * Get captcha image
   * @returns Captcha ID and base64 image
   */
  async getCaptcha(): Promise<CaptchaResponse> {
    const response = await request.get<CaptchaResponse>('/auth/captcha', { suppressErrorMessage: true })
    return response.data
  },

  async login(data: LoginRequest): Promise<LoginResponse> {
    const response: { data: LoginResponse } = await request.post<LoginResponse>('/auth/login', data, {
      suppressErrorMessage: true,
    })
    return response.data
  },

  async verifyTotpLogin(data: TotpVerifyLoginRequest): Promise<LoginResponse> {
    const response = await request.post<LoginResponse>('/auth/totp/verify-login', data, {
      suppressErrorMessage: true,
    })
    return response.data
  },

  async getTotpStatus(): Promise<TotpStatusResponse> {
    const response = await request.get<TotpStatusResponse>('/auth/totp/status', { suppressErrorMessage: true })
    return response.data
  },

  async setupTotp(): Promise<TotpSetupResponse> {
    const response = await request.post<TotpSetupResponse>('/auth/totp/setup', undefined, { suppressErrorMessage: true })
    return response.data
  },

  async enableTotp(data: TotpEnableRequest): Promise<TotpEnableResponse> {
    const response = await request.post<TotpEnableResponse>('/auth/totp/enable', data, { suppressErrorMessage: true })
    return response.data
  },

  async disableTotp(data: TotpDisableRequest): Promise<void> {
    await request.post('/auth/totp/disable', data, { suppressErrorMessage: true })
  },

  async regenerateRecoveryCodes(data: TotpRegenerateRecoveryRequest): Promise<TotpRecoveryCodesResponse> {
    const response = await request.post<TotpRecoveryCodesResponse>('/auth/totp/recovery-codes', data, {
      suppressErrorMessage: true,
    })
    return response.data
  },

  /**
   * Logout current user
   * Clears server-side session
   */
  async logout(): Promise<void> {
    await request.post('/auth/logout', undefined, { suppressErrorMessage: true })
  },

  /**
   * Change user password
   * @param data Old and new password
   * @returns Response with new token if successful
   */
  async changePassword(data: ChangePasswordRequest): Promise<{ message: string; token: string }> {
    const response = await request.post<{ message: string; token: string }>('/auth/change-password', data)
    return response.data
  },

  /**
   * Get current user information
   * @returns User info including username and password change requirement
   */
  async getCurrentUser(): Promise<UserInfo> {
    const response = await request.get<UserInfo>('/auth/me')
    return response.data
  },
}

export default authApi
