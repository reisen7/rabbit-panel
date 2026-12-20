import { afterEach, describe, it, expect, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { defineComponent, type PropType } from 'vue'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog'
import i18n from '@/locales'

enableAutoUnmount(afterEach)
afterEach(() => { i18n.global.locale.value = 'zh-CN' })

const TestComp = defineComponent({
  components: { Dialog, DialogContent, DialogDescription, DialogTitle },
  props: {
    contentProps: { type: Object as PropType<Record<string, unknown>>, default: () => ({}) },
  },
  template: `
    <Dialog :open="true">
      <DialogContent v-bind="contentProps">
        <DialogTitle>Example</DialogTitle>
        <DialogDescription>Example dialog content</DialogDescription>
      </DialogContent>
    </Dialog>
  `,
})

describe('DialogContent close button', () => {
  it.each([['zh-CN', '关闭'], ['en-US', 'Close']] as const)(
    'renders a localized close button by default in %s',
    async (locale, label) => {
      i18n.global.locale.value = locale
      mount(TestComp, { attachTo: document.body })
      await vi.waitFor(() => {
        const btn = document.body.querySelector('[data-slot="dialog-close"]')
        expect(btn?.querySelector('svg')).not.toBeNull()
        expect(btn?.textContent?.trim()).toBe(label)
      })
    },
  )

  it('hides the close button when showCloseButton is false', async () => {
    mount(TestComp, {
      attachTo: document.body,
      props: { contentProps: { showCloseButton: false } },
    })
    await vi.waitFor(() => expect(document.body.querySelector('[data-slot="dialog-content"]')).not.toBeNull())
    expect(document.body.querySelector('[data-slot="dialog-close"]')).toBeNull()
  })
})
