import { afterEach, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import ComposeEditor from '@/features/compose/components/ComposeEditor.vue'
import { useComposeStore } from '@/features/compose/store'
import request from '@/utils/request'

vi.mock('@/utils/request', () => ({ default: { post: vi.fn(), get: vi.fn() } }))
enableAutoUnmount(afterEach)
afterEach(() => { vi.resetAllMocks() })

it('keeps failed edits dirty and retryable until confirmed content arrives', async () => {
  const wrapper = mount(ComposeEditor, { props: { projectName: 'demo', content: 'before' } })
  const save = wrapper.get('button')
  await wrapper.get('textarea').setValue('draft')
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
