import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { AxiosError, type InternalAxiosRequestConfig } from 'axios'
import { toast } from 'vue-sonner'
import { FilePicker } from '@/components/ui/input'
import { useI18n } from '@/composables/useI18n'
import { cancelAllConfirms, useConfirm } from '@/composables/useConfirm'
import FileExplorer from '@/features/container/components/FileExplorer.vue'
import SshFileExplorer from '@/features/node/components/SshFileExplorer.vue'
import { containerApi } from '@/features/container/api'
import { sshApi } from '@/features/node/sshApi'
import request from '@/utils/request'

vi.mock('@/router', () => ({ default: {} }))
vi.mock('vue-sonner', () => ({ toast: { error: vi.fn(), success: vi.fn() } }))

const { pending, handleResult } = useConfirm()
const { t } = useI18n()
const originalAdapter = request.defaults.adapter
const slot = { template: '<div><slot /></div>' }
const dir = { name: 'etc', path: '/etc', is_dir: true, size: 0, mode: '', mod_time: '' }

enableAutoUnmount(afterEach)
afterEach(() => {
  cancelAllConfirms()
  request.defaults.adapter = originalAdapter
  vi.restoreAllMocks()
  vi.clearAllMocks()
})

function mountContainer() {
  vi.spyOn(containerApi, 'filesList').mockResolvedValue([dir])
  return mount(FileExplorer, {
    props: { visible: true, containerId: 'abc', containerName: 'web', nodeId: 'worker-a', nodeName: 'Worker A' },
    global: {
      stubs: {
        Dialog: slot, DialogContent: slot, DialogDescription: slot, DialogHeader: slot,
        DialogTitle: slot, FileEditor: true, LoadingOverlay: true,
      },
    },
  })
}

function mountSftp() {
  vi.spyOn(sshApi, 'sftpList').mockResolvedValue([dir])
  return mount(SshFileExplorer, {
    props: { active: true, conn: { credential_id: 7 }, sessionLabel: 'user@host.example:22' },
  })
}

describe.each([
  { name: 'container', mountExplorer: mountContainer, label: 'Worker A', url: '/containers/files/upload', conflict: { code: 'file_exists' } },
  { name: 'SFTP', mountExplorer: mountSftp, label: 'user@host.example:22', url: '/ssh/sftp/upload', conflict: { exists: true } },
])('$name file uploads', ({ mountExplorer, label, url, conflict }) => {
  async function selectFile(data: object = conflict) {
    const calls: InternalAxiosRequestConfig[] = []
    request.defaults.adapter = async config => {
      calls.push(config)
      if (calls.length === 1) {
        throw new AxiosError('Conflict', 'ERR_BAD_REQUEST', config, null, {
          config, headers: {}, status: 409, statusText: 'Conflict', data: { ...data, error: 'exists' },
        })
      }
      return { config, headers: {}, status: 200, statusText: 'OK', data: {} }
    }
    const wrapper = mountExplorer()
    await flushPromises()
    await wrapper.get('tbody button').trigger('click')
    await flushPromises()
    await wrapper.findAll('button').find(button => button.text() === t('file.upload'))!.trigger('click')
    wrapper.getComponent(FilePicker).vm.$emit('select', new File(['data'], 'report.txt'))
    await vi.waitFor(() => expect(calls).toHaveLength(1))
    await flushPromises()
    return { wrapper, calls }
  }

  it.each([true, false])('uses the original destination and retries only on confirmation (%s)', async confirmed => {
    const { calls } = await selectFile()
    expect(calls[0]!.url).toBe(url)
    const body = JSON.parse(calls[0]!.data)
    expect(body).toMatchObject({ path: '/etc', content: 'ZGF0YQ==', overwrite: false })
    if (label === 'Worker A') {
      expect(body).toMatchObject({ container_id: 'abc', filename: 'report.txt' })
      expect(calls[0]!.headers.get('X-Target-Node')).toBe('worker-a')
    } else {
      expect(body).toMatchObject({ credential_id: 7, name: 'report.txt' })
    }
    expect(pending.value?.destructive).toBe(true)
    for (const part of [label, '/etc', 'report.txt']) expect(pending.value?.description).toContain(part)
    handleResult(confirmed)
    await flushPromises()
    expect(calls).toHaveLength(confirmed ? 2 : 1)
    if (confirmed) {
      expect(JSON.parse(calls[1]!.data)).toEqual({ ...body, overwrite: true })
      expect(calls[1]!.headers.get('X-Target-Node')).toBe(calls[0]!.headers.get('X-Target-Node'))
    }
    expect(toast.success).toHaveBeenCalledTimes(confirmed ? 1 : 0)
    expect(toast.error).not.toHaveBeenCalled()
  })

  it.each(['switch', 'unmount'])('does not overwrite after a context %s', async action => {
    const { wrapper, calls } = await selectFile()
    expect(pending.value).not.toBeNull()
    if (action === 'unmount') wrapper.unmount()
    else if (label === 'Worker A') await wrapper.setProps({ nodeId: '' })
    else await wrapper.setProps({ conn: { credential_id: 8 } })
    handleResult(true)
    await flushPromises()
    expect(calls).toHaveLength(1)
    expect(toast.success).not.toHaveBeenCalled()
  })

  it('reports other 409 errors without offering an overwrite', async () => {
    const { calls } = await selectFile({ code: 'other_conflict' })
    expect(calls).toHaveLength(1)
    expect(pending.value).toBeNull()
    expect(toast.error).toHaveBeenCalledWith('exists')
  })
})
