import { afterEach, describe, expect, it, vi } from 'vitest'
import { createPinia } from 'pinia'
import { DOMWrapper, enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { useI18n } from '@/composables/useI18n'
import { useNodesStore } from '@/features/node/store'
import { setTargetNodeId } from '@/features/node/targetNode'
import { volumeApi } from '@/features/volume/api'
import { useVolumeStore } from '@/features/volume/store'
import Volumes from '@/features/volume/Volumes.vue'
import request from '@/utils/request'

const toast = vi.hoisted(() => ({ success: vi.fn(), info: vi.fn(), error: vi.fn() }))
vi.mock('@/composables/useToast', () => ({ useToast: () => toast, toast }))
vi.mock('@/router', () => ({ default: {} }))

const originalAdapter = request.defaults.adapter
const rows = [
  { name: 'db', driver: 'local', containers: null, pruneKind: 'named' },
  { name: 'anon1', driver: 'local', containers: null, pruneKind: 'anonymous' },
  { name: 'anon2', driver: 'local', containers: null, pruneKind: 'anonymous' },
  { name: 'custom', driver: 'local', containers: null, pruneKind: '' },
]
const emptyReport = { volumesDeleted: [], spaceReclaimed: 0 }

enableAutoUnmount(afterEach)
afterEach(() => {
  request.defaults.adapter = originalAdapter
  setTargetNodeId('')
  vi.clearAllMocks()
})

async function render(list = rows, result: Promise<{ volumesDeleted: string[]; spaceReclaimed: number }> = Promise.resolve(emptyReport)) {
  useI18n().setLanguage('zh-CN')
  const post = vi.fn()
  const get = vi.fn()
  request.defaults.adapter = async config => {
    let data
    if (config.method === 'post') {
      post(config.url, JSON.parse(config.data), config.headers.get('X-Target-Node'))
      data = await result
    } else {
      get()
      data = list
    }
    return { config, data, status: 200, statusText: 'OK', headers: {} }
  }
  const pinia = createPinia()
  const wrapper = mount(Volumes, {
    attachTo: document.body,
    global: {
      plugins: [pinia],
      stubs: { CreateVolumeDialog: true, DataPagination: true, Tooltip: true },
    },
  })
  await flushPromises()
  const store = useVolumeStore(pinia)
  const nodes = useNodesStore(pinia)
  const open = async () => {
    await wrapper.findAll('button').find(b => b.text().includes('清理未使用'))!.trigger('click')
    await flushPromises()
    return new DOMWrapper(document.querySelector('[role="dialog"]')!)
  }
  return { wrapper, nodes, store, open, post, get }
}

describe('volume pruning', () => {
  it('defaults to anonymous across pages and reports actual Docker results only once', async () => {
    let finish!: () => void
    const report = new Promise<{volumesDeleted: string[]; spaceReclaimed: number}>(resolve => {
      finish = () => resolve({ volumesDeleted: ['anon1'], spaceReclaimed: 2048 })
    })
    const { open, store, post, get } = await render(rows, report)
    store.setSearch('db')
    const dialog = await open()
    expect(dialog.text()).toContain('预计清理 2 个存储卷')
    expect(dialog.get('[role="checkbox"]').attributes('aria-checked')).toBe('false')
    expect(post).not.toHaveBeenCalled()
    const button = dialog.findAll('button').find(b => b.text() === '确认清理')!
    await button.trigger('click')
    await button.trigger('click')
    await flushPromises()
    expect(post).toHaveBeenCalledExactlyOnceWith('/volumes/prune', { includeNamed: false }, '')
    expect(store.pruning).toBe(true)
    finish()
    await flushPromises()
    expect(toast.success).toHaveBeenCalledExactlyOnceWith('已清理 1 个存储卷，释放 2 KB')
    expect(get).toHaveBeenCalledTimes(3)
    expect(store.pruning).toBe(false)
  })

  it('requires explicit opt-in for named volumes and distinguishes a zero result', async () => {
    const { open, post } = await render(rows.slice(0, 1))
    const dialog = await open()
    const button = dialog.findAll('button').find(b => b.text() === '确认清理')!
    expect(button.attributes('disabled')).toBeDefined()
    await dialog.get('[role="checkbox"]').trigger('click')
    await flushPromises()
    expect(dialog.text()).toContain('预计清理 1 个存储卷')
    expect(dialog.get('li').text()).toBe('db')
    await button.trigger('click')
    await flushPromises()
    expect(post).toHaveBeenCalledExactlyOnceWith('/volumes/prune', { includeNamed: true }, '')
    expect(toast.info).toHaveBeenCalledOnce()
    expect(toast.success).not.toHaveBeenCalled()
  })

  it('clears opt-in on reopen and discards a confirmation when the node changes', async () => {
    const { open, nodes, post } = await render()
    const first = await open()
    await first.get('[role="checkbox"]').trigger('click')
    await first.findAll('button').find(b => b.text() === '取消')!.trigger('click')
    const second = await open()
    expect(second.get('[role="checkbox"]').attributes('aria-checked')).toBe('false')
    nodes.currentNodeId = 'worker'
    await flushPromises()
    expect(document.querySelector('[role="dialog"]')).toBeNull()
    expect(post).not.toHaveBeenCalled()
  })

  it('keeps the confirmed node when the request interceptor runs later', async () => {
    setTargetNodeId('workerA')
    const { post } = await render()
    const pending = volumeApi.prune({ includeNamed: false })
    setTargetNodeId('workerB')
    await pending
    expect(post).toHaveBeenCalledExactlyOnceWith('/volumes/prune', { includeNamed: false }, 'workerA')
  })

  it('does not enable pruning when the node has no eligible volumes', async () => {
    const { wrapper } = await render(rows.slice(-1))
    const button = wrapper.findAll('button').find(b => b.text().includes('清理未使用'))!
    expect(button.attributes('disabled')).toBeDefined()
  })
})
