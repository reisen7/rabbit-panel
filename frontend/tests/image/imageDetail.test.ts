import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia } from 'pinia'
import { DOMWrapper, enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { h } from 'vue'
import request from '@/utils/request'
import Images from '@/features/image/Images.vue'
import ImageDetailDialog from '@/features/image/components/ImageDetailDialog.vue'
import { imageApi } from '@/features/image/api'
import { TooltipProvider } from '@/components/ui/tooltip'
import { setTargetNodeId } from '@/features/node/targetNode'
import { useI18n } from '@/composables/useI18n'
import type { ImageDetail } from '@/features/image/types'

const toastMock = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn(), warning: vi.fn(), info: vi.fn() }))
const handleUnauthorizedMock = vi.hoisted(() => vi.fn())

vi.mock('@/composables/useToast', () => ({ useToast: () => toastMock, toast: toastMock }))
vi.mock('@/utils/request', () => ({
  default: { get: vi.fn(), post: vi.fn() },
  handleUnauthorized: handleUnauthorizedMock,
}))
vi.mock('@/router', () => ({ default: {} }))
vi.mock('vue-router', () => ({ useRoute: () => ({ query: {} }), useRouter: () => ({}) }))
vi.mock('@xterm/xterm', () => ({ Terminal: vi.fn() }))

enableAutoUnmount(afterEach)

beforeEach(() => {
  vi.resetAllMocks()
  setTargetNodeId('worker-1')
})

afterEach(() => {
  vi.restoreAllMocks()
  setTargetNodeId('')
})

function axiosError(status: number, data: unknown) {
  return {
    isAxiosError: true,
    message: `Request failed with status code ${status}`,
    response: { status, data },
  }
}

function fixtureDetail(overrides: Partial<ImageDetail> = {}): ImageDetail {
  return {
    id: 'sha256:abc123',
    repoTags: ['nginx:latest'],
    repoDigests: ['nginx@sha256:digest123'],
    created: '2024-01-02T03:04:05Z',
    size: 10 * 1024 * 1024,
    architecture: 'amd64',
    os: 'linux',
    author: 'NGINX Team',
    dockerVersion: '24.0.7',
    comment: 'base image',
    workingDir: '/etc/nginx',
    user: 'nginx',
    entrypoint: ['/docker-entrypoint.sh'],
    cmd: ['nginx', '-g', 'daemon off;'],
    exposedPorts: ['80/tcp', '443/tcp'],
    volumes: ['/data', '/cache'],
    env: ['PATH=/usr/bin', 'SECRET=topsecret', 'WITHOUT_EQUALS'],
    labels: { maintainer: 'team@example.com', version: '1.0' },
    layers: [
      { id: 'layer-1', created: 1700000000, createdBy: 'RUN apk add nginx', size: 5 * 1024 * 1024, comment: 'install nginx', emptyLayer: false },
      { id: '<missing>', created: 1700000001, createdBy: 'ENV A=1', size: 0, comment: '', emptyLayer: true },
    ],
    ...overrides,
  }
}

function dialogElement(): DOMWrapper<HTMLElement> {
  const element = document.body.querySelector<HTMLElement>('[role="dialog"]')
  if (!element) throw new Error('dialog not found')
  return new DOMWrapper(element)
}

async function switchTab(dialog: DOMWrapper<HTMLElement>, label: string) {
  const tab = dialog.findAll('[role="tab"]').find(candidate => candidate.text() === label)
  if (!tab) throw new Error(`tab not found: ${label}`)
  await tab.trigger('keydown', { key: 'Enter' })
  await flushPromises()
}

describe('imageApi.inspect', () => {
  it('requests details for the selected node and forwards the abort signal', async () => {
    const detail = fixtureDetail()
    vi.mocked(request.get).mockResolvedValue({ data: detail } as never)
    const controller = new AbortController()

    const result = await imageApi.inspect('sha256:abc123', controller.signal)

    expect(result).toEqual(detail)
    expect(request.get).toHaveBeenCalledWith('/images/inspect', {
      params: { id: 'sha256:abc123' },
      headers: { 'X-Target-Node': 'worker-1' },
      signal: controller.signal,
      suppressErrorMessage: true,
    })
  })

  it('handles unauthorized inspect responses', async () => {
    vi.mocked(request.get).mockRejectedValueOnce(axiosError(401, { error: 'expired' }))

    await expect(imageApi.inspect('sha256:abc123')).rejects.toBeTruthy()
    expect(handleUnauthorizedMock).toHaveBeenCalledOnce()
  })
})

describe('ImageDetailDialog', () => {
  it('normalizes null detail collections from older backends and renders cleanly', async () => {
    const rawDetail = {
      ...fixtureDetail(),
      repoTags: null,
      repoDigests: null,
      entrypoint: null,
      cmd: null,
      exposedPorts: null,
      volumes: null,
      env: null,
      labels: null,
      layers: null,
    } as unknown as ImageDetail
    vi.mocked(request.get).mockResolvedValue({ data: rawDetail } as never)

    const normalized = await imageApi.inspect('sha256:abc123')
    expect(normalized.repoTags).toEqual([])
    expect(normalized.repoDigests).toEqual([])
    expect(normalized.entrypoint).toEqual([])
    expect(normalized.cmd).toEqual([])
    expect(normalized.exposedPorts).toEqual([])
    expect(normalized.volumes).toEqual([])
    expect(normalized.env).toEqual([])
    expect(normalized.labels).toEqual({})
    expect(normalized.layers).toEqual([])

    vi.mocked(request.get).mockResolvedValue({ data: rawDetail } as never)
    const { t } = useI18n()
    mount(ImageDetailDialog, {
      props: { visible: true, imageId: 'sha256:abc123', imageName: 'nginx:latest' },
      attachTo: document.body,
    })
    await flushPromises()

    const dialog = dialogElement()
    expect(dialog.text()).not.toContain(t('image.detailLoadFailed'))
    expect(dialog.text()).toContain(t('image.tabOverview'))
  })

  it('renders overview metadata for the inspected image', async () => {
    const detail = fixtureDetail()
    const inspect = vi.spyOn(imageApi, 'inspect').mockResolvedValue(detail)
    mount(ImageDetailDialog, {
      props: { visible: true, imageId: 'sha256:abc123', imageName: 'nginx:latest' },
      attachTo: document.body,
    })
    await flushPromises()

    expect(inspect).toHaveBeenCalledWith('sha256:abc123', expect.any(AbortSignal))
    const dialog = dialogElement()
    expect(dialog.text()).toContain('amd64 / linux')
    expect(dialog.text()).toContain('10 MB')
    expect(dialog.text()).toContain('NGINX Team')
    expect(dialog.text()).toContain('24.0.7')
    expect(dialog.text()).toContain('/etc/nginx')
    expect(dialog.text()).toContain('nginx')
    expect(dialog.text()).toContain('/docker-entrypoint.sh')
    expect(dialog.text()).toContain('nginx -g daemon off;')
    expect(dialog.text()).toContain('80/tcp')
    expect(dialog.text()).toContain('/data')
    expect(dialog.text()).toContain('nginx:latest')
    expect(dialog.text()).toContain('nginx@sha256:digest123')
  })

  it('renders layer history with instructions, sizes and empty layer badge', async () => {
    vi.spyOn(imageApi, 'inspect').mockResolvedValue(fixtureDetail())
    const { t } = useI18n()
    mount(ImageDetailDialog, {
      props: { visible: true, imageId: 'sha256:abc123', imageName: 'nginx:latest' },
      attachTo: document.body,
    })
    await flushPromises()

    await switchTab(dialogElement(), t('image.tabLayers'))

    const dialog = dialogElement()
    expect(dialog.text()).toContain('RUN apk add nginx')
    expect(dialog.text()).toContain('5 MB')
    expect(dialog.text()).toContain('install nginx')
    expect(dialog.text()).toContain('ENV A=1')
    expect(dialog.text()).toContain(t('image.emptyLayer'))
  })

  it('shows an empty layer notice when history is empty', async () => {
    vi.spyOn(imageApi, 'inspect').mockResolvedValue(fixtureDetail({ layers: [] }))
    const { t } = useI18n()
    mount(ImageDetailDialog, {
      props: { visible: true, imageId: 'sha256:abc123', imageName: 'nginx:latest' },
      attachTo: document.body,
    })
    await flushPromises()

    await switchTab(dialogElement(), t('image.tabLayers'))
    expect(dialogElement().text()).toContain(t('image.noLayers'))
  })

  it('filters both default environment variables and labels', async () => {
    vi.spyOn(imageApi, 'inspect').mockResolvedValue(fixtureDetail())
    const { t } = useI18n()
    mount(ImageDetailDialog, {
      props: { visible: true, imageId: 'sha256:abc123', imageName: 'nginx:latest' },
      attachTo: document.body,
    })
    await flushPromises()

    await switchTab(dialogElement(), t('image.tabEnvLabels'))
    let dialog = dialogElement()
    const input = dialog.get(`input[placeholder="${t('image.filterEnvLabels')}"]`)
    expect(dialog.text()).toContain('PATH')
    expect(dialog.text()).toContain('SECRET')
    expect(dialog.text()).toContain('topsecret')
    expect(dialog.text()).toContain('WITHOUT_EQUALS')
    expect(dialog.text()).toContain('maintainer')
    expect(dialog.text()).toContain('team@example.com')

    await input.setValue('topsecret')
    await flushPromises()
    dialog = dialogElement()
    expect(dialog.text()).toContain('SECRET')
    expect(dialog.text()).not.toContain('PATH')
    expect(dialog.text()).not.toContain('team@example.com')

    await input.setValue('team@example')
    await flushPromises()
    dialog = dialogElement()
    expect(dialog.text()).toContain('maintainer')
    expect(dialog.text()).toContain('team@example.com')
    expect(dialog.text()).not.toContain('SECRET')
  })

  it('shows an error state and retries loading the details', async () => {
    const detail = fixtureDetail()
    const inspect = vi.spyOn(imageApi, 'inspect')
      .mockRejectedValueOnce(axiosError(500, { error: 'daemon unavailable' }))
      .mockResolvedValueOnce(detail)
    const { t } = useI18n()
    mount(ImageDetailDialog, {
      props: { visible: true, imageId: 'sha256:abc123', imageName: 'nginx:latest' },
      attachTo: document.body,
    })
    await flushPromises()

    let dialog = dialogElement()
    expect(dialog.text()).toContain(t('image.detailLoadFailed'))
    const retry = dialog.findAll('button').find(button => button.text() === t('imageSearch.retry'))
    expect(retry).toBeTruthy()
    await retry!.trigger('click')
    await flushPromises()

    expect(inspect).toHaveBeenCalledTimes(2)
    dialog = dialogElement()
    expect(dialog.text()).not.toContain(t('image.detailLoadFailed'))
    expect(dialog.text()).toContain('NGINX Team')
  })
})

describe('images page detail action', () => {
  it('opens the detail dialog from the row inspect action', async () => {
    const rows = [
      { id: 'sha256:abc123', name: 'nginx', tag: 'latest', size: '10 MB', created: '', in_use: false, used_by: [], used_by_count: 0 },
    ]
    vi.spyOn(imageApi, 'list').mockResolvedValue(rows)
    const inspect = vi.spyOn(imageApi, 'inspect').mockResolvedValue(fixtureDetail())
    const wrapper = mount({
      render: () => h(TooltipProvider, null, { default: () => h(Images) }),
    }, { global: { plugins: [createPinia()] } })
    await flushPromises()
    const { t } = useI18n()

    const buttons = wrapper.findAll(`button[aria-label="${t('image.inspect')}"]`)
    expect(buttons).toHaveLength(1)
    await buttons[0]!.trigger('click')
    await flushPromises()

    expect(inspect).toHaveBeenCalledWith('sha256:abc123', expect.any(AbortSignal))
    const dialog = dialogElement()
    expect(dialog.text()).toContain('nginx:latest')
    expect(dialog.text()).toContain('NGINX Team')
  })
})
