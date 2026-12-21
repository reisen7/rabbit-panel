import request from '@/utils/request'
import type { CaptchaResponse, ChangePasswordRequest, LoginRequest, LoginResponse, UserInfo } from './types'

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
