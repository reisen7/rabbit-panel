import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import FileEditor from '@/features/container/components/FileEditor.vue'
import { setTargetNodeId } from '@/features/node/targetNode'
import i18n from '@/locales'

const { get, post, toastError, toastSuccess } = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn(),
  toastError: vi.fn(),
  toastSuccess: vi.fn(),
}))

vi.mock('@/utils/request', () => ({
  default: { get, post },
  getErrorMessage: () => null,
  handleUnauthorized: vi.fn(),
}))
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ error: toastError, success: toastSuccess }),
}))

enableAutoUnmount(afterEach)

const mountEditor = (visible = true) => mount(FileEditor, {
  props: { visible, containerId: 'c1', filePath: '/A.txt', fileName: 'A.txt' },
  global: {
    stubs: {
      Dialog: { props: ['open'], template: '<div v-if="open"><slot /></div>' },
      DialogContent: { template: '<div><slot /></div>' },
      DialogHeader: { template: '<header><slot /></header>' },
      DialogTitle: { template: '<h2><slot /></h2>' },
      DialogFooter: { template: '<footer><slot /></footer>' },
    },
  },
})

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (error: Error) => void
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}

describe('container file editor', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    setTargetNodeId('')
    i18n.global.locale.value = 'en-US'
    post.mockResolvedValue(undefined)
  })

  it.each([
    { content: 'partial file', truncated: true, max_bytes: 1048576 },
    { content: 'é'.repeat(524288) },
  ])('blocks saving an explicitly or potentially truncated file (case %#)', async data => {
    get.mockResolvedValue({ data })
    const editor = mountEditor()
    await flushPromises()

    expect(editor.get('[role="alert"]').text()).toMatch(/1 MiB.*read-only preview/)
    expect(editor.get('textarea').element.readOnly).toBe(true)
    const save = editor.get<HTMLButtonElement>('footer button:last-child')
    expect(save.element.disabled).toBe(true)
    // Dispatch directly to exercise the save guard as well as the disabled button.
    save.element.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    expect(post).not.toHaveBeenCalled()
  })

  it('blocks saving a binary file and enables editing after switching to text', async () => {
    get.mockResolvedValueOnce({ data: { content: '', truncated: false, binary: true } })
      .mockResolvedValueOnce({ data: { content: 'B', truncated: false, binary: false } })
    const editor = mountEditor()
    await flushPromises()

    expect(editor.get('[role="alert"]').text()).toMatch(/binary file cannot be edited as text/)
    expect(editor.get('textarea').element.readOnly).toBe(true)
    const save = editor.get<HTMLButtonElement>('footer button:last-child')
    expect(save.element.disabled).toBe(true)
    save.element.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    expect(post).not.toHaveBeenCalled()

    await editor.setProps({ filePath: '/B.txt', fileName: 'B.txt' })
    await flushPromises()
    expect(editor.find('[role="alert"]').exists()).toBe(false)
    expect(editor.get('textarea').element.readOnly).toBe(false)
    expect(save.element.disabled).toBe(false)
  })

  it('lets a new file save while an earlier save is pending and ignores stale completion', async () => {
    const previous = deferred<void>()
    const current = deferred<void>()
    get.mockResolvedValueOnce({ data: { content: 'A', truncated: false } })
      .mockResolvedValueOnce({ data: { content: 'B', truncated: false } })
    post.mockReturnValueOnce(previous.promise).mockReturnValueOnce(current.promise)
    const editor = mountEditor()
    await flushPromises()

    const save = editor.get<HTMLButtonElement>('footer button:last-child')
    await save.trigger('click')
    expect(save.element.disabled).toBe(true)

    await editor.setProps({ filePath: '/B.txt', fileName: 'B.txt' })
    await flushPromises()
    expect(save.element.disabled).toBe(false)
    await save.trigger('click')
    expect(save.element.disabled).toBe(true)
    expect(post.mock.calls.map(([, data]) => [data.path, data.content])).toEqual([
      ['/A.txt', 'A'],
      ['/B.txt', 'B'],
    ])

    previous.resolve()
    await flushPromises()
    expect(save.element.disabled).toBe(true)
    expect(toastSuccess).not.toHaveBeenCalled()
    expect(editor.emitted('update:visible')).toBeUndefined()

    current.resolve()
    await flushPromises()
    expect(save.element.disabled).toBe(false)
    expect(editor.emitted('update:visible')).toEqual([[false]])
  })

  it('keeps the newer file when an older read resolves late and writes only the current content', async () => {
    const a = deferred<{ data: { content: string; truncated: boolean } }>()
    const b = deferred<{ data: { content: string } }>()
    get.mockReturnValueOnce(a.promise).mockReturnValueOnce(b.promise)
    const editor = mountEditor(false)
    expect(get).not.toHaveBeenCalled()

    await editor.setProps({ visible: true })
    expect(get).toHaveBeenCalledTimes(1)
    await editor.setProps({ filePath: '/B.txt', fileName: 'B.txt' })
    expect(get).toHaveBeenCalledTimes(2)
    expect(get.mock.calls.map(([, config]) => config.params.path)).toEqual(['/A.txt', '/B.txt'])
    expect(editor.get<HTMLButtonElement>('footer button:last-child').element.disabled).toBe(true)

    b.resolve({ data: { content: 'B content from an older Worker' } })
    await flushPromises()
    a.resolve({ data: { content: 'stale A preview', truncated: true } })
    await flushPromises()

    expect(editor.find('[role="alert"]').exists()).toBe(false)
    expect(editor.get('textarea').element.value).toBe('B content from an older Worker')
    await editor.get('footer button:last-child').trigger('click')
    expect(post).toHaveBeenCalledExactlyOnceWith('/containers/files/write', {
      container_id: 'c1', path: '/B.txt', content: 'B content from an older Worker',
    }, { headers: { 'X-Target-Node': '' } })
  })

  it('reads only once when the editor opens and its file changes in the same update', async () => {
    get.mockResolvedValue({ data: { content: 'B', truncated: false } })
    const editor = mountEditor(false)
    await editor.setProps({ visible: true, filePath: '/B.txt', fileName: 'B.txt' })
    await flushPromises()

    expect(get).toHaveBeenCalledTimes(1)
    expect(get.mock.calls[0]?.[1].params.path).toBe('/B.txt')
    expect(editor.get('textarea').element.value).toBe('B')
  })

  it('discards a stale node error and pins both reads and writes to the selected node', async () => {
    const previous = deferred<never>()
    const current = deferred<{ data: { content: string; truncated: boolean } }>()
    get.mockReturnValueOnce(previous.promise).mockReturnValueOnce(current.promise)
    const editor = mountEditor()

    setTargetNodeId('node-b')
    await nextTick()
    expect(get.mock.calls.map(([, config]) => config.headers['X-Target-Node'])).toEqual(['', 'node-b'])
    expect(get.mock.calls.every(([, config]) => config.suppressErrorMessage)).toBe(true)
    previous.reject(new Error('old node error'))
    await flushPromises()
    expect(toastError).not.toHaveBeenCalled()
    expect(editor.emitted('update:visible')).toBeUndefined()
    expect(editor.get<HTMLButtonElement>('footer button:last-child').element.disabled).toBe(true)

    current.resolve({ data: { content: 'node B content', truncated: false } })
    await flushPromises()
    await editor.get('footer button:last-child').trigger('click')
    expect(post).toHaveBeenCalledExactlyOnceWith('/containers/files/write', {
      container_id: 'c1', path: '/A.txt', content: 'node B content',
    }, { headers: { 'X-Target-Node': 'node-b' } })
  })

  it('does not save a loaded file after a node change, even before the watcher runs', async () => {
    get.mockResolvedValueOnce({ data: { content: 'node A', truncated: false } })
      .mockReturnValueOnce(deferred<never>().promise)
    const editor = mountEditor()
    await flushPromises()

    const save = editor.get<HTMLButtonElement>('footer button:last-child')
    expect(save.element.disabled).toBe(false)
    setTargetNodeId('node-b')
    save.element.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    expect(post).not.toHaveBeenCalled()
    await nextTick()
    expect(save.element.disabled).toBe(true)
  })
})
