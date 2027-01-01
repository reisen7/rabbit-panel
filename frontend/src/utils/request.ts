import axios, { type AxiosError, type AxiosInstance, type AxiosResponse, type InternalAxiosRequestConfig } from 'axios'
import { toast } from '@/composables/useToast'
import router from '@/router'
import { getTargetNodeId } from '@/features/node/targetNode'
import { useAuthStore } from '@/features/auth/store'

declare module 'axios' {
  interface AxiosRequestConfig {
    suppressErrorMessage?: boolean | ((error: AxiosError) => boolean)
  }
  interface InternalAxiosRequestConfig {
    suppressErrorMessage?: boolean | ((error: AxiosError) => boolean)
  }
}

// Create axios instance
const request: AxiosInstance = axios.create({
  baseURL: '/api',
  timeout: 30000,
  headers: {
    'Content-Type': 'application/json',
  },
})

/**
 * Centralized 401 handler shared by the axios interceptor and native fetch callers.
 * Clears the auth store so the router guard cannot bounce
 * /login back to the dashboard, then redirects to the login page once.
 */
export function handleUnauthorized(): void {
  const authStore = useAuthStore()
  if (!authStore.isAuthenticated) return
  authStore.clearSession()
  toast.error('登录已过期，请重新登录')
  if (router.currentRoute.value.name !== 'login') {
    void router.replace({
      name: 'login',
      query: { redirect: router.currentRoute.value.fullPath },
    })
  }
}

// Request interceptor
// 认证完全依赖 httpOnly cookie（同源自动携带），不再经手 token，
// 避免 XSS 通过 localStorage/JS 窃取凭证。
request.interceptors.request.use(
  (config: InternalAxiosRequestConfig) => {
    // Let the browser/Axios generate the multipart boundary instead of inheriting JSON Content-Type.
    if (typeof FormData !== 'undefined' && config.data instanceof FormData) {
      config.headers.delete('Content-Type')
    }
    const targetNodeId = getTargetNodeId()
    const url = (config.url || '').split('?')[0]?.replace(/\/+$/, '') || ''
    if (url === '/containers/all') {
      config.headers.delete('X-Target-Node')
    } else if (targetNodeId && isNodeScopedPath(url) && !config.headers.has('X-Target-Node')) {
      config.headers['X-Target-Node'] = targetNodeId
    }
    return config
  },
  (error: AxiosError) => {
    return Promise.reject(error)
  }
)

// Response interceptor
request.interceptors.response.use(
  (response: AxiosResponse) => {
    return response
  },
  (error: AxiosError) => {
    if (axios.isCancel(error)) return Promise.reject(error)

    const status = error.response?.status
    const data = error.response?.data
    const suppressErrorMessage = (error.config as InternalAxiosRequestConfig | undefined)?.suppressErrorMessage

    // Silent polling still expires the session. Auth flows handle their own 401s.
    if (status === 401) {
      const path = error.config?.url?.split(/[?#]/, 1)[0] ?? ''
      if (!/^\/auth\/(?:login|totp\/verify-login|status|logout|captcha)\/*$/.test(path)) handleUnauthorized()
      return Promise.reject(error)
    }

    if (typeof suppressErrorMessage === 'function' ? suppressErrorMessage(error) : suppressErrorMessage) {
      return Promise.reject(error)
    }

    if (status === 403) {
      // Check if password change is required
      if (typeof data === 'object' && data !== null && 'need_change_password' in data) {
        // This will be handled by the auth store
        return Promise.reject({ ...error, needChangePassword: true })
      }
      toast.error('没有权限执行此操作')
    } else if (status && status >= 500) {
      // 尝试获取后端返回的错误信息
      const errorMsg = getErrorMessage(data)
      toast.error(errorMsg || '服务器错误，请稍后重试')
    } else if (status === 400 || status === 404 || status === 409) {
      // 客户端错误，显示后端返回的具体信息
      const errorMsg = getErrorMessage(data)
      if (errorMsg) {
        toast.error(errorMsg)
      }
    } else {
      const errorMsg = getErrorMessage(data)
      if (errorMsg) {
        toast.error(errorMsg)
      } else if (error.message) {
        toast.error(error.message)
      }
    }

    return Promise.reject(error)
  }
)

/**
 * 从响应数据中提取错误信息
 * 支持纯文本和 JSON 格式
 */
function isNodeScopedPath(url: string): boolean {
  return ['/containers', '/networks', '/volumes', '/compose', '/schedules', '/registries', '/images'].some(
    (prefix) => url === prefix || url.startsWith(`${prefix}/`)
  )
}

export function getErrorMessage(data: unknown): string | null {
  if (!data) return null
  
  // 如果是字符串，直接返回
  if (typeof data === 'string') {
    return data.trim() || null
  }
  
  // 如果是对象，尝试获取 error 或 message 字段
  if (typeof data === 'object' && data !== null) {
    const obj = data as Record<string, unknown>
    if (typeof obj.error === 'string') return obj.error
    if (typeof obj.message === 'string') return obj.message
  }
  
  return null
}

export default request
