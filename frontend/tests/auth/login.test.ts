import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import Login from '@/features/auth/Login.vue'
import { authApi } from '@/features/auth/api'
import { useAuthStore } from '@/features/auth/store'

const { push, showError } = vi.hoisted(() => ({ push: vi.fn(), showError: vi.fn() }))
vi.mock('vue-router', () => ({
  useRoute: () => ({ query: { redirect: '/schedules' } }),
  useRouter: () => ({ push }),
}))
vi.mock('@/features/update/store', () => ({ useUpdateStore: () => ({}) }))
vi.mock('@/features/auth/api', () => ({
  authApi: { getCaptcha: vi.fn(), login: vi.fn() },
}))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ success: vi.fn(), error: showError }) }))

enableAutoUnmount(afterEach)
afterEach(() => vi.resetAllMocks())

async function renderLogin() {
  vi.mocked(authApi.getCaptcha).mockResolvedValue({ captcha_id: 'test-id', image: 'captcha.png' })
  const pinia = createPinia()
  const wrapper = mount(Login, { global: { plugins: [pinia] }, attachTo: document.body })
  await flushPromises()
  return { wrapper, store: useAuthStore(pinia) }
}

describe('panel login', () => {
  it('submits only the password by default, then uses the server identity and redirect', async () => {
    vi.mocked(authApi.login).mockResolvedValue({
      username: 'operator', need_change_password: true, message: 'ok', token: 'test',
    })
    const { wrapper, store } = await renderLogin()
    expect(wrapper.findAll('input')).toHaveLength(1)
    expect(authApi.getCaptcha).not.toHaveBeenCalled()
    expect(wrapper.get('#login-password').attributes('autofocus')).toBeDefined()
    await wrapper.get('#login-password').setValue('test-password')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(authApi.login).toHaveBeenCalledWith({
      password: 'test-password',
    })
    expect(store.username).toBe('operator')
    expect(store.needChangePassword).toBe(true)
    expect(push).toHaveBeenCalledWith('/schedules')
  })

  it('shows and refreshes a one-time captcha only when the server requires it', async () => {
    const { wrapper, store } = await renderLogin()
    const submit = async () => {
      await wrapper.get('form').trigger('submit')
      await flushPromises()
    }
    await submit()
    expect(wrapper.text()).toContain('请输入密码')
    expect(authApi.login).not.toHaveBeenCalled()
    await wrapper.get('#login-password').setValue('wrong')
    vi.mocked(authApi.login).mockRejectedValueOnce({ response: { data: { captcha_required: false } } })
    await submit()
    expect(authApi.getCaptcha).not.toHaveBeenCalled()

    const challenge = { response: { data: { captcha_required: true } } }
    vi.mocked(authApi.login).mockRejectedValue(challenge)
    await submit()
    expect(authApi.getCaptcha).toHaveBeenCalledOnce()
    await submit()
    expect(wrapper.text()).toContain('请输入验证码')
    expect(authApi.login).toHaveBeenCalledTimes(2)
    await wrapper.get('#login-captcha').setValue('AB12')
    await submit()
    expect(authApi.login).toHaveBeenLastCalledWith({
      password: 'wrong', captcha: 'AB12', captcha_id: 'test-id',
    })
    expect(authApi.getCaptcha).toHaveBeenCalledTimes(2)
    expect(wrapper.get<HTMLInputElement>('#login-captcha').element.value).toBe('')
    expect(store.isAuthenticated).toBe(false)
    expect(push).not.toHaveBeenCalled()
  })

  it.each([
    [{}, 12],
    [{ retry_after_seconds: 7 }, 7],
  ])('uses Retry-After only when the response omits retry_after_seconds (%o)', async (data, seconds) => {
    const { wrapper } = await renderLogin()
    vi.mocked(authApi.login).mockRejectedValueOnce({
      response: { status: 429, headers: { 'retry-after': '12' }, data },
    })
    await wrapper.get('#login-password').setValue('test')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(showError).toHaveBeenCalledWith(expect.stringContaining(` ${seconds} 秒后重试`))
  })

  it('allows retrying a failed image load and keeps the current code when rate limited', async () => {
    const { wrapper } = await renderLogin()
    vi.mocked(authApi.login).mockRejectedValueOnce({ response: { data: { captcha_required: true } } })
    vi.mocked(authApi.getCaptcha).mockRejectedValueOnce(new Error('offline'))
    await wrapper.get('#login-password').setValue('test')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(wrapper.get('button[type="submit"]').attributes('disabled')).toBeDefined()
    await wrapper.get('button[title="点击刷新验证码"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('button[type="submit"]').attributes('disabled')).toBeUndefined()
    vi.mocked(authApi.login).mockRejectedValueOnce({ response: { status: 429 } })
    await wrapper.get('#login-captcha').setValue('AB12')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(authApi.getCaptcha).toHaveBeenCalledTimes(2)
    expect(wrapper.get<HTMLInputElement>('#login-captcha').element.value).toBe('AB12')
  })
})
