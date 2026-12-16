export interface NodeInfo {
  id: string
  name: string
  address: string
  mode: 'master' | 'worker'
  status: 'online' | 'offline' | 'error'
  cpu: number
  memory: number
  disk: number
  containers: number
  last_seen: string
  labels: Record<string, string>
}
