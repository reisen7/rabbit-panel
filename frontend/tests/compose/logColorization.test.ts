import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import ComposeActions from '@/features/compose/components/ComposeActions.vue'

describe('ComposeActions log colorization', () => {
  it('renders ANSI colors and escapes HTML in the output block', () => {
    const wrapper = mount(ComposeActions, {
      props: {
        projectName: 'app',
        output: '\x1b[31mERROR\x1b[0m <img src=x onerror=alert(1)>',
      },
    })

    const pre = wrapper.find('pre')
    expect(pre.exists()).toBe(true)
    expect(pre.html()).toContain('<span style="color:#f87171">ERROR</span>')
    expect(pre.html()).toContain('&lt;img src=x onerror=alert(1)&gt;')
    expect(pre.find('img').exists()).toBe(false)
  })
})
