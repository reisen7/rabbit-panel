import request from '@/utils/request'

export interface AuditLogRecord {
  id: number
  actor: string
  source: string
  node_id: string
  resource: string
  target: string
  action: string
  status: 'success' | 'failed'
  detail?: string
  created_at: string
}

export interface AuditLogFilter {
  limit?: number
  resource?: string
  status?: string
  q?: string
}

export const auditApi = {
  async list(filter: AuditLogFilter = {}): Promise<AuditLogRecord[]> {
    const params: Record<string, string | number> = { _t: Date.now() }
    if (filter.limit) params.limit = filter.limit
    if (filter.resource && filter.resource !== 'all') params.resource = filter.resource
    if (filter.status && filter.status !== 'all') params.status = filter.status
    if (filter.q?.trim()) params.q = filter.q.trim()
    const { data } = await request.get<AuditLogRecord[]>('/audit/logs', { params })
    return Array.isArray(data) ? data : []
  },

  async clear(): Promise<void> {
    await request.delete('/audit/logs')
  },
}
