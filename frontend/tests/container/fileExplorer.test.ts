import { afterEach, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import FileExplorer from '@/features/container/components/FileExplorer.vue'
import { containerApi } from '@/features/container/api'
import type { FileInfo } from '@/types'

vi.mock('vue-sonner', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
    warning: vi.fn(),
    info: vi.fn(),
    loading: vi.fn(),
    dismiss: vi.fn(),
  },
}))

const passthrough = { template: '<div><slot /></div>' }

enableAutoUnmount(afterEach)
afterEach(() => {
  vi.restoreAllMocks()
})

const broken: FileInfo = {
  name: 'broken',
  path: '/broken',
  is_dir: true,
  size: 0,
  mode: 'drwxr-xr-x',
  mod_time: '',
}
const rootFile: FileInfo = {
  name: 'root.txt',
  path: '/root.txt',
  is_dir: false,
  size: 12,
  mode: '-rw-r--r--',
  mod_time: '',
}

function mountExplorer() {
  return mount(FileExplorer, {
    props: { visible: true, containerId: 'abc123', containerName: 'web' },
    global: {
      stubs: {
        Dialog: passthrough,
        DialogContent: passthrough,
        DialogDescription: passthrough,
        DialogFooter: passthrough,
        DialogHeader: passthrough,
        DialogTitle: passthrough,
        FileEditor: true,
        LoadingOverlay: true,
      },
    },
  })
}

it('keeps the last successful directory and listing when navigation fails', async () => {
  const list = vi.spyOn(containerApi, 'filesList')
    .mockResolvedValueOnce([broken, rootFile])
    .mockRejectedValueOnce(new Error('permission denied'))

  const wrapper = mountExplorer()
  await flushPromises()

  expect(list).toHaveBeenCalledWith('abc123', '/', '')
  expect(wrapper.findAll('nav button').map((button) => button.text())).toEqual(['/'])
  expect(wrapper.get('tbody').text()).toContain('broken')
  expect(wrapper.get('tbody').text()).toContain('root.txt')

  await wrapper.get('tbody button').trigger('click')
  await flushPromises()

  expect(list).toHaveBeenCalledWith('abc123', '/broken', '')
  expect(wrapper.findAll('nav button').map((button) => button.text())).toEqual(['/'])
  expect(wrapper.get('tbody').text()).toContain('broken')
  expect(wrapper.get('tbody').text()).toContain('root.txt')
})
