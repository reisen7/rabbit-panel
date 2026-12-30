import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, h, nextTick, reactive } from 'vue'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import ComposeAiGenerateDialog from '@/features/compose/components/ComposeAiGenerateDialog.vue'
import { generateComposeConfig, AgentUnauthorizedError } from '@/features/agent/api'
import { useDiagnosis } from '@/features/agent/useDiagnosis'
import { useAgentStore } from '@/features/agent/store'
import { checkAgentConfig, streamDiagnosis } from '@/features/agent/api'
import { containerApi } from '@/features/container/api'
import request, { handleUnauthorized } from '@/utils/request'
import { toast } from '@/composables/useToast'

vi.mock('@/composables/useToast', () => {
  const toast = {
    success: vi.fn(),
    error: vi.fn(),
    warning: vi.fn(),
    info: vi.fn(),
    loading: vi.fn(),
    dismiss: vi.fn(),
  }
  return { toast, useToast: () => toast }
})

vi.mock('@/composables/useI18n', () => ({
  useI18n: () => ({
    t: (key: string) => key,
    language: { value: 'zh-CN' },
  }),
}))

vi.mock('@/utils/request', () => ({
  default: { post: vi.fn(), get: vi.fn() },
  handleUnauthorized: vi.fn(),
  getErrorMessage: () => null,
}))

vi.mock('@/features/container/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/features/container/api')>()
  return {
    ...actual,
    containerApi: {
      ...actual.containerApi,
      inspect: vi.fn(),
      streamLogs: vi.fn(),
    },
  }
})

vi.mock('@/features/node/api', () => ({
  nodesApi: { list: vi.fn() },
}))

vi.mock('@/features/agent/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/features/agent/api')>()
  return {
    ...actual,
    checkAgentConfig: vi.fn(),
    streamDiagnosis: vi.fn(),
  }
})

enableAutoUnmount(afterEach)

function bodyQuery<T extends Element = HTMLElement>(selector: string): T {
  const element = document.body.querySelector<T>(selector)
  if (!element) throw new Error(`element not found: ${selector}`)
  return element
}

function mountGenerateDialog(props: {
  existingYaml?: string
  existingEnv?: string
} = {}) {
  const state = reactive({ open: true })
  const applied: Array<{ yaml: string; env: string; summary: string }> = []
  const Root = defineComponent({
    setup() {
      return () => h(ComposeAiGenerateDialog, {
        open: state.open,
        existingYaml: props.existingYaml,
        existingEnv: props.existingEnv,
        'onUpdate:open': (value: boolean) => {
          state.open = value
        },
        onApply: (result: { yaml: string; env: string; summary: string }) => {
          applied.push(result)
        },
      })
    },
  })
  const wrapper = mount(Root, { attachTo: document.body })
  return { wrapper, state, applied }
}

describe('generateComposeConfig', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('posts the payload with the extended timeout and returns the result', async () => {
    const result = { yaml: 'services:\n  web:', env: 'FOO=bar', summary: 'done' }
    vi.mocked(request.post).mockResolvedValueOnce({ data: result })
    const controller = new AbortController()
    const payload = {
      prompt: 'deploy nginx',
      existing_yaml: 'services: {}',
      existing_env: 'FOO=[REDACTED]',
      language: 'zh-CN',
    }

    const actual = await generateComposeConfig(payload, controller.signal)

    expect(actual).toEqual(result)
    expect(request.post).toHaveBeenCalledWith('/agent/generate-compose', payload, {
      timeout: 95000,
      signal: controller.signal,
      suppressErrorMessage: true,
    })
  })

  it('surfaces the server error message cleanly', async () => {
    vi.mocked(request.post).mockRejectedValueOnce({
      response: { status: 502, data: { error: 'compose generation failed' } },
    })

    await expect(generateComposeConfig({ prompt: 'deploy redis' })).rejects.toThrow(
      'compose generation failed',
    )
    expect(handleUnauthorized).not.toHaveBeenCalled()
  })

  it('handles a 401 through the shared unauthorized handler', async () => {
    vi.mocked(request.post).mockRejectedValueOnce({ response: { status: 401 } })

    await expect(generateComposeConfig({ prompt: 'deploy redis' })).rejects.toBeInstanceOf(
      AgentUnauthorizedError,
    )
    expect(handleUnauthorized).toHaveBeenCalledTimes(1)
  })
})

describe('ComposeAiGenerateDialog', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    document.body.innerHTML = ''
  })

  it('fills the prompt from a preset chip when clicked', async () => {
    mountGenerateDialog({ existingYaml: 'services: {}', existingEnv: 'FOO=bar' })
    await flushPromises()

    bodyQuery<HTMLButtonElement>('[data-testid="compose-ai-preset-redis"]').click()
    await nextTick()

    expect(bodyQuery<HTMLTextAreaElement>('[data-testid="compose-ai-prompt"]').value).toBe(
      'compose.aiGeneratePresets.redis',
    )
  })

  it('defaults context opt-in off, strips env values and redacts yaml secrets when enabled', async () => {
    const result = {
      yaml: 'services:\n  redis:\n    image: redis:7',
      env: 'REDIS_PASSWORD=change-me',
      summary: 'generated redis config',
    }
    vi.mocked(request.post).mockResolvedValueOnce({ data: result })
    const { state, applied } = mountGenerateDialog({
      existingYaml: [
        'x-health: &health',
        '  test: ["CMD", "tool", "--password", "DemoValue"]',
        'services:',
        '  db:',
        '    image: postgres:16',
        '    command: redis-server --requirepass "super-redis-pass"',
        '    environment:',
        '      - PGPASSWORD=demo-value',
        '      - PGPASSWORD_FALLBACK=${PGPASSWORD:-fallback-secret}',
        '      - SAFE_REF=${DB_PASS}',
        '    healthcheck:',
        '      <<: *health',
        '    x-secret-block:',
        '      DB_PASSWORD: |-',
        '        multiline-secret-val',
      ].join('\n'),
      existingEnv: 'DB_PASSWORD=env-secret-value\nAPI_TOKEN=token-secret-value\nAPP_PORT=8080',
    })
    await flushPromises()

    bodyQuery<HTMLButtonElement>('[data-testid="compose-ai-preset-redis"]').click()
    await nextTick()
    const checkbox = bodyQuery<HTMLButtonElement>('[data-testid="compose-ai-include-context"]')
    expect(checkbox.getAttribute('aria-checked')).toBe('false')
    checkbox.click()
    await nextTick()
    expect(checkbox.getAttribute('aria-checked')).toBe('true')
    bodyQuery<HTMLButtonElement>('[data-testid="compose-ai-submit"]').click()
    await flushPromises()

    expect(request.post).toHaveBeenCalledTimes(1)
    const [url, payload] = vi.mocked(request.post).mock.calls[0] as [
      string,
      {
        prompt: string
        language: string
        existing_yaml?: string
        existing_env?: string
      },
    ]
    expect(url).toBe('/agent/generate-compose')
    expect(payload.prompt).toBe('compose.aiGeneratePresets.redis')
    expect(payload.language).toBe('zh-CN')
    expect(payload.existing_yaml).toContain('services:')
    expect(payload.existing_yaml).toContain('${DB_PASS}')
    expect(payload.existing_yaml).not.toContain('demo-value')
    expect(payload.existing_yaml).not.toContain('fallback-secret')
    expect(payload.existing_yaml).not.toContain('super-redis-pass')
    expect(payload.existing_yaml).not.toContain('multiline-secret-val')
    expect(payload.existing_yaml).not.toContain('DemoValue')
    expect(payload.existing_env).toBe('DB_PASSWORD=\nAPI_TOKEN=\nAPP_PORT=')
    expect(payload.existing_env).not.toContain('env-secret-value')
    expect(payload.existing_env).not.toContain('token-secret-value')
    expect(payload.existing_env).not.toContain('8080')

    expect(applied).toEqual([result])
    expect(state.open).toBe(false)
    expect(document.body.querySelector('[data-testid="compose-ai-error"]')).toBeNull()
  })

  it('refuses to attach raw unparsable YAML as AI context', async () => {
    vi.mocked(request.post).mockResolvedValueOnce({
      data: { yaml: 'services:\n  web:', env: 'FOO=bar', summary: 'done' },
    })
    mountGenerateDialog({
      existingYaml: [
        'services:',
        '  app:',
        '    image: [unclosed',
        '    environment:',
        '      - DB_PASSWORD=raw-unparsed-secret',
      ].join('\n'),
      existingEnv: 'PLAIN=visible',
    })
    await flushPromises()

    bodyQuery<HTMLButtonElement>('[data-testid="compose-ai-preset-redis"]').click()
    await nextTick()
    const checkbox = bodyQuery<HTMLButtonElement>('[data-testid="compose-ai-include-context"]')
    checkbox.click()
    await nextTick()
    bodyQuery<HTMLButtonElement>('[data-testid="compose-ai-submit"]').click()
    await flushPromises()

    expect(request.post).toHaveBeenCalledTimes(1)
    const [, payload] = vi.mocked(request.post).mock.calls[0] as [
      string,
      { existing_yaml?: string; existing_env?: string },
    ]
    expect(payload.existing_yaml).toBeUndefined()
    expect(JSON.stringify(payload)).not.toContain('raw-unparsed-secret')
    expect(JSON.stringify(payload)).not.toContain('unclosed')
  })

  it('shows an inline error when generation fails', async () => {
    vi.mocked(request.post).mockRejectedValueOnce({
      response: { status: 502, data: { error: 'compose generation failed' } },
    })
    const { state, applied } = mountGenerateDialog()
    await flushPromises()

    bodyQuery<HTMLButtonElement>('[data-testid="compose-ai-preset-nginx"]').click()
    await nextTick()
    expect(
      bodyQuery('[data-testid="compose-ai-include-context"]').getAttribute('aria-checked'),
    ).toBe('false')
    bodyQuery<HTMLButtonElement>('[data-testid="compose-ai-submit"]').click()
    await flushPromises()

    expect(bodyQuery('[data-testid="compose-ai-error"]').textContent).toContain(
      'compose generation failed',
    )
    expect(applied).toEqual([])
    expect(state.open).toBe(true)
  })
})

describe('diagnoseComposeFailure', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    vi.mocked(checkAgentConfig).mockResolvedValue({ status: 'ready', unauthorized: false })
    vi.mocked(streamDiagnosis).mockResolvedValue(undefined)
  })

  it('streams a read-only diagnosis with redacted compose output', async () => {
    const diagnosis = useDiagnosis()
    const store = useAgentStore()

    await diagnosis.diagnoseComposeFailure({
      projectName: 'shop',
      action: 'up',
      output: 'ERROR DB_PASSWORD=compose-secret-value\nAuthorization: Bearer bearer-secret-value',
      nodeId: 'node-1',
      nodeName: 'worker-a',
    })

    expect(containerApi.inspect).not.toHaveBeenCalled()
    expect(streamDiagnosis).toHaveBeenCalledTimes(1)
    const payload = vi.mocked(streamDiagnosis).mock.calls[0]?.[0]
    expect(payload?.node_id).toBe('node-1')
    const message = payload?.message ?? ''
    expect(message).toContain('compose:shop')
    expect(message).toContain('Compose action: up')
    expect(message).toContain('ERROR DB_PASSWORD=[REDACTED]')
    expect(message).toContain('Authorization: [REDACTED]')
    expect(message).not.toContain('compose-secret-value')
    expect(message).not.toContain('bearer-secret-value')
    expect(store.diagnosisOpen).toBe(true)
    expect(store.diagnosisStatus).toBe('done')
    expect(store.activity).toBe('idle')
    expect(vi.mocked(toast.success)).not.toHaveBeenCalled()
  })
})
