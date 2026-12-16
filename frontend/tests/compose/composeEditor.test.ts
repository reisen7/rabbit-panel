import { afterEach, describe, expect, it } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import ComposeEditor from '@/features/compose/components/ComposeEditor.vue'

enableAutoUnmount(afterEach)

function render(content: string) {
  return mount(ComposeEditor, {
    attachTo: document.body,
    props: { projectName: 'demo', content },
  })
}

const search = '[role="search"] input'
const toggle = 'button[aria-expanded]'

describe('Compose editor search', () => {
  it('finds literal text case-insensitively, wraps in both directions and preserves CRLF', async () => {
    const source = 'image: api.v1\r\nimage: apixv1\r\nimage: API.V1\r\n'
    const wrapper = render(source)
    await wrapper.get(toggle).trigger('click')
    const input = wrapper.get(search)
    expect(document.activeElement).toBe(input.element)
    await input.setValue('api.v1')
    expect(wrapper.get('[role="status"]').text()).toBe('1 / 2')
    expect(wrapper.get('mark').text()).toBe('api.v1')
    await input.trigger('keydown', { key: 'Enter', shiftKey: true })
    expect(wrapper.get('mark').text()).toBe('API.V1')
    await input.trigger('keydown', { key: 'Enter' })
    expect(wrapper.get('mark').text()).toBe('api.v1')
    await wrapper.get('[role="search"] button').trigger('click')
    expect(wrapper.get('[role="status"]').text()).toBe('2 / 2')
    await input.trigger('keydown', { key: 'Escape' })
    expect(wrapper.find(search).exists()).toBe(false)
    const text = wrapper.get('textarea').element
    expect(document.activeElement).toBe(text)
    expect(text.value.slice(text.selectionStart, text.selectionEnd)).toBe('API.V1')
    expect(wrapper.vm.getContent()).toBe(source)
    expect(wrapper.vm.hasChanges).toBe(false)
    expect(wrapper.emitted('save')).toBeUndefined()
    expect(wrapper.emitted('change')).toBeUndefined()
  })

  it('searches an unsaved draft and resets on project switch', async () => {
    const wrapper = render('services:')
    const text = wrapper.get('textarea')
    await text.setValue('services:\n  测试: [web]')
    text.element.setSelectionRange(12, 14)
    await text.trigger('keydown', { key: 'f', ctrlKey: true })
    expect(wrapper.get('mark').text()).toBe('测试')
    await wrapper.get(search).setValue('[web]')
    expect(wrapper.get('mark').text()).toBe('[web]')
    await text.setValue('services:\n  测试: []')
    expect(wrapper.find('mark').exists()).toBe(false)
    expect(wrapper.get('[role="search"] button').attributes('disabled')).toBeDefined()
    expect(wrapper.vm.hasChanges).toBe(true)
    await wrapper.setProps({ projectName: 'other', content: 'other:' })
    expect(wrapper.find(search).exists()).toBe(false)
    expect(wrapper.vm.getContent()).toBe('other:')
  })

  it('does not open while loading or treat IME confirmation as navigation', async () => {
    const wrapper = render('db DB')
    await wrapper.setProps({ loading: true })
    expect(wrapper.get(toggle).attributes('disabled')).toBeDefined()
    await wrapper.setProps({ loading: false })
    await wrapper.get('textarea').trigger('keydown', { key: 'f', metaKey: true })
    const input = wrapper.get(search)
    await input.setValue('db')
    await input.trigger('keydown', { key: 'Enter', isComposing: true })
    expect(wrapper.get('mark').text()).toBe('db')
    await input.setValue('')
    expect(wrapper.find('mark').exists()).toBe(false)
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
  })
})
