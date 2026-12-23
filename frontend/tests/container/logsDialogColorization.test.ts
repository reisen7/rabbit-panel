import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import ContainerLogsDialog from '@/features/container/components/ContainerLogsDialog.vue'
import { containerApi } from '@/features/container/api'

const passthrough = { template: '<div><slot /></div>' }

afterEach(() => {
  vi.restoreAllMocks()
})

describe('ContainerLogsDialog colorization', () => {
  it('renders ANSI colors, filters by plain text, and toggles colorize', async () => {
    vi.spyOn(containerApi, 'streamLogs').mockImplementation(async (_id, options) => {
      options.onOpen()
      options.onLine('\x1b[31mERROR\x1b[0m boom')
      options.onLine('2026-12-23 13:12:40 WARN slow')
    })

    const wrapper = mount(ContainerLogsDialog, {
      props: { visible: true, containerId: 'abc123', containerName: 'web' },
      global: {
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
