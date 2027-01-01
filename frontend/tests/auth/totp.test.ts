import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { AxiosError } from 'axios'
import { DOMWrapper, enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { useAuthStore } from '@/features/auth/store'
import { authApi } from '@/features/auth/api'
import Login from '@/features/auth/Login.vue'
import TwoFactorDialog from '@/features/auth/components/TwoFactorDialog.vue'
import i18n from '@/locales'
import request from '@/utils/request'
import { copyText } from '@/utils/clipboard'

const mocks = vi.hoisted(() => ({
  push: vi.fn(), replace: vi.fn(), error: vi.fn(), success: vi.fn(), warning: vi.fn(),
}))
vi.mock('vue-router', () => ({
  useRoute: () => ({ query: { redirect: '/schedules' } }),
  useRouter: () => ({ push: mocks.push }),
}))
vi.mock('@/router', () => ({
  default: { currentRoute: { value: { name: 'dashboard', fullPath: '/' } }, replace: mocks.replace },
}))
vi.mock('@/composables/useToast', () => ({ toast: mocks, useToast: () => mocks }))
vi.mock('@/features/update/store', () => ({ useUpdateStore: () => ({ resetAllState: vi.fn() }) }))
vi.mock('@/utils/clipboard', () => ({ copyText: vi.fn(async () => true) }))

const defaultAdapter = request.defaults.adapter
const challenge = { totp_required: true, challenge_token: 'short-lived', username: 'operator' }
const session = { username: 'operator', need_change_password: true }
const disabled = { enabled: false, recovery_codes_remaining: 0 }
const enabled = { enabled: true, recovery_codes_remaining: 3 }
const setup = {
  setup_token: 'setup-token', secret: 'JBSWY3DPEHPK3PXP', otpauth_uri: 'otpauth://totp/test',
  qr_code: 'data:image/png;base64,iVBORw0KGgo=',
}
const codes = Array.from({ length: 8 }, (_, index) => 'ABCD-123' + index)
const newCodes = { recovery_codes: codes, recovery_codes_remaining: 8 }
const sent = vi.fn()

function respond(...replies: { data: unknown; status?: number }[]) {
  request.defaults.adapter = async config => {
    sent(config.method, config.url, config.data ? JSON.parse(config.data) : undefined)
    const reply = replies.shift()
    if (!reply) throw new Error('Unexpected request: ' + config.url)
    const response = { config, status: reply.status ?? 200, statusText: '', data: reply.data, headers: {} }
    if (response.status >= 400) throw new AxiosError('Request failed', undefined, config, undefined, response)
    return response
  }
}

enableAutoUnmount(afterEach)
beforeEach(() => {
  setActivePinia(createPinia())
  i18n.global.locale.value = 'en-US'
})
afterEach(() => {
  request.defaults.adapter = defaultAdapter
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  vi.clearAllMocks()
})

async function openChallenge() {
  const pinia = createPinia()
  const wrapper = mount(Login, { global: { plugins: [pinia] }, attachTo: document.body })
  await wrapper.get('#login-password').setValue('password')
  await wrapper.get('form').trigger('submit')
  await flushPromises()
  expect(wrapper.find('#login-password').exists()).toBe(false)
  expect(mocks.push).not.toHaveBeenCalled()
  return { wrapper, store: useAuthStore(pinia) }
}

describe('two-factor login', () => {
  it('defers the entire session until verification and forwards the forced password change', async () => {
    respond({ data: challenge }, { data: session })
    const store = useAuthStore()
    expect(await store.login({ password: 'password' })).toEqual({
      totpRequired: true, challengeToken: 'short-lived', username: 'operator',
    })
    expect(store.isAuthenticated).toBe(false)
    expect(store.authChecked).toBe(false)
    expect(store.username).toBeNull()
    expect(await store.verifyTotpLogin('short-lived', '012345')).toEqual(session)
    expect(store.isAuthenticated).toBe(true)
    expect(store.authChecked).toBe(true)
    expect(store.username).toBe('operator')
    expect(store.needChangePassword).toBe(true)
  })

  it('submits six digits including leading zeroes and redirects only after verification', async () => {
    respond({ data: challenge }, { data: session })
    const { wrapper, store } = await openChallenge()
    const input = wrapper.get('#login-code')
    expect(input.attributes()).toMatchObject({ inputmode: 'numeric', maxlength: '6', autocomplete: 'one-time-code' })
    await input.setValue('01234')
    await wrapper.get('form').trigger('submit')
    expect(sent).toHaveBeenCalledTimes(1)
    await input.setValue('012345')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(sent).toHaveBeenLastCalledWith('post', '/auth/totp/verify-login', {
      challenge_token: 'short-lived', code: '012345',
    })
    expect(store.isAuthenticated).toBe(true)
    expect(mocks.push).toHaveBeenCalledExactlyOnceWith('/schedules')
  })

  it('returns to an empty password after an expired challenge', async () => {
    respond({ data: challenge }, { status: 401, data: { challenge_expired: true } })
    const { wrapper, store } = await openChallenge()
    await wrapper.get('#login-code').setValue('012345')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(wrapper.get<HTMLInputElement>('#login-password').element.value).toBe('')
    expect(wrapper.find('#login-code').exists()).toBe(false)
    expect(mocks.error).toHaveBeenCalledExactlyOnceWith(expect.stringContaining('expired'))
    expect(store.isAuthenticated).toBe(false)
    expect(mocks.push).not.toHaveBeenCalled()
  })

  it('keeps a retryable challenge on 401 and 429, then discards it on Back', async () => {
    respond({ data: challenge }, { status: 401, data: { error: 'Wrong code' } },
      { status: 429, data: { retry_after_seconds: 17 } })
    const { wrapper } = await openChallenge()
    await wrapper.get('#login-code').setValue('123456')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(mocks.error).toHaveBeenCalledExactlyOnceWith('Wrong code')
    await wrapper.get('#login-code').setValue('123457')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(mocks.error).toHaveBeenCalledTimes(2)
    expect(mocks.error).toHaveBeenLastCalledWith(expect.stringContaining('17 seconds'))
    await wrapper.findAll('button').find(btn => btn.text() === 'Back')!.trigger('click')
    expect(wrapper.get<HTMLInputElement>('#login-password').element.value).toBe('')
    expect(wrapper.vm).toMatchObject({ totpChallengeToken: '', code: '' })
    expect(mocks.push).not.toHaveBeenCalled()
  })

  it('switches to recovery mode without retaining a partial code and warns about remaining codes', async () => {
    respond({ data: challenge }, { data: { ...session, recovery_code_used: true, recovery_codes_remaining: 0 } })
    const { wrapper } = await openChallenge()
    await wrapper.get('#login-code').setValue('012')
    await wrapper.findAll('button').find(btn => btn.text() === 'Use a recovery code')!.trigger('click')
    const input = wrapper.get<HTMLInputElement>('#login-code')
    expect(input.element.value).toBe('')
    expect(input.attributes('placeholder')).toBe('XXXX-XXXX')
    await input.setValue('ABCD-1234')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(sent).toHaveBeenLastCalledWith('post', '/auth/totp/verify-login', {
      challenge_token: 'short-lived', code: 'ABCD-1234',
    })
    expect(mocks.warning).toHaveBeenCalledExactlyOnceWith(expect.stringContaining('remaining: 0'))
    expect(mocks.push).toHaveBeenCalledExactlyOnceWith('/schedules')
  })

  it('excludes only the login challenge from TOTP 401 session expiration', async () => {
    const store = useAuthStore()
    store.$patch({ authenticated: true, username: 'operator', authChecked: true })
    const clear = vi.spyOn(store, 'clearSession')
    respond({ status: 401, data: {} }, { status: 401, data: {} })
    await expect(authApi.verifyTotpLogin({ challenge_token: 'token', code: '111111' })).rejects.toBeInstanceOf(AxiosError)
    expect(clear).not.toHaveBeenCalled()
    expect(store.isAuthenticated).toBe(true)
    expect(mocks.replace).not.toHaveBeenCalled()
    expect(mocks.error).not.toHaveBeenCalled()
    await expect(authApi.getTotpStatus()).rejects.toBeInstanceOf(AxiosError)
    expect(clear).toHaveBeenCalledOnce()
    expect(mocks.replace).toHaveBeenCalledOnce()
  })
})

function dialog() {
  return new DOMWrapper(document.querySelector<HTMLElement>('[role="dialog"]')!)
}

async function openDialog() {
  const wrapper = mount(TwoFactorDialog, {
    props: { modelValue: true },
    attachTo: document.body,
  })
  await flushPromises()
  return wrapper
}

async function click(label: string) {
  const button = dialog().findAll('button').find(btn => btn.text() === label)
  expect(button, label).toBeDefined()
  await button!.trigger('click')
  await flushPromises()
}

async function confirmAction(code: string) {
  await dialog().get('#totp-password').setValue('password')
  await dialog().get('#totp-code').setValue(code)
  await dialog().get('form').trigger('submit')
  await flushPromises()
}

const cleared = { password: '', code: '', setupData: null, recoveryCodes: [] }

describe('two-factor settings', () => {
  it('sets up the QR and secret, enables 2FA, shows eight codes once and clears them on Done', async () => {
    respond({ data: disabled }, { data: setup }, { data: { ...newCodes, enabled: true } })
    const wrapper = await openDialog()
    expect(sent).toHaveBeenCalledExactlyOnceWith('get', '/auth/totp/status', undefined)
    await click('Start Setup')
    expect(sent).toHaveBeenLastCalledWith('post', '/auth/totp/setup', undefined)
    expect(dialog().get('img').attributes('src')).toBe(setup.qr_code)
    expect(dialog().get('code').text()).toBe(setup.secret)
    await dialog().get('button[aria-label="Copy setup key"]').trigger('click')
    expect(copyText).toHaveBeenCalledWith(setup.secret)
    await confirmAction('012345')
    expect(sent).toHaveBeenLastCalledWith('post', '/auth/totp/enable', {
      setup_token: setup.setup_token, password: 'password', code: '012345',
    })
    expect(dialog().findAll('code').map(item => item.text())).toEqual(codes)
    expect(dialog().text()).toContain('shown only once')
    expect(wrapper.vm).toMatchObject({ ...cleared, recoveryCodes: codes })
    await click('Copy All')
    expect(copyText).toHaveBeenLastCalledWith(codes.join('\n'))
    await click('Done')
    expect(wrapper.emitted('update:modelValue')).toEqual([[false]])
    expect(wrapper.vm).toMatchObject(cleared)
  })

  it('downloads the recovery codes as a plain text file and releases its temporary URL', async () => {
    const create = vi.fn((_file: Blob | MediaSource) => 'blob:codes')
    const revoke = vi.fn()
    vi.stubGlobal('URL', class extends URL {
      static createObjectURL = create
      static revokeObjectURL = revoke
    })
    const download = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    respond({ data: enabled }, { data: newCodes })
    await openDialog()
    await click('Regenerate Recovery Codes')
    await confirmAction('012345')
    await click('Download .txt')
    expect(download.mock.instances[0]).toMatchObject({ download: 'rabbit-panel-recovery-codes.txt', href: 'blob:codes' })
    const file = create.mock.calls[0]![0]
    const reader = new FileReader()
    const contents = new Promise(resolve => { reader.onload = () => resolve(reader.result) })
    reader.readAsText(file as Blob)
    expect(await contents).toBe(codes.join('\n') + '\n')
    await vi.waitFor(() => expect(revoke).toHaveBeenCalledWith('blob:codes'))
  })

  it('retries a failed status request without offering setup prematurely', async () => {
    respond({ status: 503, data: {} }, { data: enabled })
    await openDialog()
    expect(dialog().find('[role="alert"]').exists()).toBe(true)
    expect(dialog().text()).not.toContain('Start Setup')
    await click('Retry')
    expect(dialog().text()).toContain('Recovery codes remaining: 3')
  })

  it('blocks non-PNG URLs and clears unfinished setup when the parent closes the dialog', async () => {
    respond({ data: disabled }, { data: { ...setup, qr_code: 'data:image/svg+xml;base64,AAAA' } })
    const wrapper = await openDialog()
    await click('Start Setup')
    expect(dialog().find('img').exists()).toBe(false)
    expect(dialog().get('code').text()).toBe(setup.secret)
    await dialog().get('#totp-password').setValue('password')
    await dialog().get('#totp-code').setValue('123456')
    await wrapper.setProps({ modelValue: false })
    expect(wrapper.vm).toMatchObject(cleared)
  })

  it('regenerates codes using an authenticator code and ignores duplicate submissions', async () => {
    respond({ data: enabled }, { data: newCodes })
    await openDialog()
    expect(dialog().text()).toContain('Recovery codes remaining: 3')
    await click('Regenerate Recovery Codes')
    await confirmAction('INVALID')
    expect(sent).toHaveBeenCalledTimes(1)
    await dialog().get('#totp-code').setValue('123456')
    const form = dialog().get('form')
    await Promise.all([form.trigger('submit'), form.trigger('submit')])
    await flushPromises()
    expect(sent).toHaveBeenCalledTimes(2)
    expect(sent).toHaveBeenLastCalledWith('post', '/auth/totp/recovery-codes', {
      password: 'password', code: '123456',
    })
    expect(dialog().findAll('code').map(item => item.text())).toEqual(codes)
  })

  it.each(['012345', 'ABCD-1234'])('disables 2FA with %s and clears credentials', async code => {
    respond({ data: enabled }, { data: disabled })
    const wrapper = await openDialog()
    await click('Disable Two-Factor Auth')
    await confirmAction(code)
    expect(sent).toHaveBeenLastCalledWith('post', '/auth/totp/disable', { password: 'password', code })
    expect(dialog().text()).toContain('Start Setup')
    expect(wrapper.vm).toMatchObject(cleared)
  })

  it('discards a late status response from an earlier opening', async () => {
    let release!: (value: typeof disabled) => void
    const late = new Promise<typeof disabled>(resolve => { release = resolve })
    vi.spyOn(authApi, 'getTotpStatus').mockReturnValueOnce(late).mockResolvedValueOnce(enabled)
    const wrapper = await openDialog()
    await wrapper.setProps({ modelValue: false })
    await wrapper.setProps({ modelValue: true })
    await flushPromises()
    release(disabled)
    await flushPromises()
    expect(dialog().text()).toContain('Recovery codes remaining: 3')
    expect(dialog().text()).not.toContain('Start Setup')
  })

  it('clears credentials on unmount and discards late recovery codes', async () => {
    let release!: (value: typeof newCodes) => void
    const late = new Promise<typeof newCodes>(resolve => { release = resolve })
    respond({ data: enabled })
    vi.spyOn(authApi, 'regenerateRecoveryCodes').mockReturnValueOnce(late)
    const wrapper = await openDialog()
    await click('Regenerate Recovery Codes')
    await confirmAction('654321')
    const state = wrapper.vm
    expect(state).toMatchObject({ password: 'password', code: '654321' })
    wrapper.unmount()
    expect(state).toMatchObject(cleared)
    release(newCodes)
    await flushPromises()
    expect(state).toMatchObject(cleared)
  })
})
