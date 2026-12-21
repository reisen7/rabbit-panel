import { afterEach, expect, it, vi } from 'vitest'
import { createPinia } from 'pinia'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import Containers from '@/features/container/Containers.vue'
import MainLayout from '@/layouts/MainLayout.vue'
import { containerApi } from '@/features/container/api'
import { useContainerStore } from '@/features/container/store'
import { nodesApi } from '@/features/node/api'
import { useNodesStore } from '@/features/node/store'
import { setTargetNodeId } from '@/features/node/targetNode'
import { networkApi } from '@/features/network/api'
import { volumeApi } from '@/features/volume/api'
import { composeApi } from '@/features/compose/api'
import { registryApi } from '@/features/registry/api'
import type { ContainerInfo, ContainerStats } from '@/features/container/types'
import type { NodeInfo } from '@/features/node/types'

vi.mock('@xterm/xterm', () => ({ Terminal: vi.fn() }))
vi.mock('@/router', () => ({ default: {} }))
vi.mock('@/composables/useTheme', () => ({ useTheme: () => ({ theme: { value: 'light' } }) }))
vi.mock('vue-router', () => ({ useRoute: () => ({ path: '/containers', query: {} }), useRouter: () => ({}) }))

const row = (id: string, state: ContainerInfo['state'] = 'running'): ContainerInfo => ({
  id, name: id, image: 'nginx', state, status: '', ports: '', memory: '', created: '',
})
const sample = { cpu_percent: 17, memory_usage: 1024 } as ContainerStats

enableAutoUnmount(afterEach)
afterEach(() => {
  vi.restoreAllMocks()
  setTargetNodeId('')
  localStorage.clear()
})

it('queries only running rows on the visible page and cancels on page change and unmount', async () => {
  const pinia = createPinia()
  const store = useContainerStore(pinia)
  store.setPageSize(2)
  vi.spyOn(containerApi, 'list').mockResolvedValue([row('a'), row('b', 'exited'), row('c')])
  const stats = vi.spyOn(containerApi, 'getStats').mockImplementation(() => new Promise(() => {}))
  const page = mount(Containers, { shallow: true, global: { plugins: [pinia] } })
  await flushPromises()
  expect(stats.mock.calls.map(([id]) => id)).toEqual(['a'])
  const first = stats.mock.calls[0]![1]
  expect(first.headers).toEqual({ 'X-Target-Node': '' })

  store.setPage(2)
  expect(first.signal?.aborted).toBe(true)
  await flushPromises()
  expect(stats.mock.calls.map(([id]) => id)).toEqual(['a', 'c'])
  const second = stats.mock.calls[1]![1]
  page.unmount()
  expect(second.signal?.aborted).toBe(true)
})

it('aborts the old node batch, skips its remaining IDs, and refreshes the list once on switch', async () => {
  setTargetNodeId('node-a')
  const pinia = createPinia()
  const nodes = useNodesStore(pinia)
  nodes.nodes = ['node-a', 'node-b'].map(id => ({ id, name: id, mode: 'worker', status: 'online' }) as NodeInfo)
  vi.spyOn(nodesApi, 'list').mockResolvedValue(nodes.nodes)
  vi.spyOn(networkApi, 'list').mockResolvedValue([])
  vi.spyOn(volumeApi, 'list').mockResolvedValue([])
  vi.spyOn(composeApi, 'list').mockResolvedValue([])
  vi.spyOn(registryApi, 'list').mockResolvedValue([])

  const list = vi.spyOn(containerApi, 'list')
    .mockResolvedValueOnce(Array.from({ length: 7 }, (_, i) => row('a' + i)))
    .mockResolvedValueOnce([row('b0')])
  const finishOldBatch: Array<() => void> = []
  const stats = vi.spyOn(containerApi, 'getStats').mockImplementation((id) => id.startsWith('a')
    ? new Promise(resolve => { finishOldBatch.push(() => resolve(sample)) })
    : Promise.resolve(sample))

  mount(MainLayout, { shallow: true, global: { plugins: [pinia], stubs: { RouterView: true } } })
  mount(Containers, { shallow: true, global: { plugins: [pinia] } })
  await flushPromises()
  expect(list).toHaveBeenCalledTimes(1)
  expect(stats.mock.calls.map(([id]) => id)).toEqual(['a0', 'a1', 'a2', 'a3', 'a4'])
  const oldSignal = stats.mock.calls[0]![1].signal

  nodes.setCurrentNode('node-b')
  expect(oldSignal?.aborted).toBe(true)
  finishOldBatch.forEach(finish => finish())
  await flushPromises()

  expect(list.mock.calls).toEqual([[undefined, 'node-a'], [undefined, 'node-b']])
  expect(stats.mock.calls.map(([id, config]) => [id, config.headers])).toEqual([
    ...['a0', 'a1', 'a2', 'a3', 'a4'].map(id => [id, { 'X-Target-Node': 'node-a' }]),
    ['b0', { 'X-Target-Node': 'node-b' }],
  ])
})
