import { afterEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { AxiosError } from 'axios'
import { useNodesStore } from '@/features/node/store'
import request from '@/utils/request'
import { cancelAllConfirms, useConfirm } from '@/composables/useConfirm'
import { useAuthStore } from '@/features/auth/store'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'

const mocks = vi.hoisted(() => ({ replace: vi.fn(), error: vi.fn() }))
vi.mock('@/router', () => ({
  default: { currentRoute: { value: { name: 'nodes', fullPath: '/nodes' } }, replace: mocks.replace },
}))
vi.mock('@/composables/useToast', () => ({ toast: { error: mocks.error } }))

const { confirm, pending, handleResult } = useConfirm()
const defaultAdapter = request.defaults.adapter
afterEach(() => {
  cancelAllConfirms()
  request.defaults.adapter = defaultAdapter
  vi.clearAllMocks()
})

function signedInWithExpiredCookie() {
  setActivePinia(createPinia())
  const auth = useAuthStore()
  auth.authenticated = true
  request.defaults.adapter = async config => {
    const response = { config, status: 401, statusText: 'Unauthorized', data: {}, headers: {} }
    throw new AxiosError('Unauthorized', undefined, config, undefined, response)
  }
  return auth
}

describe('confirmation queue', () => {
  it('keeps the first dialog intact and delivers results in FIFO order', async () => {
    const first = confirm({ title: 'First', destructive: true })
    const second = useConfirm().confirm({ title: 'Second' })
    expect(pending.value).toMatchObject({ title: 'First', destructive: true })
    handleResult(true)
    expect(await first).toBe(true)
    expect(pending.value?.title).toBe('Second')
    handleResult(false)
    expect(await second).toBe(false)
    expect(pending.value).toBeNull()
  })

  it.each(['cancel', 'logout'])('settles all callers on %s and accepts new requests', async action => {
    setActivePinia(createPinia())
    const results = [confirm({}), confirm({}), confirm({})]
    if (action === 'logout') useAuthStore().clearSession()
    else cancelAllConfirms()
    expect(pending.value).toBeNull()
    expect(await Promise.all(results)).toEqual([false, false, false])
    const next = confirm({})
    handleResult(true)
    expect(await next).toBe(true)
  })

  it('clears the session and cancels active and queued confirmations on a silent node poll 401', async () => {
    const auth = signedInWithExpiredCookie()
    const results = [confirm({ title: 'Active' }), confirm({}), confirm({})]
    await useNodesStore().fetchNodes()
    expect(auth.authenticated).toBe(false)
    expect(pending.value).toBeNull()
    expect(await Promise.all(results)).toEqual([false, false, false])
    expect(mocks.replace).toHaveBeenCalledExactlyOnceWith({ name: 'login', query: { redirect: '/nodes' } })
    expect(mocks.error).toHaveBeenCalledOnce()
  })

  it.each(['/auth/login', '/auth/status/?test=1', '/auth/captcha', '/auth/logout'])(
    'leaves 401 handling to %s without draining confirmations or redirecting',
    async url => {
      const auth = signedInWithExpiredCookie()
      const result = confirm({ title: 'Active' })
      await expect(request.post(url, undefined, { suppressErrorMessage: true }))
        .rejects.toMatchObject({ response: { status: 401 } })
      expect(auth.authenticated).toBe(true)
      expect(mocks.replace).not.toHaveBeenCalled()
      expect(mocks.error).not.toHaveBeenCalled()
      handleResult(true)
      expect(await result).toBe(true)
    },
  )

  it('ignores the action’s duplicate close event, handles escape and drains on unmount', async () => {
    const wrapper = mount(ConfirmDialog, { attachTo: document.body })
    const results = ['First', 'Second', 'Third', 'Fourth'].map(title => confirm({ title, description: title }))
    try {
      await flushPromises()
      document.querySelector<HTMLElement>('[data-slot="alert-dialog-action"]')!.click()
      await flushPromises()
      expect(pending.value?.title).toBe('Second')
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
      await nextTick()
      expect(pending.value?.title).toBe('Third')
    } finally {
      wrapper.unmount()
    }
    expect(await Promise.all(results)).toEqual([true, false, false, false])
    expect(pending.value).toBeNull()
  })
})
