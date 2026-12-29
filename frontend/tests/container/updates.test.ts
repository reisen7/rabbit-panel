import { afterEach, describe, expect, it, vi } from 'vitest'
import { createPinia } from 'pinia'
import { AxiosError, AxiosHeaders } from 'axios'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import request from '@/utils/request'
import { containerApi } from '@/features/container/api'
import Containers from '@/features/container/Containers.vue'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { useI18n } from '@/composables/useI18n'
import { useConfirm } from '@/composables/useConfirm'
import { setTargetNodeId } from '@/features/node/targetNode'
import type {
  ContainerInfo,
  ContainerUpdatesResponse,
  ContainerUpdateItem,
} from '@/features/container/types'

const handleUnauthorized = vi.hoisted(() => vi.fn())
const toast = vi.hoisted(() => ({
  success: vi.fn(),
  warning: vi.fn(),
  error: vi.fn(),
  info: vi.fn(),
}))

vi.mock('@/utils/request', async (importOriginal) => {
  const original = await importOriginal<typeof import('@/utils/request')>()
  return { ...original, handleUnauthorized }
})
vi.mock('@/composables/useToast', () => ({ useToast: () => toast, toast }))
vi.mock('@xterm/xterm', () => ({ Terminal: vi.fn() }))
vi.mock('@/router', () => ({ default: {} }))
vi.mock('vue-router', () => ({ useRoute: () => ({ query: {} }), useRouter: () => ({}) }))

enableAutoUnmount(afterEach)
afterEach(() => {
  setTargetNodeId('')
  useConfirm().handleResult(false)
  vi.restoreAllMocks()
  vi.clearAllMocks()
})

function axiosError(status: number, data?: unknown) {
  return new AxiosError(
    `Request failed with status ${status}`,
    'ERR_BAD_REQUEST',
    undefined,
    undefined,
    {
      status,
      statusText: '',
      headers: {},
      config: { headers: new AxiosHeaders() },
      data,
    },
  )
}

const summary = { updateAvailable: 0, upToDate: 0, skipped: 0, failed: 0 }

describe('container update API', () => {
  it('sends target-node header, query params, timeout, and abort signal when checking updates', async () => {
    const controller = new AbortController()
    const getSpy = vi.spyOn(request, 'get').mockResolvedValueOnce({
      data: { items: [], checkedAt: '2026-01-01T00:00:00Z', summary },
    } as never)

    const result = await containerApi.checkUpdates({
      id: 'abc123',
      refresh: true,
      nodeId: 'worker-1',
      signal: controller.signal,
    })

    expect(getSpy).toHaveBeenCalledWith('/containers/updates', expect.objectContaining({
      headers: { 'X-Target-Node': 'worker-1' },
      timeout: 60000,
      suppressErrorMessage: true,
      signal: controller.signal,
      params: expect.objectContaining({ id: 'abc123', refresh: 'true', _t: expect.any(Number) }),
    }))
    expect(result.items).toEqual([])
  })

  it('defaults the target node and normalizes a missing items array', async () => {
    setTargetNodeId('node-a')
    const getSpy = vi.spyOn(request, 'get').mockResolvedValueOnce({
      data: { checkedAt: '2026-01-01T00:00:00Z', summary },
    } as never)

    const result = await containerApi.checkUpdates()

    expect(getSpy).toHaveBeenCalledWith('/containers/updates', expect.objectContaining({
      headers: { 'X-Target-Node': 'node-a' },
      params: expect.not.objectContaining({ id: expect.anything() }),
    }))
    expect(result.items).toEqual([])
    expect(result.summary).toEqual(summary)
  })

  it('calls handleUnauthorized on a 401 response for checkUpdates', async () => {
    vi.spyOn(request, 'get').mockRejectedValueOnce(axiosError(401, { error: 'unauthorized' }))
    await expect(containerApi.checkUpdates()).rejects.toBeInstanceOf(AxiosError)
    expect(handleUnauthorized).toHaveBeenCalledTimes(1)
  })

  it('posts container_id with upgrade timeout and header, and handles 401', async () => {
    const controller = new AbortController()
    const payload = {
      status: 'success' as const,
      containerId: 'new123',
      recreated: true,
      updated: true,
    }
    const postSpy = vi.spyOn(request, 'post').mockResolvedValueOnce({ data: payload } as never)

    const result = await containerApi.upgrade('abc123', 'worker-2', controller.signal)

    expect(postSpy).toHaveBeenCalledWith(
      '/containers/upgrade',
      { container_id: 'abc123' },
      expect.objectContaining({
        headers: { 'X-Target-Node': 'worker-2' },
        timeout: 360000,
        suppressErrorMessage: true,
        signal: controller.signal,
      }),
    )
    expect(result).toEqual(payload)

    vi.spyOn(request, 'post').mockRejectedValueOnce(axiosError(401, { error: 'unauthorized' }))
    await expect(containerApi.upgrade('abc123', 'worker-2')).rejects.toBeInstanceOf(AxiosError)
    expect(handleUnauthorized).toHaveBeenCalledTimes(1)
  })
})

function makeContainer(id: string, name: string, image = 'nginx:latest'): ContainerInfo {
  return {
    id,
    name,
    image,
    state: 'exited',
    status: '',
    ports: '',
    memory: '',
    created: '',
  }
}

function fullId(shortId: string): string {
  return `${shortId}${'0'.repeat(64 - shortId.length)}`
}

function makeItem(
  shortId: string,
  name: string,
  overrides: Partial<ContainerUpdateItem> = {},
): ContainerUpdateItem {
  return {
    containerId: fullId(shortId),
    containerName: name,
    image: 'nginx:latest',
    status: 'update_available',
    checkedAt: '2026-01-01T00:00:00Z',
    ...overrides,
  }
}

function mountContainers(pinia = createPinia()) {
  return mount(Containers, {
    shallow: true,
    global: { plugins: [pinia], renderStubDefaultSlot: true },
  })
}

function findButton(wrapper: ReturnType<typeof mountContainers>, text: string) {
  return wrapper.findAllComponents(Button).find(button => button.text().includes(text))
}

describe('Containers update check UI', () => {
  it('checks updates, renders badges for each status, and shows the summary toast', async () => {
    const { t } = useI18n()
    const pinia = createPinia()
    const webId = 'a1b2c3d4e5f6'
    const selfId = 'b2c3d4e5f6a7'
    const latestId = 'c3d4e5f6a7b8'
    const brokenId = 'd4e5f6a7b8c9'

    vi.spyOn(containerApi, 'list').mockResolvedValue([
      makeContainer(webId, 'web'),
      makeContainer(selfId, 'rabbit-panel', 'rabbit:latest'),
      makeContainer(latestId, 'db', 'postgres:17'),
      makeContainer(brokenId, 'cache', 'redis:7'),
    ])
    vi.spyOn(containerApi, 'getStats').mockRejectedValue(new Error('no sample'))
    const items = [
      makeItem(webId, 'web'),
      makeItem(selfId, 'rabbit-panel', { image: 'rabbit:latest', isSelf: true }),
      makeItem(latestId, 'db', { image: 'postgres:17', status: 'up_to_date' }),
      makeItem(brokenId, 'cache', { image: 'redis:7', status: 'error', error: 'manifest unknown' }),
    ]
    const response: ContainerUpdatesResponse = {
      items,
      checkedAt: '2026-01-01T00:00:00Z',
      summary: { updateAvailable: 2, upToDate: 1, skipped: 0, failed: 1 },
    }
    const checkSpy = vi.spyOn(containerApi, 'checkUpdates').mockResolvedValue(response)

    const wrapper = mountContainers(pinia)
    await flushPromises()

    const checkButton = findButton(wrapper, t('container.updates.check'))
    expect(checkButton).toBeTruthy()
    await checkButton!.trigger('click')
    await flushPromises()

    expect(checkSpy).toHaveBeenCalledWith(expect.objectContaining({
      refresh: true,
      nodeId: '',
      signal: expect.any(Object),
    }))
    expect(toast.info).toHaveBeenCalledWith(t('container.updates.summaryFound', { count: 2 }))
    expect(wrapper.text()).toContain(t('container.updates.upToDate'))
    expect(wrapper.text()).toContain(t('container.updates.checkFailed'))

    const badges = wrapper.findAllComponents(Badge)
    const selfBadge = badges.find(badge => badge.text().trim() === t('container.updates.available'))
    expect(selfBadge).toBeTruthy()
    expect(selfBadge!.props('variant')).toBe('warning')
    expect(selfBadge!.attributes('title')).toBe(t('container.updates.selfProtected'))
    const errorBadge = badges.find(badge => badge.text().trim() === t('container.updates.checkFailed'))
    expect(errorBadge!.props('variant')).toBe('warning')

    const upgradeButtons = wrapper.findAllComponents(Button)
      .filter(button => button.text().includes(t('container.updates.available')))
    expect(upgradeButtons).toHaveLength(1)
  })

  it('confirms before upgrading, calls the API, toasts success, and refreshes containers', async () => {
    const { t } = useI18n()
    const pinia = createPinia()
    const webId = 'a1b2c3d4e5f6'
    const newId = 'e5f6a7b8c9d0'
    const web = makeContainer(webId, 'web')
    const listSpy = vi.spyOn(containerApi, 'list')
      .mockResolvedValueOnce([web])
      .mockResolvedValueOnce([makeContainer(newId, 'web')])
    vi.spyOn(containerApi, 'getStats').mockRejectedValue(new Error('no sample'))
    vi.spyOn(containerApi, 'checkUpdates').mockResolvedValue({
      items: [makeItem(webId, 'web')],
      checkedAt: '2026-01-01T00:00:00Z',
      summary: { updateAvailable: 1, upToDate: 0, skipped: 0, failed: 0 },
    })
    const upgradeSpy = vi.spyOn(containerApi, 'upgrade').mockResolvedValue({
      status: 'success',
      containerId: fullId(newId),
      recreated: true,
      updated: true,
    })

    const wrapper = mountContainers(pinia)
    await flushPromises()
    await findButton(wrapper, t('container.updates.check'))!.trigger('click')
    await flushPromises()

    const upgradeButton = wrapper.findAllComponents(Button)
      .find(button => button.text().includes(t('container.updates.available')))
    expect(upgradeButton).toBeTruthy()
    await upgradeButton!.trigger('click')
    await flushPromises()

    const { pending, handleResult } = useConfirm()
    expect(pending.value).not.toBeNull()
    expect(pending.value?.title).toBe(t('container.updates.upgradeTitle'))
    expect(pending.value?.confirmText).toBe(t('container.updates.upgradeAction'))
    expect(pending.value?.description).toBe(t('container.updates.upgradeConfirm', {
      image: web.image,
      name: web.name,
    }))
    expect(upgradeSpy).not.toHaveBeenCalled()

    handleResult(true)
    await flushPromises()

    expect(upgradeSpy).toHaveBeenCalledWith(webId, '')
    expect(toast.success).toHaveBeenCalledWith(t('container.updates.upgradeSuccess', { name: 'web' }))
    expect(listSpy).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).not.toContain(t('container.updates.available'))
  })

  it('does not offer an upgrade action for the panel self container', async () => {
    const { t } = useI18n()
    const pinia = createPinia()
    const selfId = 'b2c3d4e5f6a7'
    vi.spyOn(containerApi, 'list').mockResolvedValue([
      makeContainer(selfId, 'rabbit-panel', 'rabbit:latest'),
    ])
    vi.spyOn(containerApi, 'getStats').mockRejectedValue(new Error('no sample'))
    vi.spyOn(containerApi, 'checkUpdates').mockResolvedValue({
      items: [makeItem(selfId, 'rabbit-panel', { image: 'rabbit:latest', isSelf: true })],
      checkedAt: '2026-01-01T00:00:00Z',
      summary: { updateAvailable: 1, upToDate: 0, skipped: 0, failed: 0 },
    })
    const upgradeSpy = vi.spyOn(containerApi, 'upgrade')

    const wrapper = mountContainers(pinia)
    await flushPromises()
    await findButton(wrapper, t('container.updates.check'))!.trigger('click')
    await flushPromises()

    const upgradeButtons = wrapper.findAllComponents(Button)
      .filter(button => button.text().includes(t('container.updates.available')))
    expect(upgradeButtons).toHaveLength(0)
    const selfBadge = wrapper.findAllComponents(Badge)
      .find(badge => badge.text().trim() === t('container.updates.available'))
    expect(selfBadge).toBeTruthy()
    expect(selfBadge!.props('variant')).toBe('warning')
    expect(upgradeSpy).not.toHaveBeenCalled()
  })

  it('clears badges and aborts an in-flight check when the target node changes', async () => {
    const { t } = useI18n()
    const pinia = createPinia()
    const webId = 'a1b2c3d4e5f6'
    vi.spyOn(containerApi, 'list').mockResolvedValue([makeContainer(webId, 'web')])
    vi.spyOn(containerApi, 'getStats').mockRejectedValue(new Error('no sample'))
    const items = [makeItem(webId, 'web', { status: 'up_to_date' })]
    const response: ContainerUpdatesResponse = {
      items,
      checkedAt: '2026-01-01T00:00:00Z',
      summary: { updateAvailable: 0, upToDate: 1, skipped: 0, failed: 0 },
    }
    let pendingSignal!: AbortSignal
    const checkSpy = vi.spyOn(containerApi, 'checkUpdates')
      .mockResolvedValueOnce(response)
      .mockImplementationOnce(options => {
        pendingSignal = options!.signal!
        return new Promise<ContainerUpdatesResponse>((resolve) => {
          options!.signal!.addEventListener('abort', () => resolve(response))
        })
      })

    const wrapper = mountContainers(pinia)
    await flushPromises()
    await findButton(wrapper, t('container.updates.check'))!.trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain(t('container.updates.upToDate'))

    await findButton(wrapper, t('container.updates.check'))!.trigger('click')
    await flushPromises()
    expect(checkSpy).toHaveBeenCalledTimes(2)
    expect(pendingSignal.aborted).toBe(false)

    setTargetNodeId('worker-1')
    await flushPromises()

    expect(pendingSignal.aborted).toBe(true)
    expect(wrapper.text()).not.toContain(t('container.updates.upToDate'))
  })
})
