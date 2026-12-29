import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'
import ContainerLogsDialog from '@/features/container/components/ContainerLogsDialog.vue'
import { containerApi } from '@/features/container/api'
import { useAgentStore } from '@/features/agent/store'
import { checkAgentConfig, streamDiagnosis } from '@/features/agent/api'
import { setTargetNodeId } from '@/features/node/targetNode'
import { Switch } from '@/components/ui/switch'
import i18n from '@/locales'

vi.mock('@/features/agent/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/features/agent/api')>()
  return {
    ...actual,
    checkAgentConfig: vi.fn(),
    streamDiagnosis: vi.fn(),
  }
})

const passthrough = { template: '<div><slot /></div>' }

const originalCreateObjectURL = URL.createObjectURL
const originalRevokeObjectURL = URL.revokeObjectURL

beforeEach(() => {
  vi.mocked(checkAgentConfig).mockReset()
  vi.mocked(checkAgentConfig).mockResolvedValue({ status: 'ready', unauthorized: false })
  vi.mocked(streamDiagnosis).mockReset()
  vi.mocked(streamDiagnosis).mockImplementation(async (_payload, options) => {
    options.onChunk('analysis')
  })
})

afterEach(() => {
  vi.restoreAllMocks()
  setTargetNodeId('')
  URL.createObjectURL = originalCreateObjectURL
  URL.revokeObjectURL = originalRevokeObjectURL
})

function mountDialog(overrides: Partial<{
  visible: boolean
  containerId: string
  containerName: string
  nodeId?: string
  nodeName?: string
}> = {}) {
  const pinia = createPinia()
  setActivePinia(pinia)
  return mount(ContainerLogsDialog, {
    props: { visible: true, containerId: 'abc123', containerName: 'web', ...overrides },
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

async function readBlobText(blob: Blob): Promise<string> {
  return await new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result))
    reader.onerror = () => reject(reader.error)
    reader.readAsText(blob)
  })
}

describe('ContainerLogsDialog colorization', () => {
  it('renders ANSI colors, filters by plain text, and toggles colorize', async () => {
    vi.spyOn(containerApi, 'streamLogs').mockImplementation(async (_id, options) => {
      options.onOpen()
      options.onLine('\x1b[31mERROR\x1b[0m boom')
      options.onLine('2026-12-23 13:12:40 WARN slow')
    })

    const wrapper = mountDialog()
    await flushPromises()

    expect(wrapper.html()).toContain('<span style="color:#f87171">ERROR</span>')
    expect(wrapper.html()).toContain('<span class="text-sky-400/75">2026-12-23 13:12:40</span>')

    const search = wrapper.find('input[data-slot="input"]')
    await search.setValue('error')
    await flushPromises()

    expect(wrapper.html()).toContain(
      '<span style="color:#f87171"><mark class="rounded-xs bg-amber-400/35 px-0.5 text-amber-100">ERROR</mark></span>',
    )
    expect(wrapper.html()).not.toContain('WARN')

    await search.setValue('')
    await flushPromises()
    const colorize = wrapper.find('#logs-colorize')
    expect(colorize.exists()).toBe(true)
    await colorize.trigger('click')
    await flushPromises()

    expect(wrapper.html()).toContain('ERROR boom')
    expect(wrapper.html()).not.toContain('<span style="color:#f87171">')
  })
})

describe('ContainerLogsDialog stream lifecycle', () => {
  it('opens exactly one stream when closed empty props transition to an open container (M3)', async () => {
    const stream = vi.spyOn(containerApi, 'streamLogs').mockImplementation(async (_id, options) => {
      options.onOpen()
    })

    const wrapper = mountDialog({ visible: false, containerId: '' })
    await flushPromises()
    expect(stream).not.toHaveBeenCalled()

    await wrapper.setProps({ visible: true, containerId: 'abc123' })
    await flushPromises()

    expect(stream).toHaveBeenCalledTimes(1)
    expect(stream.mock.calls[0]?.[0]).toBe('abc123')
  })
})

describe('ContainerLogsDialog Pro filters and actions', () => {
  function mockLines(lines: string[]) {
    return vi.spyOn(containerApi, 'streamLogs').mockImplementation(async (_id, options) => {
      options.onOpen()
      for (const line of lines) options.onLine(line)
    })
  }

  it('shows filter pills with full-buffer counts and filters without reconnecting', async () => {
    const stream = mockLines(['ERROR boom', '2026-12-23 13:12:40 WARN slow', 'INFO ok'])
    const wrapper = mountDialog()
    await flushPromises()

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

    const search = wrapper.find('input[data-slot="input"]')
    await search.setValue('warn')
    await flushPromises()
    expect(wrapper.text()).toContain('WARN slow')
    expect(wrapper.text()).not.toContain('ERROR boom')
    expect(stream).toHaveBeenCalledTimes(1)
  })

  it('clears logs and resets counts immediately', async () => {
    mockLines(['ERROR boom', 'WARN slow'])
    const wrapper = mountDialog()
    await flushPromises()
    expect(wrapper.text()).toContain('ERROR boom')

    await wrapper.find('[data-testid="clear-logs"]').trigger('click')
    await flushPromises()

    expect(wrapper.text()).not.toContain('ERROR boom')
    expect(wrapper.text()).not.toContain('WARN slow')
    const pills = wrapper.findAll('button[aria-pressed]')
    expect(pills[0]!.text()).toContain('0')
    expect(pills[1]!.text()).toContain('0')
    expect(pills[2]!.text()).toContain('0')
  })

  it('reconnects only when timestamps toggle changes', async () => {
    const stream = mockLines(['INFO one'])
    const wrapper = mountDialog()
    await flushPromises()
    expect(stream).toHaveBeenCalledTimes(1)
    expect(stream.mock.calls[0]![1].timestamps).toBe(true)

    const colorize = wrapper.find('#logs-colorize')
    await colorize.trigger('click')
    await colorize.trigger('click')
    await wrapper.find('input[data-slot="input"]').setValue('one')
    await flushPromises()
    expect(stream).toHaveBeenCalledTimes(1)

    await wrapper.find('#logs-timestamps').trigger('click')
    await flushPromises()
    expect(stream).toHaveBeenCalledTimes(2)
    expect(stream.mock.calls[1]![1].timestamps).toBe(false)
  })

  it('isolates stale stream callbacks and stale history completion from newer streams', async () => {
    const calls: Array<Parameters<typeof containerApi.streamLogs>[1]> = []
    let resolveHistory: (() => void) | undefined
    vi.spyOn(containerApi, 'streamLogs').mockImplementation((_id, options) => {
      calls.push(options)
      if (calls.length === 1) return Promise.resolve()
      if (calls.length === 2) {
        return new Promise<void>((resolve) => {
          resolveHistory = resolve
        })
      }
      options.onOpen()
      options.onLine('INFO live newest')
      return Promise.resolve()
    })

    const wrapper = mountDialog()
    await flushPromises()

    const modeSwitch = wrapper.findComponent(Switch)
    modeSwitch.vm.$emit('update:modelValue', true)
    await flushPromises()
    expect(calls).toHaveLength(2)
    expect(calls[1]!.follow).toBe(false)

    calls[1]!.onLine('ERROR history stale')
    modeSwitch.vm.$emit('update:modelValue', false)
    await flushPromises()
    expect(calls).toHaveLength(3)

    calls[0]!.onLine('ERROR old stream stale')
    resolveHistory?.()
    await flushPromises()

    expect(wrapper.text()).toContain('INFO live newest')
    expect(wrapper.text()).not.toContain('ERROR history stale')
    expect(wrapper.text()).not.toContain('ERROR old stream stale')
  })

  it('toggles fullscreen and resets when the dialog closes', async () => {
    mockLines(['INFO ok'])
    const wrapper = mountDialog()
    await flushPromises()

    const content = () => wrapper.find('[data-testid="logs-dialog-content"]')
    expect(content().classes()).not.toContain('w-screen')

    await wrapper.find('[data-testid="toggle-fullscreen"]').trigger('click')
    await flushPromises()
    expect(content().classes()).toContain('w-screen')
    expect(content().classes()).toContain('h-[100dvh]')
    expect(content().classes()).toContain('max-w-none')
    expect(content().classes()).toContain('sm:max-w-none')
    expect(content().classes()).toContain('rounded-none')

    await wrapper.find('[data-testid="toggle-fullscreen"]').trigger('click')
    await flushPromises()
    expect(content().classes()).not.toContain('w-screen')

    await wrapper.find('[data-testid="toggle-fullscreen"]').trigger('click')
    await flushPromises()
    await wrapper.setProps({ visible: false })
    await flushPromises()
    expect(content().classes()).not.toContain('w-screen')

    await wrapper.setProps({ visible: true })
    await flushPromises()
    await wrapper.find('[data-testid="toggle-fullscreen"]').trigger('click')
    await flushPromises()
    expect(content().classes()).toContain('w-screen')
    await findButton(wrapper, i18n.global.t('common.close')).trigger('click')
    await flushPromises()
    expect(content().classes()).not.toContain('w-screen')
  })

  it('exports filtered logs as a UTF-8 .log Blob and revokes the object URL', async () => {
    mockLines(['ERROR boom', 'INFO ok'])
    const createObjectURL = vi.fn(() => 'blob:logs')
    const revokeObjectURL = vi.fn()
    URL.createObjectURL = createObjectURL
    URL.revokeObjectURL = revokeObjectURL
    const downloads: Array<{ href: string; download: string }> = []
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
      downloads.push({ href: this.href, download: this.download })
    })

    const wrapper = mountDialog()
    await flushPromises()

    await wrapper.find('input[data-slot="input"]').setValue('error')
    await flushPromises()
    await wrapper.find('[data-testid="export-logs"]').trigger('click')
    await flushPromises()

    expect(createObjectURL).toHaveBeenCalledOnce()
    const blob = createObjectURL.mock.calls[0]![0] as Blob
    expect(blob).toBeInstanceOf(Blob)
    expect(blob.type).toBe('text/plain;charset=utf-8')
    expect(await readBlobText(blob)).toBe('ERROR boom')
    expect(click).toHaveBeenCalledOnce()
    expect(downloads).toHaveLength(1)
    expect(downloads[0]!.href).toBe('blob:logs')
    expect(downloads[0]!.download).toMatch(/^web_\d{8}_\d{6}\.log$/)
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:logs')
    expect(document.querySelector('a[download]')).toBeNull()
  })

  it('disables export when there are no filtered logs', async () => {
    mockLines([])
    const wrapper = mountDialog()
    await flushPromises()
    expect(wrapper.find('[data-testid="export-logs"]').attributes('disabled')).toBeDefined()
  })
})

describe('ContainerLogsDialog AI diagnosis', () => {
  const inspectedConfig = {
    image: 'nginx',
    state: 'running',
    ports: [],
    volumes: [],
  } as never

  it('falls back to the global target node and passes a frozen log snapshot', async () => {
    setTargetNodeId('worker-9')
    const calls: Array<Parameters<typeof containerApi.streamLogs>[1]> = []
    vi.spyOn(containerApi, 'streamLogs').mockImplementation(async (_id, options) => {
      calls.push(options)
      options.onOpen()
      options.onLine('ERROR boom')
      options.onLine('WARN slow')
    })
    const inspect = vi.spyOn(containerApi, 'inspect').mockResolvedValue(inspectedConfig)

    const wrapper = mountDialog({ nodeName: 'worker-9' })
    await flushPromises()

    await wrapper.find('[data-testid="diagnose-logs"]').trigger('click')
    calls[0]!.onLine('INFO after click')
    await flushPromises()

    expect(inspect).toHaveBeenCalledWith(
      'abc123',
      'worker-9',
      expect.objectContaining({ suppressErrorMessage: true }),
    )
    expect(streamDiagnosis).toHaveBeenCalledTimes(1)
    const payload = vi.mocked(streamDiagnosis).mock.calls[0]![0]
    expect(payload.node_id).toBe('worker-9')
    expect(payload.message).toContain('ERROR boom')
    expect(payload.message).toContain('WARN slow')
    expect(payload.message).not.toContain('INFO after click')
  })

  it('keeps an explicit empty nodeId for Master over the global target node', async () => {
    setTargetNodeId('worker-9')
    vi.spyOn(containerApi, 'streamLogs').mockImplementation(async (_id, options) => {
      options.onOpen()
      options.onLine('INFO ok')
    })
    const inspect = vi.spyOn(containerApi, 'inspect').mockResolvedValue(inspectedConfig)

    const wrapper = mountDialog({ nodeId: '', nodeName: 'Master' })
    await flushPromises()

    await wrapper.find('[data-testid="diagnose-logs"]').trigger('click')
    await flushPromises()

    expect(inspect).toHaveBeenCalledWith('abc123', '', expect.anything())
    const payload = vi.mocked(streamDiagnosis).mock.calls[0]![0]
    expect(payload.node_id).toBe('')
  })

  it('disables AI diagnosis while the agent store is busy', async () => {
    vi.spyOn(containerApi, 'streamLogs').mockImplementation(async (_id, options) => {
      options.onOpen()
      options.onLine('INFO ok')
    })
    const wrapper = mountDialog()
    await flushPromises()

    const button = wrapper.find('[data-testid="diagnose-logs"]')
    expect(button.attributes('disabled')).toBeUndefined()

    useAgentStore().activity = 'diagnosing'
    await nextTick()
    expect(button.attributes('disabled')).toBeDefined()
  })
})

describe('ContainerLogsDialog retention budget', () => {
  it('requests tail 2001 and truncates history cleanly when the line budget is exceeded', async () => {
    const calls: Array<Parameters<typeof containerApi.streamLogs>[1]> = []
    vi.spyOn(containerApi, 'streamLogs').mockImplementation((_id, options) => {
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
    const indicator = wrapper.find('[data-testid="logs-truncated"]')
    expect(indicator.exists()).toBe(true)
    expect(indicator.text()).toContain(i18n.global.t('container.logsTruncated'))
    expect(wrapper.text()).toContain('INFO line 0')
    expect(wrapper.text()).toContain('INFO line 1999')
    expect(wrapper.text()).not.toContain('INFO line 2000')
  })

  it('keeps the truncation notice hidden when history returns exactly 2000 lines', async () => {
    const calls: Array<Parameters<typeof containerApi.streamLogs>[1]> = []
    vi.spyOn(containerApi, 'streamLogs').mockImplementation(async (_id, options) => {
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

  it('trims live logs to the retention budget and marks them truncated', async () => {
    const calls: Array<Parameters<typeof containerApi.streamLogs>[1]> = []
    vi.spyOn(containerApi, 'streamLogs').mockImplementation(async (_id, options) => {
      calls.push(options)
      options.onOpen()
      for (let index = 0; index < 2001; index++) options.onLine(`INFO line ${index}`)
    })
    const wrapper = mountDialog()
    await flushPromises()

    expect(calls[0]!.follow).toBe(true)
    expect(wrapper.find('[data-testid="logs-truncated"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('INFO line 2000')
    expect(wrapper.text()).not.toContain('INFO line 0')
  })
})
