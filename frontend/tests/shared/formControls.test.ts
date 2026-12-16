import { afterEach, expect, it, onTestFinished, vi } from 'vitest'
import { DOMWrapper, enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { FilePicker } from '@/components/ui/input'
import { EditableSelect } from '@/components/ui/select'

enableAutoUnmount(afterEach)

it('keeps native form controls inside shared UI components', () => {
  const pages = import.meta.glob<string>(['/src/**/*.vue', '!/src/components/ui/**'], {
    eager: true, query: '?raw', import: 'default',
  })
  expect(Object.keys(pages).length).toBeGreaterThan(0)
  const nativeControl = /<(?:button|input|textarea|select|datalist|option|dialog)(?=\s|>)/
  const violations = Object.entries(pages)
    .filter(([, source]) => nativeControl.test(source))
    .map(([path]) => path)
  expect(violations).toEqual([])
})

it('selects a suggestion and preserves a custom network name after blur', async () => {
  // jsdom does not implement scrolling when Reka highlights an option.
  const scrollIntoView = HTMLElement.prototype.scrollIntoView
  HTMLElement.prototype.scrollIntoView = vi.fn()
  onTestFinished(() => { HTMLElement.prototype.scrollIntoView = scrollIntoView })
  const field = mount(EditableSelect, {
    attachTo: document.body,
    props: {
      id: 'network', label: 'Network', options: ['bridge', 'host'], modelValue: 'bridge',
      'onUpdate:modelValue': value => field.setProps({ modelValue: value }),
    },
  })
  const input = field.get('input')
  expect(input.element.value).toBe('bridge')
  await field.get('button').trigger('click')
  await flushPromises()
  const menu = new DOMWrapper(document.querySelector('[role="listbox"]')!)
  await menu.findAll('[role="option"]')[1]!.trigger('click')
  await flushPromises()
  expect(input.element.value).toBe('host')
  await input.setValue('my-network')
  await input.trigger('blur')
  await flushPromises()
  expect(field.props('modelValue')).toBe('my-network')
  expect(input.element.value).toBe('my-network')
  await input.setValue('')
  expect(field.props('modelValue')).toBe('')
  await field.setProps({ disabled: true })
  expect(input.element.disabled).toBe(true)
  expect(field.get('button').element.disabled).toBe(true)
})

it('opens the native picker, ignores cancellation and accepts the same file twice', async () => {
  const picker = mount(FilePicker, { props: { accept: '.yml,.yaml' } })
  const input = picker.get('input')
  expect(input.element.accept).toBe('.yml,.yaml')
  const click = vi.spyOn(input.element, 'click')
  picker.vm.open()
  expect(click).toHaveBeenCalledOnce()
  await input.trigger('change')
  expect(picker.emitted('select')).toBeUndefined()
  const file = new File(['services: {}'], 'compose.yaml')
  const reset = vi.spyOn(input.element, 'value', 'set')
  Object.defineProperty(input.element, 'files', { value: [file] })
  await input.trigger('change')
  await input.trigger('change')
  expect(reset).toHaveBeenCalledWith('')
  expect(picker.emitted('select')).toEqual([[file], [file]])
})
