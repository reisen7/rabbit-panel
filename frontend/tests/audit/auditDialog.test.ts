import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import AuditLogDialog from '@/features/audit/components/AuditLogDialog.vue'
import { auditApi } from '@/features/audit/api'
import { useConfirm } from '@/composables/useConfirm'

const passthrough = { template: '<div><slot /></div>' }

afterEach(() => {
  useConfirm().handleResult(false)
  vi.restoreAllMocks()
})

describe('AuditLogDialog', () => {
  it('loads audit logs on open and clears them only after confirmation', async () => {
    const listSpy = vi.spyOn(auditApi, 'list').mockResolvedValue([
      {
        id: 1,
        actor: 'admin',
        source: 'panel',
        node_id: 'worker-1',
        resource: 'container',
        target: 'web',
        action: 'action',
        status: 'success',
        detail: 'POST /api/containers/action (200)',
        created_at: '2026-12-25T10:00:00Z',
      },
    ])
    const clearSpy = vi.spyOn(auditApi, 'clear').mockResolvedValue()

    const wrapper = mount(AuditLogDialog, {
      props: { modelValue: false },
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

    await wrapper.setProps({ modelValue: true })
    await flushPromises()

    expect(listSpy).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('admin')
    expect(wrapper.text()).toContain('worker-1')
    expect(wrapper.text()).toContain('web')

    await wrapper.find('[data-testid="clear-audit-logs"]').trigger('click')
    await flushPromises()

    const { pending, handleResult } = useConfirm()
    expect(pending.value?.destructive).toBe(true)
    expect(clearSpy).not.toHaveBeenCalled()

    handleResult(true)
    await flushPromises()

    expect(clearSpy).toHaveBeenCalledTimes(1)
  })
})
