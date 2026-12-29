import { isAxiosError } from 'axios'
import { getErrorMessage } from '@/utils/request'
import type {
  ContainerUpdateItem,
  ContainerUpgradeResult,
  ContainerUpdatesSummary,
} from './types'

export const SHORT_CONTAINER_ID_LENGTH = 12

/**
 * Index update results by full ID and 12-char short ID so both single-node
 * short IDs and overview/full IDs resolve to the same item.
 */
export function buildUpdateItemMap(items: readonly ContainerUpdateItem[]): Map<string, ContainerUpdateItem> {
  const map = new Map<string, ContainerUpdateItem>()
  for (const item of items) {
    if (!item?.containerId) continue
    map.set(item.containerId, item)
    if (item.containerId.length > SHORT_CONTAINER_ID_LENGTH) {
      map.set(item.containerId.slice(0, SHORT_CONTAINER_ID_LENGTH), item)
    }
  }
  return map
}

export function findUpdateItem(
  map: Map<string, ContainerUpdateItem>,
  containerId: string,
): ContainerUpdateItem | undefined {
  if (!containerId) return undefined
  const direct = map.get(containerId)
  if (direct) return direct
  if (containerId.length > SHORT_CONTAINER_ID_LENGTH) {
    const short = map.get(containerId.slice(0, SHORT_CONTAINER_ID_LENGTH))
    if (short) return short
  }
  for (const item of map.values()) {
    if (item.containerId === containerId) return item
    if (item.containerId.length < containerId.length && containerId.startsWith(item.containerId)) {
      return item
    }
  }
  return undefined
}

export type UpdatesSummaryNotice = {
  level: 'info' | 'success'
  key: string
  params?: Record<string, unknown>
}

export function describeUpdatesSummary(
  items: readonly ContainerUpdateItem[],
  summary: ContainerUpdatesSummary | undefined,
): UpdatesSummaryNotice {
  const countStatus = (status: ContainerUpdateItem['status']) =>
    items.filter((item) => item.status === status).length
  const updateAvailable = summary?.updateAvailable ?? countStatus('update_available')
  const upToDate = summary?.upToDate ?? countStatus('up_to_date')

  if (updateAvailable > 0) {
    return {
      level: 'info',
      key: 'container.updates.summaryFound',
      params: { count: updateAvailable },
    }
  }
  if (upToDate > 0) {
    return {
      level: 'success',
      key: 'container.updates.summaryAllLatest',
      params: { count: upToDate },
    }
  }
  return { level: 'info', key: 'container.updates.summaryNoneCheckable' }
}

/**
 * Drop stale update entries after an upgrade. Recreated containers get a new
 * Docker ID, so their old result must disappear; live updates keep the result
 * visible as up to date.
 */
export function applyUpgradeToUpdateMap(
  map: Map<string, ContainerUpdateItem>,
  rowId: string,
  item: ContainerUpdateItem,
  result: ContainerUpgradeResult,
): Map<string, ContainerUpdateItem> {
  const next = new Map(map)
  const removeId = (id: string) => {
    if (!id) return
    next.delete(id)
    if (id.length > SHORT_CONTAINER_ID_LENGTH) {
      next.delete(id.slice(0, SHORT_CONTAINER_ID_LENGTH))
    }
  }
  const previousItems = new Set([item])
  for (const [key, value] of next) {
    if (previousItems.has(value)) next.delete(key)
  }
  removeId(rowId)
  removeId(item.containerId)

  if (result.recreated) return next

  const latestId = result.containerId || rowId
  const latestItem: ContainerUpdateItem = {
    ...item,
    containerId: latestId,
    status: 'up_to_date',
    reason: undefined,
    error: undefined,
  }
  const register = (id: string) => {
    if (!id) return
    next.set(id, latestItem)
    if (id.length > SHORT_CONTAINER_ID_LENGTH) {
      next.set(id.slice(0, SHORT_CONTAINER_ID_LENGTH), latestItem)
    }
  }
  register(latestId)
  register(rowId)
  return next
}

export function isUnauthorizedError(error: unknown): boolean {
  if (isAxiosError(error)) return error.response?.status === 401
  const err = error as { status?: number; response?: { status?: number } } | null
  return err?.status === 401 || err?.response?.status === 401
}

export function isPanelContainerProtectedError(error: unknown): boolean {
  const response = (error as { response?: { status?: number; data?: { code?: unknown } } } | null)
    ?.response
  if (!response || response.status !== 409) return false
  return response.data?.code === 'panel_container_protected'
}

export function extractUpgradeErrorDetail(error: unknown): string {
  const responseData = (error as { response?: { data?: unknown } } | null)?.response?.data
  const detail = getErrorMessage(responseData)
  if (detail) return detail
  if (isAxiosError(error)) return ''
  if (error instanceof Error) return error.message || ''
  return getErrorMessage(error) || ''
}
