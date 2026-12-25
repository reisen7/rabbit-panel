import { describe, expect, it } from 'vitest'
import { computed, ref } from 'vue'
import { useContainerSelection } from '@/features/container/useContainerSelection'
import { containerRowKey, type ContainerRow } from '@/features/container/overview'

function makeRow(nodeId: string, id: string, name = id): ContainerRow {
  return {
    id,
    name,
    image: 'nginx:stable',
    state: 'running',
    status: 'Up 1m',
    ports: '',
    memory: '',
    created: '',
    nodeId,
    nodeName: nodeId || 'master',
  }
}

describe('useContainerSelection', () => {
  it('keeps identical short IDs on Master and Worker independent', () => {
    const rows = ref<ContainerRow[]>([
      makeRow('', 'abc123', 'master-web'),
      makeRow('worker-1', 'abc123', 'worker-web'),
    ])
    const page = computed(() => rows.value)
    const selection = useContainerSelection(rows, page)

    selection.setRowSelected(rows.value[0]!, true)
    expect(selection.isSelected(rows.value[0]!)).toBe(true)
    expect(selection.isSelected(rows.value[1]!)).toBe(false)
    expect(selection.selectedCount.value).toBe(1)
    expect(selection.pageSelectionState.value).toBe('indeterminate')
  })

  it('toggles only the current page and preserves selections on other pages', () => {
    const all = ref<ContainerRow[]>([
      makeRow('', 'c1'),
      makeRow('', 'c2'),
      makeRow('', 'c3'),
      makeRow('', 'c4'),
    ])
    const pageIndex = ref(0)
    const page = computed(() => all.value.slice(pageIndex.value * 2, pageIndex.value * 2 + 2))
    const selection = useContainerSelection(all, page)

    expect(selection.pageSelectionState.value).toBe(false)
    selection.togglePage(true)
    expect(selection.pageSelectionState.value).toBe(true)
    expect(selection.selectedCount.value).toBe(2)

    pageIndex.value = 1
    expect(selection.pageSelectionState.value).toBe(false)
    expect(selection.selectedCount.value).toBe(2)

    selection.setRowSelected(all.value[2]!, true)
    expect(selection.pageSelectionState.value).toBe('indeterminate')
    expect(selection.selectedCount.value).toBe(3)

    selection.togglePage(false)
    expect(selection.pageSelectionState.value).toBe(false)
    expect(selection.selectedCount.value).toBe(2)
  })

  it('prunes disappeared containers while keeping still-present selections', () => {
    const all = ref<ContainerRow[]>([makeRow('', 'c1'), makeRow('', 'c2')])
    const page = computed(() => all.value)
    const selection = useContainerSelection(all, page)
    selection.togglePage(true)
    expect(selection.selectedCount.value).toBe(2)

    all.value = [makeRow('', 'c2')]
    selection.pruneToRows(all.value)
    expect(selection.selectedKeys.value).toEqual(new Set([containerRowKey('', 'c2')]))
    expect(selection.selectedCount.value).toBe(1)
  })
})
