import type { ContainerInfo, ContainerOverview } from './types'

export type ContainerRow = ContainerInfo & { nodeId: string; nodeName: string }

export function containerRowKey(nodeId: string, id: string) {
  return JSON.stringify([nodeId, id])
}

export function overviewRows(overview: ContainerOverview): ContainerRow[] {
  const masterId = overview.nodes.find(node => node.mode === 'master')?.node_id
  return overview.containers.map(row => ({
    ...row,
    nodeId: row.node_id === masterId ? '' : row.node_id,
    nodeName: row.node_name || row.node_id,
  }))
}

export function filterContainerRows<T extends ContainerInfo>(rows: T[], filters: {
  keyword: string
  status: string
  image: string | null
  includeRow: (row: T) => boolean
}): T[] {
  const keyword = filters.keyword.trim().toLowerCase()
  return rows.filter(row =>
    filters.includeRow(row)
    && (filters.status === 'all' || row.state === filters.status)
    && (filters.image === null || row.image === filters.image)
    && (!keyword || [row.name, row.id, row.image].some(value => value.toLowerCase().includes(keyword))),
  )
}
