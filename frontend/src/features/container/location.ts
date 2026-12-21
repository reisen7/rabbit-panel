import type { LocationQuery, RouteLocationRaw } from 'vue-router'
import type { NodeInfo } from '@/features/node/types'
import type { ContainerInfo } from './types'

type ContainerLocationAction = 'locate' | 'logs' | 'terminal' | 'files'
const locationKeys = ['action', 'node', 'container', 'name'] as const

export function parseContainerLocation(query: LocationQuery): {
  action: ContainerLocationAction
  id: string
  name: string
  node: string | null
} | null {
  const text = (key: typeof locationKeys[number]) => {
    const value = query[key]
    return typeof value === 'string' ? value.trim() : ''
  }
  const action = text('action')
  if (action !== 'locate' && action !== 'logs' && action !== 'terminal' && action !== 'files') return null
  const id = text('container')
  const name = text('name')
  if (!id && !name) return null
  return { action, id, name, node: typeof query.node === 'string' ? text('node') : null }
}

export function withoutContainerLocation(query: LocationQuery): LocationQuery {
  const rest = { ...query }
  for (const key of locationKeys) delete rest[key]
  return rest
}

export function containerLocation(node: string, id: string, name: string, action: 'locate' | 'logs'): RouteLocationRaw {
  return { name: 'containers', query: { node, container: id || undefined, name: name || undefined, action } }
}

export function resolveContainerNode(nodes: NodeInfo[], requested: string) {
  const isMaster = requested === '' || requested.toLowerCase() === 'master'
  const node = isMaster ? nodes.find(item => item.mode === 'master') : nodes.find(item => item.id === requested)
  if (!node) return isMaster ? { nodeId: '', selectedId: '', available: true } : null
  return { nodeId: node.mode === 'master' ? '' : node.id, selectedId: node.id, available: node.status === 'online' }
}

export function findLocatedContainer<T extends ContainerInfo>(rows: T[], id: string, name: string, allowLegacyName: boolean): T | undefined {
  if (id) {
    const exact = rows.find(row => row.id === id)
    if (exact) return exact
    const prefix = rows.filter(row => row.id.startsWith(id) || (row.id.length === 12 && id.startsWith(row.id)))
    if (prefix.length) return prefix.length === 1 ? prefix[0] : undefined
  }
  const candidate = (name || (allowLegacyName ? id : '')).replace(/^\//, '')
  const matches = candidate ? rows.filter(row => row.name === candidate) : []
  return matches.length === 1 ? matches[0] : undefined
}

export type ContainerDialogAction = Exclude<ContainerLocationAction, 'locate'> | 'config'
