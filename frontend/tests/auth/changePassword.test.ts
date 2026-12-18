import { afterEach, describe, expect, it, vi } from 'vitest'
import { createPinia } from 'pinia'
import { defineComponent, nextTick } from 'vue'
import { DOMWrapper, enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { AxiosError, type AxiosAdapter } from 'axios'
import App from '@/App.vue'
import request from '@/utils/request'
import { useAuthStore } from '@/features/auth/store'
import ChangePasswordDialog from '@/features/auth/components/ChangePasswordDialog.vue'

const toast = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }))
const updates = vi.hoisted(() => ({ fetchUpdateInfo: vi.fn(), resetAllState: vi.fn() }))
vi.mock('@/composables/useToast', () => ({ useToast: () => toast, toast }))
vi.mock('@/features/update/store', () => ({ useUpdateStore: () => updates }))
vi.mock('@/router', () => ({ default: {} }))
vi.mock('vue-router', () => ({ useRoute: () => ({ name: 'schedules' }) }))
vi.mock('@/composables/useTheme', () => ({ useTheme: () => ({ initTheme: vi.fn() }) }))
vi.mock('@/composables/useI18n', () => ({ useI18n: () => ({ initLanguage: vi.fn() }) }))
vi.mock('@/components/ui/sonner', () => ({ Sonner: { template: '<div />' } }))
vi.mock('@/components/common/ConfirmDialog.vue', () => ({ default: { template: '<div />' } }))

const defaultAdapter = request.defaults.adapter
enableAutoUnmount(afterEach)
afterEach(() => {
  request.defaults.adapter = defaultAdapter
  vi.clearAllMocks()
})

async function renderDialog(adapter: AxiosAdapter) {
  const submit = vi.fn(adapter)
  request.defaults.adapter = submit
  mount(ChangePasswordDialog, {
    global: { plugins: [createPinia()] },
    props: { modelValue: true, forced: true },
    attachTo: document.body,
  })
  await flushPromises()
  const dialog = new DOMWrapper(document.querySelector('[role="dialog"]')!)
  await dialog.get('#old-password').setValue('OldTest1!')
  await dialog.get('#new-password').setValue('NewTest2!')
  await dialog.get('#confirm-password').setValue('NewTest2!')
  return { dialog, submit }
}

describe('password change', () => {
  it('sends one request for Enter and ignores resubmission while it is pending', async () => {
    let release!: () => void
    const waiting = new Promise<void>(resolve => { release = resolve })
    const { dialog, submit } = await renderDialog(async config => {
      await waiting
      return { config, data: {}, status: 200, statusText: 'OK', headers: {} }
    })
    await dialog.get('form').trigger('submit')
    await dialog.get('#confirm-password').trigger('keyup', { key: 'Enter' })
    await dialog.get('form').trigger('submit')
    release()
    await flushPromises()
    expect(submit).toHaveBeenCalledTimes(1)
    expect(toast.success).toHaveBeenCalledTimes(1)
    expect(dialog.find('[data-slot="dialog-description"]').exists()).toBe(true)
  })

  it('reports one error for one failed request and accepts a retry', async () => {
    const { dialog, submit } = await renderDialog(async config => {
      throw new AxiosError('Bad Request', 'ERR_BAD_REQUEST', config, undefined, {
        config, data: { error: '旧密码错误' }, status: 400, statusText: 'Bad Request', headers: {},
      })
    })
    await dialog.get('form').trigger('submit')
    await flushPromises()
    expect(submit).toHaveBeenCalledTimes(1)
    expect(toast.error).toHaveBeenCalledTimes(1)
    expect(toast.error).toHaveBeenCalledWith('旧密码错误')
    await dialog.get('form').trigger('submit')
    await flushPromises()
    expect(submit).toHaveBeenCalledTimes(2)
  })

  it('shows a fallback error for an empty 400 response and labels password toggles', async () => {
    const { dialog } = await renderDialog(async config => {
      throw new AxiosError('Bad Request', 'ERR_BAD_REQUEST', config, undefined, {
        config, data: '', status: 400, statusText: 'Bad Request', headers: {},
      })
    })
    expect(dialog.find('button[aria-label="显示旧密码"]').exists()).toBe(true)
    expect(dialog.find('button[aria-label="显示新密码"]').exists()).toBe(true)
    expect(dialog.find('button[aria-label="显示确认密码"]').exists()).toBe(true)
    await dialog.get('form').trigger('submit')
    await flushPromises()
    expect(toast.error).toHaveBeenCalledTimes(1)
    expect(toast.error).toHaveBeenCalledWith('密码修改失败')
  })

  it('waits for the mandatory change before mounting protected pages and checking updates', async () => {
    const pinia = createPinia()
    const auth = useAuthStore(pinia)
    auth.$patch({ authenticated: true, authChecked: true, needChangePassword: true })
    const pageMounted = vi.fn()
    const RouterView = defineComponent({ mounted: pageMounted, template: '<div />' })
    mount(App, {
      global: { plugins: [pinia], components: { RouterView }, stubs: { ChangePasswordDialog: true } },
    })
    await nextTick()
    expect(pageMounted).not.toHaveBeenCalled()
    expect(updates.fetchUpdateInfo).not.toHaveBeenCalled()
    auth.needChangePassword = false
    await nextTick()
    expect(pageMounted).toHaveBeenCalledTimes(1)
    expect(updates.fetchUpdateInfo).toHaveBeenCalledTimes(1)
  })
})
