import { afterEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import ComposeEditor from '@/features/compose/components/ComposeEditor.vue'
import { useComposeStore } from '@/features/compose/store'
import {
  ComposeFileChanged,
  ComposeSaveUnconfirmed,
  ComposeUnauthorized,
  composeApi,
} from '@/features/compose/api'
import { setTargetNodeId } from '@/features/node/targetNode'
import request, { handleUnauthorized } from '@/utils/request'

vi.mock('@/utils/request', () => ({
  default: { post: vi.fn(), get: vi.fn() },
  handleUnauthorized: vi.fn(),
}))
enableAutoUnmount(afterEach)
afterEach(() => {
  setTargetNodeId('')
  vi.resetAllMocks()
})

describe('compose env API', () => {
  it('reads env content and prefers the response revision over headers', async () => {
    vi.mocked(request.get).mockResolvedValueOnce({
      data: { content: 'A=1\n', exists: true, revision: ' "r1" ' },
      headers: { etag: 'W/"weak"', 'x-compose-revision': '"header"' },
    })
    await expect(composeApi.getEnvFile('app')).resolves.toEqual({
      content: 'A=1\n',
      exists: true,
      revision: '"r1"',
    })
    expect(request.get).toHaveBeenCalledWith('/compose/env', expect.objectContaining({
      params: { project: 'app' },
      headers: { 'X-Target-Node': '' },
    }))
  })

  it('falls back to normalized revision headers when the body omits revision', async () => {
    vi.mocked(request.get).mockResolvedValueOnce({
      data: { content: '', exists: false },
      headers: { etag: 'W/"weak-r1"', 'x-compose-revision': '  ' },
    })
    await expect(composeApi.getEnvFile('app')).resolves.toEqual({
      content: '',
      exists: false,
      revision: '"weak-r1"',
    })
  })

  it('posts env saves with revision preconditions and maps failures', async () => {
    vi.mocked(request.post).mockResolvedValueOnce({
      data: { status: 'success', revision: ' "r2" ' },
      headers: { etag: 'W/"weak"' },
    })
    await expect(composeApi.saveEnvFile('app', 'A=2\n', { revision: ' "r1" ', content: 'A=1\n' }))
      .resolves.toBe('"r2"')
    expect(request.post).toHaveBeenCalledWith(
      '/compose/env',
      { project: 'app', content: 'A=2\n', base_revision: '"r1"' },
      expect.objectContaining({ headers: expect.objectContaining({ 'If-Match': '"r1"' }) }),
    )

    vi.mocked(request.post).mockResolvedValueOnce({ data: { status: 'success' }, headers: { etag: '"r3"' } })
    await composeApi.saveEnvFile('app', 'A=3\n', { content: 'A=2\n' })
    expect(vi.mocked(request.post).mock.calls[1][1]).toEqual({
      project: 'app',
      content: 'A=3\n',
      base_content: 'A=2\n',
    })
    expect(vi.mocked(request.post).mock.calls[1][2]?.headers?.['If-Match']).toBeUndefined()

    vi.mocked(request.post).mockRejectedValueOnce({ isAxiosError: true, response: { status: 412 } })
    await expect(composeApi.saveEnvFile('app', 'stale')).rejects.toBeInstanceOf(ComposeFileChanged)

    vi.mocked(request.post).mockRejectedValueOnce({ isAxiosError: true, response: { status: 401 } })
    await expect(composeApi.saveEnvFile('app', 'unauthorized')).rejects.toBeInstanceOf(ComposeUnauthorized)
    expect(handleUnauthorized).toHaveBeenCalledOnce()

    vi.mocked(request.post).mockRejectedValueOnce({ isAxiosError: true, response: undefined })
    await expect(composeApi.saveEnvFile('app', 'offline')).rejects.toBeInstanceOf(ComposeSaveUnconfirmed)
  })
})

describe('compose store env state', () => {
  function openedProject() {
    setActivePinia(createPinia())
    const store = useComposeStore()
    store.selectedProject = 'app'
    return store
  }

  it('loads and saves env content independently from the compose file', async () => {
    const store = openedProject()
    vi.mocked(request.get).mockResolvedValueOnce({
      data: { content: 'A=1\n', exists: true, revision: '"env-r1"' },
      headers: {},
    })
    await store.loadEnvContent('app')
    expect(store.envContent).toBe('A=1\n')
    expect(store.envExists).toBe(true)
    expect(store.envReadFailed).toBe(false)

    vi.mocked(request.post).mockResolvedValueOnce({
      data: { status: 'success' },
      headers: { 'x-compose-revision': '"env-r2"' },
    })
    await expect(store.saveEnvContent('app', 'A=2\n')).resolves.toBe(true)
    expect(request.post).toHaveBeenCalledWith(
      '/compose/env',
      { project: 'app', content: 'A=2\n', base_revision: '"env-r1"' },
      expect.objectContaining({ headers: expect.objectContaining({ 'If-Match': '"env-r1"' }) }),
    )
    expect(store.envContent).toBe('A=2\n')
  })

  it('keeps env content on failure and blocks writes after a failed env read', async () => {
    const store = openedProject()
    vi.mocked(request.get).mockResolvedValueOnce({
      data: { content: 'A=1\n', exists: true, revision: '"env-r1"' },
      headers: {},
    })
    await store.loadEnvContent('app')
    vi.mocked(request.post).mockRejectedValueOnce(new Error('disk full'))
    await expect(store.saveEnvContent('app', 'draft')).rejects.toThrow('disk full')
    expect(store.envContent).toBe('A=1\n')
    expect(store.envSaving).toBe(false)

    vi.mocked(request.get).mockRejectedValueOnce(new Error('offline'))
    await expect(store.loadEnvContent('app')).rejects.toThrow('offline')
    expect(store.envReadFailed).toBe(true)
    expect(await store.saveEnvContent('app', 'draft')).toBe(false)
  })

  it('resets env state when switching projects', async () => {
    const store = openedProject()
    vi.mocked(request.get).mockResolvedValueOnce({
      data: { content: 'A=1\n', exists: true, revision: '"env-r1"' },
      headers: {},
    })
    await store.loadEnvContent('app')
    store.selectedProject = 'other'
    expect(store.envContent).toBe('')
    expect(store.envExists).toBe(false)
    expect(store.envLoading).toBe(false)
    expect(store.envSaving).toBe(false)
    expect(store.envReadFailed).toBe(false)
  })
})

describe('ComposeEditor env tab', () => {
  it('switches between compose and env tabs without emitting change events', async () => {
    const wrapper = mount(ComposeEditor, {
      props: { projectName: 'demo', content: 'services: {}', envContent: 'A=1' },
    })
    expect(wrapper.get('[data-testid="tab-compose"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.get('textarea').element.value).toBe('services: {}')
    await wrapper.get('[data-testid="tab-env"]').trigger('click')
    expect(wrapper.get('[data-testid="tab-env"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.get('textarea').element.value).toBe('A=1')
    await wrapper.get('[data-testid="tab-compose"]').trigger('click')
    expect(wrapper.get('textarea').element.value).toBe('services: {}')
    expect(wrapper.emitted('change')).toBeUndefined()
    expect(wrapper.emitted('change-env')).toBeUndefined()
  })

  it('shows inline YAML syntax errors with location details', async () => {
    const wrapper = mount(ComposeEditor, {
      props: { projectName: 'demo', content: 'services:\n  web: [broken' },
    })
    const banner = wrapper.get('[data-testid="yaml-error-banner"]')
    expect(banner.text()).toContain('L')
    expect(banner.text().length).toBeGreaterThan(5)
  })

  it('hides the YAML error banner for an empty compose file', async () => {
    const wrapper = mount(ComposeEditor, {
      props: { projectName: 'demo', content: '' },
    })
    expect(wrapper.find('[data-testid="yaml-error-banner"]').exists()).toBe(false)

    await wrapper.setProps({ content: 'services:\n  web: [broken' })
    expect(wrapper.find('[data-testid="yaml-error-banner"]').exists()).toBe(true)
  })

  it('lists undefined variables and jumps to the env tab', async () => {
    const wrapper = mount(ComposeEditor, {
      props: {
        projectName: 'demo',
        content: 'services:\n  web:\n    image: ${WEB_IMAGE}',
        envContent: 'OTHER=1',
        envExists: true,
      },
    })
    const banner = wrapper.get('[data-testid="missing-vars-banner"]')
    expect(banner.text()).toContain('WEB_IMAGE')
    await wrapper.get('[data-testid="switch-to-env"]').trigger('click')
    expect(wrapper.get('[data-testid="tab-env"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.get('textarea').element.value).toBe('OTHER=1')
  })

  it('toggles masked env preview while keeping the real draft intact', async () => {
    const wrapper = mount(ComposeEditor, {
      props: {
        projectName: 'demo',
        content: 'services: {}',
        envContent: 'DB_PASSWORD=supersecret\nPORT=8080',
        envExists: true,
      },
    })
    await wrapper.get('[data-testid="tab-env"]').trigger('click')
    await wrapper.get('[data-testid="toggle-env-mask"]').trigger('click')
    const preview = wrapper.get('[data-testid="env-masked-preview"]')
    expect(preview.text()).toContain('••••••••')
    expect(preview.text()).not.toContain('supersecret')
    expect(preview.text()).toContain('PORT=8080')
    expect(wrapper.find('textarea').exists()).toBe(false)

    await wrapper.get('[data-testid="toggle-env-mask"]').trigger('click')
    expect(wrapper.get('textarea').element.value).toBe('DB_PASSWORD=supersecret\nPORT=8080')
  })

  it('emits save-env with the edited env content and tracks the unsaved dot', async () => {
    const wrapper = mount(ComposeEditor, {
      props: { projectName: 'demo', content: 'services: {}', envContent: 'A=1', envExists: true },
    })
    await wrapper.get('[data-testid="tab-env"]').trigger('click')
    expect(wrapper.find('[data-testid="env-unsaved-dot"]').exists()).toBe(false)
    await wrapper.get('textarea').setValue('A=2')
    expect(wrapper.find('[data-testid="env-unsaved-dot"]').exists()).toBe(true)
    await wrapper.get('button').trigger('click')
    expect(wrapper.emitted('save-env')).toEqual([['A=2']])
    expect(wrapper.emitted('change-env')).toEqual([['A=2']])
    expect(wrapper.emitted('save')).toBeUndefined()
  })
})
