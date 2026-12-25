import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick, reactive } from 'vue'
import { enableAutoUnmount, flushPromises, mount, DOMWrapper } from '@vue/test-utils'
import ContainerExportDialog from '@/features/container/components/ContainerExportDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import { containerApi } from '@/features/container/api'
import { composeApi, ComposeExclusiveUnsupported, ComposeProjectExists, ComposeSaveUnconfirmed } from '@/features/compose/api'
import { getTargetNodeId, setTargetNodeId } from '@/features/node/targetNode'
import type { ContainerConfig, ContainerExportDetails } from '@/features/container/types'
import request from '@/utils/request'
import i18n from '@/locales'

const toastMock = vi.hoisted(() => ({
  success: vi.fn(),
  error: vi.fn(),
  warning: vi.fn(),
  info: vi.fn(),
  loading: vi.fn(),
  dismiss: vi.fn(),
}))
const copyTextMock = vi.hoisted(() => vi.fn())
const handleUnauthorizedMock = vi.hoisted(() => vi.fn())

vi.mock('@/composables/useToast', () => ({
  useToast: () => toastMock,
  toast: toastMock,
}))
vi.mock('@/utils/clipboard', () => ({ copyText: copyTextMock }))
vi.mock('@/utils/request', () => ({
  default: { post: vi.fn(), get: vi.fn() },
  handleUnauthorized: handleUnauthorizedMock,
}))

enableAutoUnmount(afterEach)

const originalCreateObjectURL = URL.createObjectURL
const originalRevokeObjectURL = URL.revokeObjectURL

function makeConfig(
  overrides: Partial<ContainerConfig> = {},
  details: Partial<ContainerExportDetails> = {},
): ContainerConfig {
  return {
    id: 'abc1234567890', fullId: 'abc1234567890ffff', name: '/web', image: 'example/web:1',
    revision: '', isSelf: false, autoRemove: false, imageId: '', created: '', started: '', finished: '',
    state: 'running', running: true, restartCount: 0, paused: false, pid: 1, exitCode: 0, platform: 'linux',
    hostname: 'abc1234567890', domainname: '', networkMode: 'bridge', ports: [], dns: [], dnsSearch: [],
    extraHosts: [], macAddress: '', ipAddress: '', gateway: '', volumes: [], workingDir: '', readOnly: false,
    env: [], cmd: null, entrypoint: null, user: '', tty: false, stdin: false, restart: 'no', restartMaxRetry: 0,
    memory: 0, memorySwap: 0, memoryRes: 0, cpus: 0, cpuShares: 0, cpusetCpus: '', cpusetMems: '',
    cpuPeriod: 0, cpuQuota: 0, pidsLimit: 0, oomKillDisable: false, privileged: false,
    capAdd: null, capDrop: null, securityOpt: [], labels: {}, logDriver: '', logOptions: {},
    exportDetails: {
      devices: [], networks: [], mounts: [], healthcheck: null, exposedPorts: [], publishAllPorts: false,
      memoryBytes: '0', memorySwapBytes: '0', memoryReservationBytes: '0', volumesFrom: [], tmpfs: {},
      ...details,
    },
    ...overrides,
  }
}

const SECRET = 'supersecret-value'
function secretConfig(overrides: Partial<ContainerConfig> = {}) {
  return makeConfig({ env: [{ key: 'API_TOKEN', value: SECRET }], ...overrides })
}

function q<T extends Element = HTMLElement>(selector: string): DOMWrapper<T> {
  const element = document.body.querySelector<T>(selector)
  if (!element) throw new Error(`element not found: ${selector}`)
  return new DOMWrapper<T>(element)
}

function exists(selector: string): boolean {
  return document.body.querySelector(selector) !== null
}

function previewText(): string {
  return document.body.querySelector('[data-testid="export-preview"] code')?.textContent ?? ''
}

function mountDialog(overrides: Partial<{
  visible: boolean
  containerId: string
  containerName: string
  nodeId: string
  nodeName: string
}> = {}) {
  const state = reactive({
    visible: true,
    containerId: 'abc1234567890',
    containerName: 'web',
    nodeId: 'worker-a',
    nodeName: 'Worker A',
    ...overrides,
  })
  const Root = defineComponent({
    setup() {
      return () => h('div', [
        h(ContainerExportDialog, {
          visible: state.visible,
          'onUpdate:visible': (value: boolean) => { state.visible = value },
          containerId: state.containerId,
          containerName: state.containerName,
          nodeId: state.nodeId,
          nodeName: state.nodeName,
        }),
        h(ConfirmDialog),
      ])
    },
  })
  const wrapper = mount(Root, { attachTo: document.body })
  return { wrapper, state }
}

async function readBlobText(blob: Blob): Promise<string> {
  return await new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result))
    reader.onerror = () => reject(reader.error)
    reader.readAsText(blob)
  })
}

async function openSavePanel() {
  await q('[data-testid="open-save-panel"]').trigger('click')
  await nextTick()
}

beforeEach(() => {
  i18n.global.locale.value = 'zh-CN'
  vi.spyOn(containerApi, 'inspect').mockResolvedValue(makeConfig())
  vi.spyOn(composeApi, 'createExclusive').mockResolvedValue(undefined)
  copyTextMock.mockReset()
  copyTextMock.mockResolvedValue(true)
  for (const fn of Object.values(toastMock)) fn.mockReset()
  handleUnauthorizedMock.mockReset()
  vi.mocked(request.post).mockReset()
  setTargetNodeId('')
})

afterEach(() => {
  vi.restoreAllMocks()
  setTargetNodeId('')
  URL.createObjectURL = originalCreateObjectURL
  URL.revokeObjectURL = originalRevokeObjectURL
})

const t = (key: string, params?: Record<string, unknown>) =>
  params ? i18n.global.t(key, params) : i18n.global.t(key)

describe('ContainerExportDialog masking and lifecycle', () => {
  it('defaults to masked output and never renders raw secrets in the DOM', async () => {
    vi.mocked(containerApi.inspect).mockResolvedValue(secretConfig())
    mountDialog()
    await flushPromises()

    expect(q('#export-mask').attributes('aria-checked')).toBe('true')
    const preview = q('[data-testid="export-preview"]').text()
    expect(preview).toContain('[REDACTED]')
    expect(preview).not.toContain(SECRET)
    expect(document.body.innerHTML).not.toContain(SECRET)
    expect(q('[data-testid="export-masked-count"]').text()).toContain('1')
  })

  it('preserves mask across tab switches and resets mask and config when closed and reopened', async () => {
    let resolveReopen!: (value: ContainerConfig) => void
    vi.mocked(containerApi.inspect)
      .mockResolvedValueOnce(secretConfig())
      .mockImplementationOnce(() => new Promise((resolve) => { resolveReopen = resolve }))

    const { state } = mountDialog()
    await flushPromises()

    await q('#export-mask').trigger('click')
    await nextTick()
    expect(q('#export-mask').attributes('aria-checked')).toBe('false')
    expect(q('[data-testid="export-preview"]').text()).toContain(SECRET)

    await q('[data-testid="export-tab-dockerRun"]').trigger('click')
    await nextTick()
    expect(q('[data-testid="export-preview"]').text()).toContain('docker run')
    expect(q('[data-testid="export-preview"]').text()).toContain(SECRET)

    await q('[data-testid="export-tab-compose"]').trigger('click')
    await nextTick()
    expect(q('#export-mask').attributes('aria-checked')).toBe('false')
    expect(q('[data-testid="export-preview"]').text()).toContain(SECRET)

    await q('[data-testid="export-close"]').trigger('click')
    await flushPromises()
    expect(state.visible).toBe(false)
    expect(exists('[data-testid="export-preview"]')).toBe(false)

    state.visible = true
    await nextTick()
    await flushPromises()
    expect(exists('[data-testid="export-loading"]')).toBe(true)
    expect(exists('[data-testid="export-preview"]')).toBe(false)

    resolveReopen(secretConfig())
    await flushPromises()
    expect(q('#export-mask').attributes('aria-checked')).toBe('true')
    expect(q('[data-testid="export-preview"]').text()).toContain('[REDACTED]')
    expect(document.body.innerHTML).not.toContain(SECRET)
  })

  it('ignores a stale inspect response from the previous target', async () => {
    let resolveA!: (value: ContainerConfig) => void
    const inspect = vi.mocked(containerApi.inspect)
    inspect.mockReset()
    inspect.mockImplementationOnce(() => new Promise((resolve) => { resolveA = resolve }))
      .mockResolvedValueOnce(makeConfig({ name: '/beta', image: 'example/beta:2' }))

    const { state } = mountDialog({ containerId: 'aaa1111111111', nodeId: 'worker-a' })
    await flushPromises()

    state.containerId = 'bbb2222222222'
    state.nodeId = 'worker-b'
    await nextTick()
    await flushPromises()

    expect(inspect).toHaveBeenCalledTimes(2)
    expect(q('[data-testid="export-preview"]').text()).toContain('example/beta:2')

    resolveA(makeConfig({ name: '/alpha', image: 'example/alpha:1' }))
    await flushPromises()

    expect(q('[data-testid="export-preview"]').text()).toContain('example/beta:2')
    expect(q('[data-testid="export-preview"]').text()).not.toContain('example/alpha:1')
  })

  it('closes the dialog and handles 401 when inspect is unauthorized', async () => {
    vi.mocked(containerApi.inspect).mockRejectedValueOnce({
      isAxiosError: true,
      response: { status: 401 },
    })
    const { state } = mountDialog()
    await flushPromises()

    expect(handleUnauthorizedMock).toHaveBeenCalledOnce()
    expect(state.visible).toBe(false)
  })

  it('shows a legacy warning but still renders a valid preview without exportDetails', async () => {
    vi.mocked(containerApi.inspect).mockResolvedValue(
      makeConfig({ name: '/legacy', image: 'nginx:1', exportDetails: undefined }),
    )
    mountDialog({ containerName: 'legacy' })
    await flushPromises()

    expect(q('[data-testid="export-warnings"]').text()).toContain(t('container.exportConfig.legacy'))
    expect(q('[data-testid="export-preview"]').text()).toContain('nginx:1')
  })
})

describe('ContainerExportDialog copy and download', () => {
  it('copies the exact current preview text', async () => {
    vi.mocked(containerApi.inspect).mockResolvedValue(secretConfig())
    mountDialog()
    await flushPromises()

    const preview = previewText()
    await q('[data-testid="export-copy"]').trigger('click')
    await flushPromises()

    expect(copyTextMock).toHaveBeenCalledWith(preview)
    expect(toastMock.success).toHaveBeenCalledWith(t('container.exportConfig.copied'))

    await q('[data-testid="export-tab-dockerRun"]').trigger('click')
    await nextTick()
    const runPreview = previewText()
    await q('[data-testid="export-copy"]').trigger('click')
    await flushPromises()
    expect(copyTextMock).toHaveBeenLastCalledWith(runPreview)
  })

  it('downloads UTF-8 Blobs for Compose and shell script and revokes object URLs', async () => {
    vi.mocked(containerApi.inspect).mockResolvedValue(secretConfig())
    const createObjectURL = vi.fn()
      .mockReturnValueOnce('blob:compose')
      .mockReturnValueOnce('blob:run')
    const revokeObjectURL = vi.fn()
    URL.createObjectURL = createObjectURL
    URL.revokeObjectURL = revokeObjectURL
    const downloads: Array<{ href: string; download: string }> = []
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
      downloads.push({ href: this.href, download: this.download })
    })

    mountDialog()
    await flushPromises()

    const composePreview = previewText()
    await q('[data-testid="export-download"]').trigger('click')
    await flushPromises()

    expect(createObjectURL).toHaveBeenCalledTimes(1)
    const composeBlob = createObjectURL.mock.calls[0]![0] as Blob
    expect(composeBlob.type).toBe('text/plain;charset=utf-8')
    expect(await readBlobText(composeBlob)).toBe(composePreview)
    expect(downloads[0]?.download).toBe('docker-compose.yml')
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:compose')

    await q('[data-testid="export-tab-dockerRun"]').trigger('click')
    await nextTick()
    const runPreview = previewText()
    await q('[data-testid="export-download"]').trigger('click')
    await flushPromises()

    expect(createObjectURL).toHaveBeenCalledTimes(2)
    const runBlob = createObjectURL.mock.calls[1]![0] as Blob
    expect(runBlob.type).toBe('text/plain;charset=utf-8')
    const runText = await readBlobText(runBlob)
    expect(runText.startsWith('#!/bin/sh\n')).toBe(true)
    expect(runText).toContain(runPreview)
    expect(downloads[1]?.download).toBe('web-run.sh')
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:run')
  })
})

describe('ContainerExportDialog save as Compose project', () => {
  it('validates the project name before saving', async () => {
    mountDialog()
    await flushPromises()
    await openSavePanel()

    const input = q<HTMLInputElement>('[data-testid="project-name-input"]')
    expect(input.element.value).toBe('web')

    await input.setValue('my.project')
    await q('[data-testid="confirm-save"]').trigger('click')
    await flushPromises()
    expect(q('[data-testid="project-name-error"]').text()).toBe(t('compose.nameInvalid'))
    expect(composeApi.createExclusive).not.toHaveBeenCalled()
    expect(exists('[data-slot="alert-dialog-content"]')).toBe(false)

    await input.setValue('')
    await q('[data-testid="confirm-save"]').trigger('click')
    await flushPromises()
    expect(q('[data-testid="project-name-error"]').text()).toBe(t('compose.nameRequired'))
    expect(composeApi.createExclusive).not.toHaveBeenCalled()
  })

  it('confirms masked saves, sends the frozen Master nodeId and never switches targets or starts Compose', async () => {
    setTargetNodeId('worker-2')
    vi.mocked(containerApi.inspect).mockResolvedValue(secretConfig())
    mountDialog({ nodeId: '', nodeName: 'Master' })
    await flushPromises()
    await openSavePanel()

    await q('[data-testid="confirm-save"]').trigger('click')
    await flushPromises()

    expect(q('[data-slot="alert-dialog-content"]').text()).toContain(
      t('container.exportConfig.maskedSaveConfirm', { count: 1 }),
    )
    expect(composeApi.createExclusive).not.toHaveBeenCalled()

    await q('[data-slot="alert-dialog-action"]').trigger('click')
    await flushPromises()

    expect(composeApi.createExclusive).toHaveBeenCalledOnce()
    const payload = vi.mocked(composeApi.createExclusive).mock.calls[0]![0]
    expect(payload.name).toBe('web')
    expect(payload.nodeId).toBe('')
    expect(payload.content).toContain('[REDACTED]')
    expect(payload.content).not.toContain(SECRET)
    expect(getTargetNodeId()).toBe('worker-2')
    expect(vi.mocked(request.post)).not.toHaveBeenCalled()
    expect(toastMock.success).toHaveBeenCalledWith(
      t('container.exportConfig.saved', { node: 'Master', name: 'web' }),
    )
    expect(exists('[data-testid="save-panel"]')).toBe(false)
  })

  it('requires a destructive confirmation for unmasked saves and honors cancel', async () => {
    vi.mocked(containerApi.inspect).mockResolvedValue(secretConfig())
    mountDialog()
    await flushPromises()

    await q('#export-mask').trigger('click')
    await nextTick()
    expect(q('[data-testid="export-preview"]').text()).toContain(SECRET)

    await openSavePanel()
    await q('[data-testid="confirm-save"]').trigger('click')
    await flushPromises()

    expect(q('[data-slot="alert-dialog-content"]').text()).toContain(t('container.exportConfig.rawSaveConfirm'))
    await q('[data-slot="alert-dialog-cancel"]').trigger('click')
    await flushPromises()
    expect(composeApi.createExclusive).not.toHaveBeenCalled()

    await q('[data-testid="confirm-save"]').trigger('click')
    await flushPromises()
    await q('[data-slot="alert-dialog-action"]').trigger('click')
    await flushPromises()

    expect(composeApi.createExclusive).toHaveBeenCalledOnce()
    const payload = vi.mocked(composeApi.createExclusive).mock.calls[0]![0]
    expect(payload.content).toContain(SECRET)
    expect(payload.content).not.toContain('[REDACTED]')
  })

  it('maps project-exists, legacy-unsupported and unconfirmed save failures to specific feedback', async () => {
    vi.mocked(containerApi.inspect).mockResolvedValue(secretConfig())
    const create = vi.mocked(composeApi.createExclusive)
    create.mockRejectedValueOnce(new ComposeProjectExists('Compose project already exists'))
    create.mockRejectedValueOnce(new ComposeExclusiveUnsupported())
    create.mockRejectedValueOnce(new ComposeSaveUnconfirmed())

    mountDialog()
    await flushPromises()
    await openSavePanel()

    await q('[data-testid="confirm-save"]').trigger('click')
    await flushPromises()
    await q('[data-slot="alert-dialog-action"]').trigger('click')
    await flushPromises()
    expect(toastMock.error).toHaveBeenCalledWith(t('container.exportConfig.exists'))
    expect(q('[data-testid="project-name-error"]').text()).toBe(t('container.exportConfig.exists'))
    expect(exists('[data-testid="save-panel"]')).toBe(true)

    await q('[data-testid="confirm-save"]').trigger('click')
    await flushPromises()
    await q('[data-slot="alert-dialog-action"]').trigger('click')
    await flushPromises()
    expect(toastMock.error).toHaveBeenCalledWith(t('container.exportConfig.legacyExclusiveCreate'))

    await q('[data-testid="confirm-save"]').trigger('click')
    await flushPromises()
    await q('[data-slot="alert-dialog-action"]').trigger('click')
    await flushPromises()
    expect(toastMock.warning).toHaveBeenCalledWith(t('container.exportConfig.saveUnconfirmed'))
    expect(create).toHaveBeenCalledTimes(3)
  })
})
