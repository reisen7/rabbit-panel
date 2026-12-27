import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import { useUpdateStore } from '@/features/update/store'
import { updateApi } from '@/features/update/api'
import UpdateBanner from '@/features/update/components/UpdateBanner.vue'
import UpdateDialog from '@/features/update/components/UpdateDialog.vue'
import UpdateSettings from '@/features/update/UpdateSettings.vue'
import { useI18n } from '@/composables/useI18n'
import type { SystemUpdateInfo, UpdateTaskStatus } from '@/features/update/types'

vi.mock('@/features/update/api', () => ({
  updateApi: {
    checkUpdate: vi.fn(), runUpdate: vi.fn(), getUpdateStatus: vi.fn(),
    ignoreVersion: vi.fn(), clearIgnoredVersion: vi.fn(), clearUpdateState: vi.fn(),
  },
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

it('immediately clears the failed task, banner and bell indicator after ignoring the version', async () => {
  const store = useUpdateStore()
  store.info = info({
    latest_version: 'v2.3.11', has_update: false, last_update_status: 'failed',
    last_update_error: 'Previous download failed', last_update_time: '2026-12-21T00:00:00Z',
  })
  store.taskStatus = task('failed')
  const wrapper = mount(UpdateBanner)
  expect(store.shouldShowIndicator).toBe(true)
  const ignore = wrapper.findAll('button').find((button) => button.text() === t('update.ignoreVersion'))!
  expect(ignore.attributes('disabled')).toBeUndefined()
  await ignore.trigger('click')
  await flushPromises()
  expect(updateApi.ignoreVersion).toHaveBeenCalledExactlyOnceWith('v2.3.11')
  expect(updateApi.checkUpdate).not.toHaveBeenCalled()
  expect(store.taskStatus).toBeNull()
  expect(store.info).toMatchObject({
    ignored: true, ignored_version: 'v2.3.11', has_update: false,
    last_update_status: '', last_update_error: '', last_update_time: '',
  })
  expect(wrapper.find('[role="alert"]').exists()).toBe(false)
  expect(store.shouldShowIndicator).toBe(false)
})

it('suppresses stale failed notices returned for a release already ignored on the server', async () => {
  const store = useUpdateStore()
  vi.mocked(updateApi.checkUpdate).mockResolvedValue(info({
    ignored: true, has_update: false, last_update_status: 'failed', message: 'Latest version 2.0.0 is ignored',
  }))
  vi.mocked(updateApi.getUpdateStatus).mockResolvedValue(task('failed'))
  await store.fetchUpdateInfo()
  const wrapper = mount(UpdateBanner)
  expect(store.taskStatus?.status).toBe('failed')
  expect(wrapper.find('[role="alert"]').exists()).toBe(false)
  expect(store.shouldShowIndicator).toBe(false)
})

it.each([
  ['Task download failed', 'Task download failed'],
  ['', 'Saved download failure'],
])('shows the failure reason and clears the failed banner (%s)', async (lastError, reason) => {
  const store = useUpdateStore()
  store.info = info({ last_update_status: 'failed', last_update_error: 'Saved download failure', message: 'Update available' })
  store.taskStatus = { ...task('failed'), last_error: lastError }
  const wrapper = mount(UpdateBanner)
  expect(wrapper.get('[role="alert"]').classes()).toContain('text-destructive')
  expect(wrapper.text()).toContain(t('update.updateFailed'))
  expect(wrapper.text()).toContain(reason)
  expect(wrapper.text()).not.toContain('Update available')
  expect(wrapper.text()).not.toContain(t('update.binaryDescription'))
  await wrapper.findAll('button').find((button) => button.text() === t('update.clearState'))!.trigger('click')
  await flushPromises()
  expect(updateApi.clearUpdateState).toHaveBeenCalledOnce()
  expect(success).toHaveBeenCalledWith(t('update.clearStateSuccess'))
  expect(store.taskStatus).toBeNull()
  expect(wrapper.find('[role="alert"]').exists()).toBe(false)
  expect(store.shouldShowIndicator).toBe(true) // An unignored version is still available.
})

it('dismisses the failed banner and its bell indicator without clearing the task', async () => {
  const store = useUpdateStore()
  store.info = info({ has_update: false })
  store.taskStatus = task('failed')
  const wrapper = mount(UpdateBanner)
  const close = wrapper.findAll('button').find((button) => button.attributes('aria-label') === t('common.close'))!
  await close.trigger('click')
  expect(store.taskStatus?.status).toBe('failed')
  expect(wrapper.find('[role="alert"]').exists()).toBe(false)
  expect(store.shouldShowIndicator).toBe(false)
})

it.each(['running', 'downloaded', 'applying'])('keeps the indicator for an ignored release while the task is %s', (status) => {
  const store = useUpdateStore()
  store.info = info({ ignored: true, has_update: false })
  store.taskStatus = task(status)
  expect(store.shouldShowIndicator).toBe(true)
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
  expect(wrapper.text()).not.toContain(t('update.updateNow'))
  expect(wrapper.text()).not.toContain(t('update.downloadNow'))
  await wrapper.findAll('button').find((b) => b.text() === t('update.clearIgnore'))!.trigger('click')
  await flushPromises()
  expect(updateApi.clearIgnoredVersion).toHaveBeenCalledOnce()
  expect(store.info.ignored).toBe(false)
})

it.each([UpdateDialog, UpdateSettings])('renders a short commit with the full title and truncation classes in %s', (component) => {
  const store = useUpdateStore()
  const commit = '0123456789abcdef0123456789abcdef01234567'
  store.info = info({
    current_commit: commit,
    deploy_mode: 'docker',
    image: 'reisen7/rabbit-panel',
    image_tag: 'latest',
  })
  const wrapper = mount(component, {
    props: { modelValue: true },
    global: { stubs: { ...dialogStubs, UpdateBanner: true } },
  })
  const commitText = wrapper.get(`strong[title="${commit}"]`)
  expect(commitText.text()).toBe(commit.slice(0, 12))
  expect(commitText.classes()).toEqual(expect.arrayContaining(['block', 'truncate']))
  expect(commitText.element.parentElement?.classList.contains('min-w-0')).toBe(true)
  expect(wrapper.text()).not.toContain(commit)

  const imageText = wrapper.get('strong[title="reisen7/rabbit-panel:latest"]')
  expect(imageText.text()).toBe('reisen7/rabbit-panel:latest')
  expect(imageText.classes()).toEqual(expect.arrayContaining(['block', 'truncate']))
  expect(imageText.classes()).not.toContain('break-all')
  expect(imageText.element.parentElement?.classList.contains('min-w-0')).toBe(true)
})

it('trims blank and padded commits cleanly in formatShortCommit', async () => {
  const { formatShortCommit } = await import('@/features/update/display')
  expect(formatShortCommit('')).toBe('-')
  expect(formatShortCommit('   ')).toBe('-')
  expect(formatShortCommit('  dev  ')).toBe('dev')
  expect(formatShortCommit('  0123456789abcdef  ')).toBe('0123456789ab')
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
