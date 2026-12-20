import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import { useUpdateStore } from '@/features/update/store'
import { updateApi } from '@/features/update/api'
import UpdateDialog from '@/features/update/components/UpdateDialog.vue'
import UpdateSettings from '@/features/update/UpdateSettings.vue'
import { useI18n } from '@/composables/useI18n'
import type { SystemUpdateInfo, UpdateTaskStatus } from '@/features/update/types'

vi.mock('@/features/update/api', () => ({
  updateApi: { runUpdate: vi.fn(), getUpdateStatus: vi.fn(), ignoreVersion: vi.fn(), clearIgnoredVersion: vi.fn() },
}))
const success = vi.hoisted(() => vi.fn())
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ success }) }))

const { t } = useI18n()
const task = (status: string, stage = status): UpdateTaskStatus => ({
  status, stage, progress: 0, progress_known: false, last_update_time: '', last_error: '', log_lines: [],
})
const info = (overrides: Partial<SystemUpdateInfo> = {}): SystemUpdateInfo => ({
  current_version: '1.0.0', latest_version: '2.0.0', has_update: true, can_update: true, deploy_mode: 'binary',
  current_commit: '', current_build_time: '', image: '', image_tag: '', ignored_version: '', ignored: false,
  release_url: '', release_notes: '', message: '', last_check_time: '', last_update_time: '',
  last_update_status: '', last_update_error: '', ...overrides,
})
const slotStub = { template: '<div><slot /></div>' }
const dialogStubs = {
  Dialog: { props: ['open'], template: '<div v-if="open"><slot /></div>' },
  DialogContent: slotStub, DialogFooter: slotStub, DialogHeader: slotStub, DialogTitle: slotStub,
}
enableAutoUnmount(afterEach)
beforeEach(() => {
  vi.clearAllMocks()
  setActivePinia(createPinia())
})
afterEach(() => useUpdateStore().resetAllState())

it('guards reminder actions and only reports a new dismissal or an actual ignore', async () => {
  const store = useUpdateStore()
  expect(store.remindLater()).toBe(false)
  await expect(store.ignoreVersion()).resolves.toBe(false)
  expect(updateApi.ignoreVersion).not.toHaveBeenCalled()
  store.info = info()
  expect(store.remindLater()).toBe(true)
  expect(store.remindLater()).toBe(false)
  expect(store.shouldShowBanner).toBe(false)
  await expect(store.ignoreVersion()).resolves.toBe(true)
  expect(updateApi.ignoreVersion).toHaveBeenCalledWith('2.0.0')
  expect(store.info.ignored).toBe(true)
  await expect(store.ignoreVersion()).resolves.toBe(false)
})

it('disables unavailable updates and opens progress immediately when starting an update', async () => {
  const store = useUpdateStore()
  store.info = info({ has_update: false })
  const wrapper = mount(UpdateSettings, { global: { stubs: { UpdateBanner: true } } })
  const button = (key: string) => wrapper.findAll('button').find((b) => b.text() === t(key))!
  expect(button('update.updateNow').attributes('disabled')).toBeDefined()
  expect(button('update.ignoreVersion').attributes('disabled')).toBeDefined()
  expect(button('update.remindLater').attributes('disabled')).toBeDefined()
  store.info = info()
  await nextTick()
  await button('update.remindLater').trigger('click')
  expect(success).toHaveBeenCalledWith(t('update.remindLaterSuccess'))
  vi.mocked(updateApi.runUpdate).mockResolvedValue({ message: 'update started' })
  vi.mocked(updateApi.getUpdateStatus).mockResolvedValue(task('running', 'verifying'))
  await button('update.updateNow').trigger('click')
  expect(store.dialogOpen).toBe(true)
  await flushPromises()
  expect(button('update.updateNow').attributes('disabled')).toBeDefined()
  store.dialogOpen = false
  await button('update.viewProgress').trigger('click')
  expect(store.dialogOpen).toBe(true)
})

it.each([
  ['running', 'recreating'],
  ['running', 'verifying'],
  ['downloaded', 'downloaded'],
  ['applying', 'applying'],
])('restores a minimized %s / %s dialog', async (status, stage) => {
  const store = useUpdateStore()
  store.info = info({ deploy_mode: stage === 'recreating' ? 'docker' : 'binary' })
  store.taskStatus = task(status, stage)
  const wrapper = mount(UpdateDialog, { props: { modelValue: true }, global: { stubs: dialogStubs } })
  await wrapper.findAll('button').find((b) => b.text() === t('update.minimize'))!.trigger('click')
  expect(wrapper.emitted('update:modelValue')).toEqual([[false]])
  await wrapper.setProps({ modelValue: false })
  const restore = wrapper.get('button')
  expect(restore.text()).toContain(stage)
  expect(restore.text()).toContain(status)
  await restore.trigger('click')
  expect(wrapper.emitted('update:modelValue')).toEqual([[false], [true]])
  expect(store.minimized).toBe(false)
})

it.each([UpdateDialog, UpdateSettings])('restores reminders without an update task in %s', async (component) => {
  const store = useUpdateStore()
  store.info = info({ has_update: false, ignored: true, deploy_mode: 'docker' })
  const wrapper = mount(component, { props: { modelValue: true }, global: { stubs: { ...dialogStubs, UpdateBanner: true } } })
  expect(wrapper.text()).not.toContain(t('update.minimize'))
  expect(wrapper.text()).not.toContain(t('update.applyNow'))
  expect(wrapper.text()).toContain(t('update.updateNow'))
  await wrapper.findAll('button').find((b) => b.text() === t('update.clearIgnore'))!.trigger('click')
  await flushPromises()
  expect(updateApi.clearIgnoredVersion).toHaveBeenCalledOnce()
  expect(store.info.ignored).toBe(false)
})

it('keeps a successful task visible while the update dialog is open', async () => {
  vi.useFakeTimers()
  try {
    const store = useUpdateStore()
    store.dialogOpen = true
    vi.mocked(updateApi.getUpdateStatus).mockResolvedValue(task('success', 'completed'))
    await store.fetchTaskStatus({ refreshInfoOnFinish: false })
    await vi.advanceTimersByTimeAsync(4000)
    expect(store.taskStatus?.status).toBe('success')
    store.dialogOpen = false
    await nextTick()
    await vi.advanceTimersByTimeAsync(4000)
    expect(store.taskStatus).toBeNull()
  } finally {
    vi.useRealTimers()
  }
})
