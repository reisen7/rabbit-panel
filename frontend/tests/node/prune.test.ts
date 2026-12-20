import { AxiosError, AxiosHeaders, type AxiosResponse } from 'axios'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, expect, it, vi } from 'vitest'
import { useContainerStore } from '@/features/container/store'
import { useImageStore } from '@/features/image/store'
import { useNetworkStore } from '@/features/network/store'
import { reportPruneError } from '@/features/node/pruneError'
import { setTargetNodeId } from '@/features/node/targetNode'
import { useI18n } from '@/composables/useI18n'
import i18n from '@/locales'
import request from '@/utils/request'

const showError = vi.hoisted(() => vi.fn())
vi.mock('@/router', () => ({ default: {} }))
vi.mock('@/composables/useToast', () => ({ toast: { error: showError } }))

const originalAdapter = request.defaults.adapter
afterEach(() => {
  request.defaults.adapter = originalAdapter
  setTargetNodeId('')
  i18n.global.locale.value = 'zh-CN'
  showError.mockClear()
})

it.each([
  ['images', () => {
    const store = useImageStore()
    return { store, prune: () => store.pruneImages({ includeUnused: false }) }
  }],
  ['containers', () => {
    const store = useContainerStore()
    return { store, prune: () => store.pruneContainers() }
  }],
  ['networks', () => {
    const store = useNetworkStore()
    return { store, prune: () => store.pruneNetworks() }
  }],
] as const)('isolates %s prune requests by node and reports old Worker errors with their original target', async (resource, setup) => {
  setActivePinia(createPinia())
  const { store, prune } = setup()
  const targets: unknown[] = []
  const reject: Array<() => void> = []
  request.defaults.adapter = config => new Promise((_, fail) => {
    expect(config.url).toBe(`/${resource}/prune`)
    targets.push(config.headers.get('X-Target-Node'))
    const response: AxiosResponse = { status: 404, statusText: 'Not Found', data: '', headers: {}, config }
    reject.push(() => fail(new AxiosError('Not Found', undefined, config, undefined, response)))
  })

  setTargetNodeId('worker-a')
  const a = prune().catch(error => reportPruneError(error, 'Worker A'))
  expect(store.pruning).toBe(true)
  expect(await prune()).toBeNull()
  setTargetNodeId('worker-b')
  expect(store.pruning).toBe(false)
  const b = prune().catch(error => reportPruneError(error, 'Worker B'))
  await vi.waitFor(() => expect(targets).toEqual(['worker-a', 'worker-b']))
  expect(store.pruning).toBe(true)

  reject[0]!()
  await a
  expect(store.pruning).toBe(true)
  expect(showError).toHaveBeenCalledExactlyOnceWith(useI18n().t('node.pruneUnsupported', { node: 'Worker A' }))
  reject[1]!()
  await b
  expect(store.pruning).toBe(false)
  expect(showError).toHaveBeenLastCalledWith(useI18n().t('node.pruneUnsupported', { node: 'Worker B' }))
})

it.each([
  ['zh-CN', '主节点清理失败：daemon unavailable', '主节点暂不支持清理，请先更新主节点。'],
  ['en-US', 'Failed to prune on Master node: daemon unavailable', 'The Master node does not support pruning. Update it first.'],
] as const)('reports Master pruning failures without a redundant node label in %s', (locale, failed, unsupported) => {
  i18n.global.locale.value = locale
  const target = null
  const config = { headers: new AxiosHeaders() }
  reportPruneError(new AxiosError('Service Unavailable', undefined, config, undefined, {
    status: 503, statusText: 'Service Unavailable', data: { error: 'daemon unavailable' }, headers: {}, config,
  }), target)
  reportPruneError(new AxiosError('Not Found', undefined, config, undefined, {
    status: 404, statusText: 'Not Found', data: '', headers: {}, config,
  }), target)
  expect(showError.mock.calls).toEqual([[failed], [unsupported]])
})
