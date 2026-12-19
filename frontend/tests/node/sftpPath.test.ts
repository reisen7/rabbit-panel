import { afterEach, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import SshFileExplorer from '@/features/node/components/SshFileExplorer.vue'
import { sshApi } from '@/features/node/sshApi'
import { copyText } from '@/utils/clipboard'
import { toast } from 'vue-sonner'
import { useI18n } from '@/composables/useI18n'
import type { FileInfo } from '@/types'

vi.mock('@/features/node/sshApi', () => ({ sshApi: { sftpList: vi.fn() } }))
vi.mock('vue-sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))
vi.mock('@/utils/clipboard', () => ({ copyText: vi.fn() }))

const { t } = useI18n()
const conn = { credential_id: 7 }
const etc: FileInfo = { name: 'etc', path: '/etc', is_dir: true, size: 0, mode: '', mod_time: '' }
const list = vi.mocked(sshApi.sftpList)

enableAutoUnmount(afterEach)
afterEach(() => vi.resetAllMocks())

async function openExplorer() {
  list.mockResolvedValueOnce([etc]).mockResolvedValue([])
  const wrapper = mount(SshFileExplorer, { props: { conn, active: true } })
  await flushPromises()
  const input = wrapper.get<HTMLInputElement>('input[type="text"]')
  const action = (key: string) => wrapper.get('button[aria-label="' + t('file.' + key) + '"]')
  return { wrapper, input, action }
}

it('edits and copies the address without navigating until Enter, and cancels edits with Escape', async () => {
  const { input, action } = await openExplorer()
  expect(input.element.value).toBe('/')
  expect(input.element.readOnly).toBe(false)
  await input.setValue('/etc//服务 A/')
  vi.mocked(copyText).mockResolvedValue(true)
  await action('copyPath').trigger('click')
  expect(copyText).toHaveBeenCalledWith('/etc//服务 A/')
  expect(list).toHaveBeenCalledTimes(1)
  await input.trigger('keydown', { key: 'Enter' })
  await flushPromises()
  expect(list).toHaveBeenLastCalledWith(conn, '/etc/服务 A')
  expect(input.element.value).toBe('/etc/服务 A')
  await input.setValue('/draft')
  await input.trigger('keydown', { key: 'Escape' })
  expect(input.element.value).toBe('/etc/服务 A')
  expect(list).toHaveBeenCalledTimes(2)
})

it.each([
  { key: 'Enter', isComposing: true },
  { key: 'Escape', isComposing: true },
  { key: 'Enter', keyCode: 229 },
  { key: 'Escape', keyCode: 229 },
])('leaves composition keys to the input method: %o', async options => {
  const { input } = await openExplorer()
  await input.setValue('/etc/服务')
  const event = new KeyboardEvent('keydown', { ...options, bubbles: true, cancelable: true })
  input.element.dispatchEvent(event)
  await flushPromises()
  expect(input.element.value).toBe('/etc/服务')
  expect(list).toHaveBeenCalledTimes(1)
  expect(event.defaultPrevented).toBe(false)
})

it('reports a failed copy without changing the draft or opening it', async () => {
  const { input, action } = await openExplorer()
  await input.setValue('/tmp/草稿')
  vi.mocked(copyText).mockResolvedValueOnce(false)
  await action('copyPath').trigger('click')
  await flushPromises()
  expect(toast.error).toHaveBeenCalledWith(t('file.pathCopyFailed'))
  expect(input.element.value).toBe('/tmp/草稿')
  expect(list).toHaveBeenCalledTimes(1)
})

it('keeps folder clicks, relative paths, parent and breadcrumb navigation in sync', async () => {
  const { wrapper, input, action } = await openExplorer()
  await wrapper.get('tbody button').trigger('click')
  await flushPromises()
  expect(input.element.value).toBe('/etc')
  await input.setValue('../var/./log/app')
  await action('goToPath').trigger('click')
  await flushPromises()
  expect(input.element.value).toBe('/var/log/app')
  expect(action('parentDir').text()).toBe(t('file.parentDirShort'))
  await input.setValue('/unsaved')
  await action('parentDir').trigger('click')
  await flushPromises()
  expect(input.element.value).toBe('/var/log')
  await wrapper.get('nav button').trigger('click')
  await flushPromises()
  expect(input.element.value).toBe('/')
  expect(action('parentDir').attributes('disabled')).toBeDefined()
  await input.setValue(' /etc/服务 A')
  await input.trigger('keydown', { key: 'Enter' })
  await flushPromises()
  expect(list).toHaveBeenLastCalledWith(conn, '/etc/服务 A')
  expect(input.element.value).toBe('/etc/服务 A')
  await input.setValue('   ')
  await input.trigger('keydown', { key: 'Enter' })
  expect(list).toHaveBeenCalledTimes(6)
})

it('keeps the last accessible directory and its files when navigation fails', async () => {
  const { wrapper, input } = await openExplorer()
  list.mockRejectedValueOnce(new Error('permission denied'))
  await input.setValue('/restricted')
  await input.trigger('keydown', { key: 'Enter' })
  await flushPromises()
  expect(input.element.value).toBe('/')
  expect(wrapper.get('tbody').text()).toContain('etc')
  await wrapper.get('button[aria-label="' + t('common.refresh') + '"]').trigger('click')
  expect(list).toHaveBeenLastCalledWith(conn, '/')
})

it('discards a slow directory response from a previous SSH connection', async () => {
  const { wrapper, input } = await openExplorer()
  let finish!: (value: FileInfo[]) => void
  list.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
  await input.setValue('/old')
  await input.trigger('keydown', { key: 'Enter' })
  await wrapper.setProps({ conn: { credential_id: 8 } })
  await flushPromises()
  finish([etc])
  await flushPromises()
  expect(list).toHaveBeenLastCalledWith({ credential_id: 8 }, '/')
  expect(input.element.value).toBe('/')
  expect(wrapper.get('tbody').text()).not.toContain('etc')
})

it('opens a directory with a trailing space without altering its path', async () => {
  const { input } = await openExplorer()
  await input.setValue('/tmp/report ')
  await input.trigger('keydown', { key: 'Enter' })
  await flushPromises()
  expect(list).toHaveBeenLastCalledWith(conn, '/tmp/report ')
  expect(input.element.value).toBe('/tmp/report ')
})
