import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'
import ComposeLogsDialog from '@/features/compose/components/ComposeLogsDialog.vue'
import ComposeActions from '@/features/compose/components/ComposeActions.vue'
import { composeApi } from '@/features/compose/api'
import { Select } from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { setTargetNodeId } from '@/features/node/targetNode'
import i18n from '@/locales'

const { diagnoseComposeFailure, cancelPreparation } = vi.hoisted(() => ({
  diagnoseComposeFailure: vi.fn(),
  cancelPreparation: vi.fn(),
}))

vi.mock('@/features/agent/useDiagnosis', () => ({
  useDiagnosis: () => ({
    diagnoseLogs: vi.fn(),
    diagnoseAlert: vi.fn(),
    diagnoseComposeFailure,
    cancelPreparation,
  }),
}))

const { handleUnauthorized } = vi.hoisted(() => ({ handleUnauthorized: vi.fn() }))

vi.mock('@/utils/request', () => ({
  default: { get: vi.fn(), post: vi.fn() },
  handleUnauthorized,
  getErrorMessage: () => null,
}))

const passthrough = { template: '<div><slot /></div>' }

function mountDialog(overrides: Partial<{
  visible: boolean
  projectName: string
  services: string[]
  nodeId?: string
  nodeName?: string
}> = {}) {
  const pinia = createPinia()
  setActivePinia(pinia)
  return mount(ComposeLogsDialog, {
    props: {
      visible: true,
      projectName: 'demo',
      services: ['web', 'db', 'web'],
      nodeId: 'node-1',
      nodeName: 'Worker 1',
      ...overrides,
    },
    global: {
      plugins: [pinia],
      stubs: {
        Dialog: passthrough,
        DialogContent: passthrough,
        DialogHeader: passthrough,
        DialogTitle: passthrough,
        DialogDescription: passthrough,
        DialogFooter: passthrough,
      },
    },
  })
}

function findButton(wrapper: ReturnType<typeof mountDialog>, text: string) {
  const button = wrapper.findAll('button').find((candidate) => candidate.text().includes(text))
  if (!button) throw new Error(`button not found: ${text}`)
  return button
}

beforeEach(() => {
  i18n.global.locale.value = 'en-US'
})

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  vi.mocked(handleUnauthorized).mockReset()
  diagnoseComposeFailure.mockReset()
  cancelPreparation.mockReset()
  setTargetNodeId('')
})

describe('composeApi.streamLogs', () => {
  it('sends project log query parameters, explicit node header and target_node', async () => {
    setTargetNodeId('selected-worker')
    const fetch = vi.fn().mockResolvedValue(new Response(
      'data: hello\n\nevent: done\ndata: success\n\n',
    ))
    vi.stubGlobal('fetch', fetch)
    const onLine = vi.fn()
    const onOpen = vi.fn()

    await composeApi.streamLogs({
      project: 'demo',
      follow: true,
      timestamps: true,
      service: 'web',
      nodeId: 'worker-1',
      signal: new AbortController().signal,
      onOpen,
      onLine,
    })

    expect(fetch).toHaveBeenCalledTimes(1)
    const [rawUrl, init] = fetch.mock.calls[0] as [string, RequestInit]
    const url = new URL(rawUrl, 'http://localhost')
    expect(url.pathname).toBe('/api/compose/logs')
    expect(url.searchParams.get('project')).toBe('demo')
    expect(url.searchParams.get('tail')).toBe('100')
    expect(url.searchParams.get('follow')).toBe('true')
    expect(url.searchParams.get('timestamps')).toBe('true')
    expect(url.searchParams.get('service')).toBe('web')
    expect(url.searchParams.get('target_node')).toBe('worker-1')
    expect(init).toMatchObject({
      headers: { 'X-Target-Node': 'worker-1', Accept: 'text/event-stream' },
    })
    expect(onOpen).toHaveBeenCalledOnce()
    expect(onLine).toHaveBeenCalledTimes(1)
    expect(onLine).toHaveBeenCalledWith('hello')
  })

  it('omits optional service, supports tail=all and falls back to the global target node', async () => {
    setTargetNodeId('worker-2')
    const fetch = vi.fn().mockResolvedValue(new Response('data: line\n\n'))
    vi.stubGlobal('fetch', fetch)
    const onLine = vi.fn()

    await composeApi.streamLogs({
      project: 'demo',
      follow: false,
      tail: 'all',
      timestamps: false,
      signal: new AbortController().signal,
      onOpen: vi.fn(),
      onLine,
    })

    const [rawUrl, init] = fetch.mock.calls[0] as [string, RequestInit]
    const url = new URL(rawUrl, 'http://localhost')
    expect(url.searchParams.get('project')).toBe('demo')
    expect(url.searchParams.get('tail')).toBe('all')
    expect(url.searchParams.get('follow')).toBe('false')
    expect(url.searchParams.get('timestamps')).toBe('false')
    expect(url.searchParams.has('service')).toBe(false)
    expect(url.searchParams.get('target_node')).toBe('worker-2')
    expect(init).toMatchObject({ headers: { 'X-Target-Node': 'worker-2' } })
    expect(onLine).toHaveBeenCalledWith('line')
  })

  it('strips Docker timestamps only for responses without X-Log-Timestamps', async () => {
    const line = '2026-12-23T10:15:30.123456789Z 2026-12-23 10:15:30 INFO app'
    const fetch = vi.fn()
      .mockResolvedValueOnce(new Response(`data: ${line}\n\n`))
      .mockResolvedValueOnce(new Response(`data: ${line}\n\n`, {
        headers: { 'X-Log-Timestamps': '1' },
      }))
    vi.stubGlobal('fetch', fetch)

    const legacyLines: string[] = []
    await composeApi.streamLogs({
      project: 'demo',
      follow: false,
      timestamps: false,
      nodeId: '',
      signal: new AbortController().signal,
      onOpen: vi.fn(),
      onLine: (value) => legacyLines.push(value),
    })
    expect(legacyLines).toEqual(['2026-12-23 10:15:30 INFO app'])

    const newLines: string[] = []
    await composeApi.streamLogs({
      project: 'demo',
      follow: false,
      timestamps: false,
      nodeId: '',
      signal: new AbortController().signal,
      onOpen: vi.fn(),
      onLine: (value) => newLines.push(value),
    })
    expect(newLines).toEqual([line])
  })

  it('handles 401 through handleUnauthorized and throws readable HTTP errors', async () => {
    vi.stubGlobal('fetch', vi.fn()
      .mockResolvedValueOnce(new Response('unauthorized', { status: 401 }))
      .mockResolvedValueOnce(new Response('project not found', { status: 404 })))

    await expect(composeApi.streamLogs({
      project: 'demo',
      follow: true,
      signal: new AbortController().signal,
      onOpen: vi.fn(),
      onLine: vi.fn(),
    })).rejects.toMatchObject({ status: 401 })
    expect(handleUnauthorized).toHaveBeenCalledOnce()

    await expect(composeApi.streamLogs({
      project: 'demo',
      follow: true,
      signal: new AbortController().signal,
      onOpen: vi.fn(),
      onLine: vi.fn(),
    })).rejects.toThrow('project not found')
  })
})

describe('ComposeLogsDialog', () => {
  it('streams aggregated lines and filters them by level without reconnecting', async () => {
    const stream = vi.spyOn(composeApi, 'streamLogs').mockImplementation((options) => {
      options.onOpen()
      options.onLine('ERROR boom')
      options.onLine('WARN slow')
      options.onLine('INFO ok')
      return new Promise<void>((resolve) => {
        options.signal.addEventListener('abort', () => resolve(), { once: true })
      })
    })
    const wrapper = mountDialog()
    await flushPromises()

    expect(stream).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('ERROR boom')
    expect(wrapper.text()).toContain('WARN slow')
    expect(wrapper.text()).toContain('INFO ok')
    expect(wrapper.text()).toContain('Connected')

    const pills = wrapper.findAll('button[aria-pressed]')
    expect(pills).toHaveLength(3)
    expect(pills[0]!.text()).toContain('3')
    expect(pills[1]!.text()).toContain('1')
    expect(pills[2]!.text()).toContain('2')

    await pills[1]!.trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('ERROR boom')
    expect(wrapper.text()).not.toContain('WARN slow')
    expect(wrapper.text()).not.toContain('INFO ok')

    await pills[2]!.trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('ERROR boom')
    expect(wrapper.text()).toContain('WARN slow')
    expect(wrapper.text()).not.toContain('INFO ok')
    expect(stream).toHaveBeenCalledTimes(1)
  })

  it('reconnects with the selected service and omits service for all services', async () => {
    const calls: Array<Parameters<typeof composeApi.streamLogs>[0]> = []
    vi.spyOn(composeApi, 'streamLogs').mockImplementation(async (options) => {
      calls.push(options)
      options.onOpen()
    })
    const wrapper = mountDialog()
    await flushPromises()
    expect(calls).toHaveLength(1)
    expect(calls[0]!.service).toBeUndefined()
    expect(calls[0]!.project).toBe('demo')

    const select = wrapper.findComponent(Select)
    select.vm.$emit('update:modelValue', 'web')
    await flushPromises()
    expect(calls).toHaveLength(2)
    expect(calls[1]!.service).toBe('web')
    expect(calls[1]!.project).toBe('demo')
    expect(calls[0]!.signal.aborted).toBe(true)

    select.vm.$emit('update:modelValue', '__all__')
    await flushPromises()
    expect(calls).toHaveLength(3)
    expect(calls[2]!.service).toBeUndefined()
  })

  it('passes filtered log output and target info to AI compose diagnosis', async () => {
    vi.spyOn(composeApi, 'streamLogs').mockImplementation(async (options) => {
      options.onOpen()
      options.onLine('INFO ok')
      options.onLine('ERROR boom')
    })
    const wrapper = mountDialog()
    await flushPromises()

    const pills = wrapper.findAll('button[aria-pressed]')
    await pills[1]!.trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="diagnose-logs"]').trigger('click')
    await flushPromises()

    expect(diagnoseComposeFailure).toHaveBeenCalledOnce()
    expect(diagnoseComposeFailure).toHaveBeenCalledWith({
      projectName: 'demo',
      action: 'logs',
      output: 'ERROR boom',
      nodeId: 'node-1',
      nodeName: 'Worker 1',
    })
  })

  it('requests bounded history tail and completes cleanly when the line budget is exceeded', async () => {
    const calls: Array<Parameters<typeof composeApi.streamLogs>[0]> = []
    vi.spyOn(composeApi, 'streamLogs').mockImplementation((options) => {
      calls.push(options)
      return new Promise<void>((resolve) => {
        options.signal.addEventListener('abort', () => resolve(), { once: true })
        options.onOpen()
        if (!options.follow) {
          for (let index = 0; index < 2001; index++) options.onLine(`INFO line ${index}`)
        }
      })
    })
    const wrapper = mountDialog()
    await flushPromises()
    wrapper.findComponent(Switch).vm.$emit('update:modelValue', true)
    await flushPromises()

    expect(calls).toHaveLength(2)
    const historyCall = calls[1]!
    expect(historyCall.follow).toBe(false)
    expect(historyCall.tail).toBe(2001)
    expect(historyCall.signal.aborted).toBe(true)
    expect(wrapper.text()).not.toContain(i18n.global.t('container.historyLoadFailed'))
    expect(wrapper.text()).toContain(i18n.global.t('compose.logsTruncated'))
    expect(wrapper.text()).toContain('INFO line 0')
    expect(wrapper.text()).toContain('INFO line 1999')
    expect(wrapper.text()).not.toContain('INFO line 2000')
  })

  it('keeps truncation hidden when history returns exactly 2000 lines', async () => {
    const calls: Array<Parameters<typeof composeApi.streamLogs>[0]> = []
    vi.spyOn(composeApi, 'streamLogs').mockImplementation(async (options) => {
      calls.push(options)
      options.onOpen()
      if (!options.follow) {
        for (let index = 0; index < 2000; index++) options.onLine(`INFO line ${index}`)
      }
    })
    const wrapper = mountDialog()
    await flushPromises()
    wrapper.findComponent(Switch).vm.$emit('update:modelValue', true)
    await flushPromises()

    const historyCall = calls[1]!
    expect(historyCall.follow).toBe(false)
    expect(historyCall.tail).toBe(2001)
    expect(historyCall.signal.aborted).toBe(false)
    expect(wrapper.find('[data-testid="logs-truncated"]').exists()).toBe(false)
    expect(wrapper.text()).toContain(i18n.global.t('container.historyLoaded'))
    expect(wrapper.text()).toContain('INFO line 1999')
  })

  it('stops history logging cleanly when the byte budget is exceeded', async () => {
    const calls: Array<Parameters<typeof composeApi.streamLogs>[0]> = []
    const bigLine = `INFO ${'x'.repeat(1050000)}`
    vi.spyOn(composeApi, 'streamLogs').mockImplementation((options) => {
      calls.push(options)
      return new Promise<void>((resolve) => {
        options.signal.addEventListener('abort', () => resolve(), { once: true })
        options.onOpen()
        if (!options.follow) {
          options.onLine(`${bigLine} 0`)
          options.onLine(`${bigLine} 1`)
        }
      })
    })
    const wrapper = mountDialog()
    await flushPromises()
    wrapper.findComponent(Switch).vm.$emit('update:modelValue', true)
    await flushPromises()

    const historyCall = calls[1]!
    expect(historyCall.follow).toBe(false)
    expect(historyCall.signal.aborted).toBe(true)
    const indicator = wrapper.find('[data-testid="logs-truncated"]')
    expect(indicator.exists()).toBe(true)
    expect(indicator.text()).toContain(i18n.global.t('compose.logsTruncated'))
    expect(wrapper.text()).not.toContain(i18n.global.t('container.historyLoadFailed'))
  })

  it('redacts a truncated Compose-prefixed PEM block before sending logs to diagnosis', async () => {
    const keyLines = [
      `MIIE${'A'.repeat(60)}`,
      `MIIE${'B'.repeat(60)}`,
      `MIIE${'C'.repeat(60)}`,
    ]
    vi.spyOn(composeApi, 'streamLogs').mockImplementation(async (options) => {
      options.onOpen()
      for (const line of keyLines) options.onLine(`web-1  | ${line}`)
      options.onLine('web-1  | server started')
    })
    const wrapper = mountDialog()
    await flushPromises()

    await wrapper.find('[data-testid="diagnose-logs"]').trigger('click')
    await flushPromises()

    expect(diagnoseComposeFailure).toHaveBeenCalledOnce()
    const payload = diagnoseComposeFailure.mock.calls[0]![0] as { output: string }
    for (const key of keyLines) expect(payload.output).not.toContain(key)
    expect(payload.output).toContain('[REDACTED]')
    expect(payload.output).toContain('server started')
  })

  it('aborts the active SSE connection and cancels diagnosis preparation on close', async () => {
    let signal: AbortSignal | undefined
    vi.spyOn(composeApi, 'streamLogs').mockImplementation((options) => {
      signal = options.signal
      options.onOpen()
      options.onLine('INFO streaming')
      return new Promise<void>((resolve) => {
        options.signal.addEventListener('abort', () => resolve(), { once: true })
      })
    })
    const wrapper = mountDialog()
    await flushPromises()
    expect(signal?.aborted).toBe(false)

    await findButton(wrapper, i18n.global.t('common.close')).trigger('click')
    await flushPromises()

    expect(signal?.aborted).toBe(true)
    expect(cancelPreparation).toHaveBeenCalled()
    expect(wrapper.emitted('update:visible')).toEqual([[false]])
  })
})

describe('ComposeActions project logs button', () => {
  it('emits logs when the project logs button is clicked', async () => {
    const wrapper = mount(ComposeActions, {
      props: { projectName: 'demo', output: '' },
    })
    await wrapper.find('[data-testid="project-logs-button"]').trigger('click')
    expect(wrapper.emitted('logs')).toEqual([[]])
  })
})
