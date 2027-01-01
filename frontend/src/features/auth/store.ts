import { defineStore, getActivePinia } from 'pinia'
import { ref, computed } from 'vue'
import { cancelAllConfirms } from '@/composables/useConfirm'
import { authApi } from './api'
import type { LoginRequest, UserInfo } from './types'
import { useUpdateStore } from '@/features/update/store'

type LogoutResult = { ok: true } | { ok: false; error: unknown }

/**
 * Authentication store
 *
 * 认证完全依赖 httpOnly cookie：前端 JS 不接触 token，
 * XSS 无法窃取凭证。authenticated 只是会话状态的内存镜像，
 * 页面刷新后由路由守卫触发 checkAuth 向服务端重建。
 */
export const useAuthStore = defineStore('auth', () => {
  const pinia = getActivePinia()
  const updateStore = useUpdateStore()
  // State
  const authenticated = ref(false)
  const authChecked = ref(false)
  const username = ref<string | null>(null)
  const needChangePassword = ref(false)

  // Getters
  const isAuthenticated = computed(() => authenticated.value)

  // Actions

  async function login(credentials: LoginRequest) {
    const response = await authApi.login(credentials)
    if (response.totp_required && response.challenge_token) {
      return { totpRequired: true as const, challengeToken: response.challenge_token, username: response.username }
    }
    acceptSession(response)
    return { totpRequired: false as const }
  }

  async function verifyTotpLogin(challengeToken: string, code: string) {
    const response = await authApi.verifyTotpLogin({ challenge_token: challengeToken, code })
    acceptSession(response)
    return response
  }

  function acceptSession(response: UserInfo) {
    // 后端已通过 Set-Cookie 写入 httpOnly 会话，这里只记录状态
    authenticated.value = true
    authChecked.value = true
    username.value = response.username
    needChangePassword.value = response.need_change_password ?? false
  }

  /**
   * Logout current user
   * Clears local state and server session
   */
  async function logout(): Promise<LogoutResult> {
    try {
      await authApi.logout()
    } catch (error) {
      const status = (error as { response?: { status?: number } })?.response?.status
      if (status !== 401) return { ok: false, error }
    }
    clearSession()
    return { ok: true }
  }

  /**
   * Clear local auth state without calling the API
   * Used when the session is already invalid (e.g. a 401 response)
   */
  function resetContainerCreateSession(): void {
    // Read the existing store from the Pinia registry to avoid a static import cycle
    // through the container HTTP layer. A store that was never created has no state.
    const registry = (pinia ?? getActivePinia()) as unknown as {
      _s?: Map<string, { resetSession?: () => void }>
    } | null
    registry?._s?.get('containerCreate')?.resetSession?.()
  }

  function clearSession(): void {
    cancelAllConfirms()
    authenticated.value = false
    username.value = null
    needChangePassword.value = false
    updateStore.resetAllState()
    resetContainerCreateSession()
  }

  /**
   * Change user password
   * @param oldPassword Current password
   * @param newPassword New password
   */
  async function changePassword(oldPassword: string, newPassword: string): Promise<void> {
    await authApi.changePassword({
      old_password: oldPassword,
      new_password: newPassword,
    })

    // Password changed, no longer need to change
    needChangePassword.value = false
  }

  /**
   * Check authentication status
   * Verifies the cookie session by fetching current user info
   * @returns true if authenticated
   */
  async function checkAuth(): Promise<boolean> {
    try {
      const userInfo = await authApi.getCurrentUser()
      acceptSession(userInfo)
      return true
    } catch {
      // Session invalid or absent
      clearSession()
      authChecked.value = true
      return false
    }
  }

  return {
    // State
    authenticated,
    authChecked,
    username,
    needChangePassword,
    // Getters
    isAuthenticated,
    // Actions
    login,
    verifyTotpLogin,
    logout,
    clearSession,
    clearAuth: clearSession,
    changePassword,
    checkAuth,
  }
})
