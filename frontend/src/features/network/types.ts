export interface NetworkInfo {
  id: string
  name: string
  driver: string
  scope: string
  ipam?: string
  subnet?: string
  gateway?: string
  containers: string[]
  container_count: number
  in_use: boolean
  internal: boolean
  created: string
}

export interface NetworkDetail extends NetworkInfo {
  gateway: string
  subnet: string
  connectedContainers: Array<{
    id: string
    name: string
    ipAddress: string
    macAddress: string
  }>
}

export interface NetworkPruneResult {
  networksDeleted: string[]
}
