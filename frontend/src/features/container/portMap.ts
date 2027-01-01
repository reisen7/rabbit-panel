import type { PortMapping } from './types'

export type PortExposureFilter = 'all' | 'public' | 'local'

export interface PortMappingFilterOptions {
  query?: string
  exposure?: PortExposureFilter
  runningOnly?: boolean
  nodeId?: string
}

export interface PortMapSummary {
  total: number
  uniquePorts: number
  publicCount: number
  conflictCount: number
}

export interface FindNextFreePortOptions {
  nodeId?: string
  protocol?: string
}

const MIN_PORT = 1
const MAX_PORT = 65535

export function filterPortMappings(
  items: readonly PortMapping[],
  options: PortMappingFilterOptions = {},
): PortMapping[] {
  const query = (options.query ?? '').trim().toLowerCase()
  const exposure = options.exposure ?? 'all'
  return items.filter((item) => {
    if (exposure === 'public' && !item.public) return false
    if (exposure === 'local' && item.public) return false
    if (options.runningOnly && item.container_state !== 'running') return false
    if (options.nodeId && item.node_id !== options.nodeId) return false
    if (!query) return true
    const searchable = [
      String(item.host_port),
      String(item.container_port),
      item.container_name,
      item.container_id,
      item.image,
      item.host_ip,
      item.protocol,
      item.node_name,
    ]
    return searchable.some(value => value.toLowerCase().includes(query))
  })
}

export function portConflictKey(item: PortMapping): string {
  return `${item.node_id}|${item.host_port}|${item.protocol.toLowerCase()}`
}

export function findPortConflictKeys(items: readonly PortMapping[]): Set<string> {
  const containersByKey = new Map<string, Set<string>>()
  for (const item of items) {
    const key = portConflictKey(item)
    const containers = containersByKey.get(key)
    if (containers) containers.add(item.container_id)
    else containersByKey.set(key, new Set([item.container_id]))
  }
  const conflicts = new Set<string>()
  for (const [key, containers] of containersByKey) {
    if (containers.size >= 2) conflicts.add(key)
  }
  return conflicts
}

export function findNextFreePort(
  items: readonly PortMapping[],
  startPort: number,
  options: FindNextFreePortOptions = {},
): number | null {
  if (!Number.isInteger(startPort) || startPort < MIN_PORT || startPort > MAX_PORT) return null
  const nodeId = options.nodeId
  const protocol = options.protocol && options.protocol.toLowerCase() !== 'all'
    ? options.protocol.toLowerCase()
    : undefined

  const occupied = new Set<number>()
  for (const item of items) {
    if (nodeId !== undefined && item.node_id !== nodeId) continue
    if (protocol && item.protocol.toLowerCase() !== protocol) continue
    occupied.add(item.host_port)
  }

  for (let port = startPort; port <= MAX_PORT; port += 1) {
    if (!occupied.has(port)) return port
  }
  return null
}

export function summarizePortMap(items: readonly PortMapping[]): PortMapSummary {
  return {
    total: items.length,
    uniquePorts: new Set(items.map(item => item.host_port)).size,
    publicCount: items.filter(item => item.public).length,
    conflictCount: findPortConflictKeys(items).size,
  }
}
