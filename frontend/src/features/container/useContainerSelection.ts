import { computed, ref, type Ref } from 'vue'
import { containerRowKey, type ContainerRow } from './overview'

export type PageSelectionState = boolean | 'indeterminate'

export function useContainerSelection(
  displayRows: Ref<readonly ContainerRow[]>,
  pageRows: Ref<readonly ContainerRow[]>,
) {
  const selectedKeys = ref<Set<string>>(new Set())

  const selectedRows = computed<ContainerRow[]>(() =>
    displayRows.value.filter((row) => selectedKeys.value.has(containerRowKey(row.nodeId, row.id))),
  )

  const selectedCount = computed(() => selectedRows.value.length)

  const pageSelectionState = computed<PageSelectionState>(() => {
    const rows = pageRows.value
    if (rows.length === 0) return false
    let selectedOnPage = 0
    for (const row of rows) {
      if (selectedKeys.value.has(containerRowKey(row.nodeId, row.id))) selectedOnPage++
    }
    if (selectedOnPage === 0) return false
    if (selectedOnPage === rows.length) return true
    return 'indeterminate'
  })

  function isSelected(row: Pick<ContainerRow, 'nodeId' | 'id'>): boolean {
    return selectedKeys.value.has(containerRowKey(row.nodeId, row.id))
  }

  function setRowSelected(row: Pick<ContainerRow, 'nodeId' | 'id'>, checked: boolean): void {
    const key = containerRowKey(row.nodeId, row.id)
    const next = new Set(selectedKeys.value)
    if (checked) next.add(key)
    else next.delete(key)
    selectedKeys.value = next
  }

  function toggleRow(row: Pick<ContainerRow, 'nodeId' | 'id'>): void {
    setRowSelected(row, !isSelected(row))
  }

  function togglePage(checked?: boolean): void {
    const rows = pageRows.value
    if (rows.length === 0) return
    const shouldSelect = checked ?? pageSelectionState.value !== true
    const next = new Set(selectedKeys.value)
    for (const row of rows) {
      const key = containerRowKey(row.nodeId, row.id)
      if (shouldSelect) next.add(key)
      else next.delete(key)
    }
    selectedKeys.value = next
  }

  function clearSelection(): void {
    if (selectedKeys.value.size === 0) return
    selectedKeys.value = new Set()
  }

  function removeKeys(keys: Iterable<string>): void {
    if (selectedKeys.value.size === 0) return
    const next = new Set(selectedKeys.value)
    let changed = false
    for (const key of keys) {
      if (next.delete(key)) changed = true
    }
    if (changed) selectedKeys.value = next
  }

  function keepOnlyKeys(keys: Iterable<string>): void {
    const allowed = new Set(keys)
    const next = new Set<string>()
    for (const key of selectedKeys.value) {
      if (allowed.has(key)) next.add(key)
    }
    if (next.size !== selectedKeys.value.size) selectedKeys.value = next
  }

  function pruneToRows(rows: readonly Pick<ContainerRow, 'nodeId' | 'id'>[]): void {
    keepOnlyKeys(rows.map((row) => containerRowKey(row.nodeId, row.id)))
  }

  return {
    selectedKeys,
    selectedRows,
    selectedCount,
    pageSelectionState,
    isSelected,
    setRowSelected,
    toggleRow,
    togglePage,
    clearSelection,
    removeKeys,
    keepOnlyKeys,
    pruneToRows,
  }
}
