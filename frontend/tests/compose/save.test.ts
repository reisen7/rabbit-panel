import { afterEach, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import ComposeEditor from '@/features/compose/components/ComposeEditor.vue'
import { useComposeStore } from '@/features/compose/store'
import { setTargetNodeId } from '@/features/node/targetNode'
import request from '@/utils/request'
import { ComposeSaveUnconfirmed } from '@/features/compose/api'
import { FilePicker } from '@/components/ui/input'

vi.mock('@/utils/request', () => ({ default: { post: vi.fn(), get: vi.fn() } }))
enableAutoUnmount(afterEach)
afterEach(() => { setTargetNodeId(''); vi.resetAllMocks() })

it('keeps failed edits dirty and retryable until confirmed content arrives', async () => {
  const wrapper = mount(ComposeEditor, { props: { projectName: 'demo', content: 'before' } })
  const save = wrapper.get('button')
  await wrapper.get('textarea').setValue('draft')
  await wrapper.setProps({ saveDisabled: true })
  expect(save.attributes('disabled')).toBeDefined()
  expect(wrapper.get('textarea').attributes('disabled')).toBeUndefined()
  await wrapper.setProps({ saveDisabled: false })
  await save.trigger('click')
  expect(wrapper.emitted('save')).toEqual([['draft']])
  expect(wrapper.vm.hasChanges).toBe(true)
  await wrapper.setProps({ saving: true })
  expect(save.attributes('disabled')).toBeDefined()
  expect(wrapper.get('textarea').attributes('disabled')).toBeDefined()
  await wrapper.setProps({ saving: false })
  expect(wrapper.vm.getContent()).toBe('draft')
  expect(wrapper.vm.hasChanges).toBe(true)
  expect(save.attributes('disabled')).toBeUndefined()
  await save.trigger('click')
  await wrapper.setProps({ content: 'draft' })
  expect(wrapper.vm.hasChanges).toBe(false)
  expect(save.attributes('disabled')).toBeDefined()
})

function openedProject() {
  setActivePinia(createPinia())
  const store = useComposeStore()
  store.selectedProject = 'app'
  store.fileContent = 'before'
  return store
}

it('prevents duplicate saves, preserves content on failure and retries', async () => {
  const store = openedProject()
  vi.mocked(request.post).mockRejectedValueOnce(new Error('disk full'))
    .mockResolvedValueOnce({ data: { status: 'success' } })
  const pending = store.saveFileContent('app', 'draft')
  const failed = expect(pending).rejects.toThrow('disk full')
  expect(store.fileSaving).toBe(true)
  expect(await store.saveFileContent('app', 'second')).toBe(false)
  await failed
  expect(request.post).toHaveBeenCalledOnce()
  expect(store.fileContent).toBe('before')
  expect(store.fileSaving).toBe(false)
  expect(await store.saveFileContent('app', 'draft')).toBe(true)
  expect(store.fileContent).toBe('draft')
})

it('rejects a 200 response that does not confirm the save', async () => {
  const store = openedProject()
  vi.mocked(request.post).mockResolvedValueOnce({ data: '<html>unexpected</html>' })
  await expect(store.saveFileContent('app', 'draft')).rejects.toThrow()
  expect(store.fileContent).toBe('before')
  expect(store.fileSaving).toBe(false)
})

it('ignores a late save after changing nodes even when the project name matches', async () => {
  const store = openedProject()
  let finish!: () => void
  vi.mocked(request.post).mockImplementationOnce(() => new Promise(resolve => {
    finish = () => resolve({ data: { status: 'success' } })
  }))
  const pending = store.saveFileContent('app', 'old node')
  store.prepareNodeSwitch()
  store.selectedProject = 'app'
  store.fileContent = 'new node'
  finish()
  await flushPromises()
  expect(await pending).toBe(false)
  expect(store.fileContent).toBe('new node')
})

it('ignores a late read when the next project has already loaded', async () => {
  const store = openedProject()
  let finish!: () => void
  vi.mocked(request.get).mockImplementationOnce(() => new Promise(resolve => {
    finish = () => resolve({ data: 'stale' })
  })).mockResolvedValueOnce({ data: 'current' })
  const pending = store.loadFileContent('app')
  store.selectedProject = 'second'
  await store.loadFileContent('second')
  finish()
  await pending
  expect(store.fileContent).toBe('current')
  expect(store.fileLoading).toBe(false)
})

it('sends the loaded revision and keeps the baseline after a conflict', async () => {
  const store = openedProject()
  vi.mocked(request.get).mockResolvedValueOnce({ data: 'initial', headers: { etag: '"v1"' } })
  await store.loadFileContent('app')
  vi.mocked(request.post).mockResolvedValueOnce({ data: { status: 'success' }, headers: { etag: '"v2"' } })
    .mockRejectedValueOnce({ isAxiosError: true, response: { status: 412 } })
  await store.saveFileContent('app', 'new')
  expect(vi.mocked(request.post).mock.calls[0][1]).toMatchObject({ base_revision: '"v1"' })
  expect(vi.mocked(request.post).mock.calls[0][2]?.headers?.['If-Match']).toBe('"v1"')
  await expect(store.saveFileContent('app', 'draft')).rejects.toThrow()
  expect(vi.mocked(request.post).mock.calls[1][2]?.headers?.['If-Match']).toBe('"v2"')
  expect(store.fileContent).toBe('new')
  expect(store.fileSaving).toBe(false)
})

it('prefers proxy-safe revision headers and save revisions over rewritten ETags', async () => {
  const store = openedProject()
  vi.mocked(request.get).mockResolvedValueOnce({
    data: 'before',
    headers: { etag: 'W/"weak-r1"', 'x-compose-revision': '  "r1"  ' },
  })
  await store.loadFileContent('app')
  vi.mocked(request.post).mockResolvedValueOnce({
    data: { status: 'success', revision: ' "r2" ' },
    headers: { etag: 'W/"weak-r2"', 'x-compose-revision': '"r2-header"' },
  })
  await store.saveFileContent('app', 'second')
  expect(vi.mocked(request.post).mock.calls[0][1]).toMatchObject({ base_revision: '"r1"' })
  expect(vi.mocked(request.post).mock.calls[0][2]?.headers?.['If-Match']).toBe('"r1"')

  vi.mocked(request.post).mockResolvedValueOnce({
    data: { status: 'success' },
    headers: { etag: 'W/"weak-r3"', 'x-compose-revision': ' "r3" ' },
  })
  await store.saveFileContent('app', 'third')
  expect(vi.mocked(request.post).mock.calls[1][1]).toMatchObject({ base_revision: '"r2"' })
  expect(vi.mocked(request.post).mock.calls[1][2]?.headers?.['If-Match']).toBe('"r2"')

  vi.mocked(request.post).mockResolvedValueOnce({ data: { status: 'success' }, headers: { etag: '"r4"' } })
  await store.saveFileContent('app', 'fourth')
  expect(vi.mocked(request.post).mock.calls[2][1]).toMatchObject({ base_revision: '"r3"' })
  expect(vi.mocked(request.post).mock.calls[2][2]?.headers?.['If-Match']).toBe('"r3"')
  expect(store.fileContent).toBe('fourth')
})

it('treats blank revision headers as absent and falls back to the content baseline', async () => {
  const store = openedProject()
  vi.mocked(request.get).mockResolvedValueOnce({
    data: '',
    headers: { etag: '   ', 'x-compose-revision': '  ' },
  })
  await store.loadFileContent('app')
  vi.mocked(request.post).mockResolvedValueOnce({ data: { status: 'success' } })
  await store.saveFileContent('app', 'draft')
  expect(vi.mocked(request.post).mock.calls[0][1]).toEqual({ project: 'app', content: 'draft', base_content: '' })
})

it('strips weak ETag prefixes for older workers and reads mixed-case or AxiosHeaders responses', async () => {
  const store = openedProject()
  vi.mocked(request.get).mockResolvedValueOnce({
    data: 'legacy',
    headers: { ETag: ['W/"legacy-r1"'] },
  })
  await store.loadFileContent('app')
  const axiosHeadersLike = {
    get: (name: string) => (name.toLowerCase() === 'x-compose-revision' ? '"legacy-r2"' : undefined),
  }
  vi.mocked(request.post).mockResolvedValueOnce({
    data: { status: 'success' },
    headers: axiosHeadersLike,
  })
  await store.saveFileContent('app', 'updated')
  expect(vi.mocked(request.post).mock.calls[0][1]).toMatchObject({ base_revision: '"legacy-r1"' })
  expect(vi.mocked(request.post).mock.calls[0][2]?.headers?.['If-Match']).toBe('"legacy-r1"')

  vi.mocked(request.post).mockResolvedValueOnce({ data: { status: 'success' }, headers: { ETag: 'w/"legacy-r3"' } })
  await store.saveFileContent('app', 'third')
  expect(vi.mocked(request.post).mock.calls[1][1]).toMatchObject({ base_revision: '"legacy-r2"' })
  expect(vi.mocked(request.post).mock.calls[1][2]?.headers?.['If-Match']).toBe('"legacy-r2"')
})

it('waits for an earlier write before reopening the same project', async () => {
  const store = openedProject()
  let finish!: () => void
  vi.mocked(request.post).mockImplementationOnce(() => new Promise(resolve => {
    finish = () => resolve({ data: { status: 'success' } })
  }))
  vi.mocked(request.get).mockResolvedValueOnce({ data: 'latest' })
  const pending = store.saveFileContent('app', 'draft')
  store.prepareNodeSwitch()
  store.selectedProject = 'app'
  const reload = store.loadFileContent('app')
  await flushPromises()
  expect(request.get).not.toHaveBeenCalled()
  expect(await store.saveFileContent('app', 'overlap')).toBe(false)
  finish()
  expect(await pending).toBe(false)
  await reload
  expect(store.fileContent).toBe('latest')
})

it.each([
  { contentType: 'text/html; charset=utf-8' },
  { contentType: 'Text/HTML' },
  { contentType: ['text/html; charset=UTF-8'] },
])('rejects an HTML fallback instead of opening it as Compose YAML: $contentType', async ({ contentType }) => {
  const store = openedProject()
  vi.mocked(request.get).mockResolvedValueOnce({ data: '<html>gateway</html>', headers: { 'content-type': contentType } })
  await expect(store.loadFileContent('app')).rejects.toThrow('Invalid Compose file response')
  expect(store.fileContent).toBe('before')
  expect(store.fileReadFailed).toBe(true)
})

it.each([undefined, false, 0, 'text/plain; charset=utf-8'])(
  'loads Compose text without assuming a string content-type: %s',
  async contentType => {
    const store = openedProject()
    vi.mocked(request.get).mockResolvedValueOnce({ data: 'services: {}', headers: { 'content-type': contentType } })
    await store.loadFileContent('app')
    expect(store.fileContent).toBe('services: {}')
  },
)

it('does not write after a failed read', async () => {
  const store = openedProject()
  vi.mocked(request.get).mockRejectedValueOnce(new Error('offline'))
  await expect(store.loadFileContent('app')).rejects.toThrow()
  expect(await store.saveFileContent('app', 'draft')).toBe(false)
  expect(request.post).not.toHaveBeenCalled()
})

it('compares the original content when a proxy does not return an ETag', async () => {
  const store = openedProject()
  vi.mocked(request.get).mockResolvedValueOnce({ data: '' })
  await store.loadFileContent('app')
  vi.mocked(request.post).mockRejectedValueOnce({ isAxiosError: true, response: { status: 524 } })
  await expect(store.saveFileContent('app', 'draft')).rejects.toBeInstanceOf(ComposeSaveUnconfirmed)
  expect(vi.mocked(request.post).mock.calls[0][1]).toEqual({project: 'app', content: 'draft', base_content: ''})
  expect(store.fileContent).toBe('')
  expect(store.fileSaving).toBe(false)
})

it('discards a file upload that finished after the draft changed', async () => {
  let finish!: () => void
  vi.stubGlobal('FileReader', class {
    onload?: (event: unknown) => void
    readAsText() { finish = () => this.onload?.({ target: { result: 'old upload' } }) }
  })
  try {
    const wrapper = mount(ComposeEditor, { props: { projectName: 'app', content: 'before' } })
    wrapper.getComponent(FilePicker).vm.$emit('select', new File(['old upload'], 'compose.yml'))
    await wrapper.get('textarea').setValue('typed later')
    finish()
    expect(wrapper.vm.getContent()).toBe('typed later')
  } finally {
    vi.unstubAllGlobals()
  }
})

it('does not block a different node with the same project while a save is pending', async () => {
  const store = openedProject()
  let finish!: () => void
  vi.mocked(request.post).mockImplementationOnce(() => new Promise(resolve => {
    finish = () => resolve({ data: { status: 'success' } })
  })).mockResolvedValueOnce({ data: { status: 'success' } })
  vi.mocked(request.get).mockResolvedValueOnce({ data: 'edge content' })
  const pending = store.saveFileContent('app', 'local')
  setTargetNodeId('edge')
  store.prepareNodeSwitch()
  store.selectedProject = 'app'
  const reload = store.loadFileContent('app')
  await flushPromises()
  expect(request.get).toHaveBeenCalledOnce()
  await reload
  expect(store.fileContent).toBe('edge content')
  expect(await store.saveFileContent('app', 'edge draft')).toBe(true)
  finish()
  expect(await pending).toBe(false)
  expect(store.fileContent).toBe('edge draft')
})
