export interface VolumeInfo {
  name: string
  driver: string
  mountpoint: string
  scope: string
  created: string
  labels: Record<string, string>
  usageData?: {
    size: number
    refCount: number
  }
  containers: string[]
  container_count: number
  in_use: boolean
}

export interface CreateVolumeRequest {
  name: string
  driver?: string
  driverOpts?: Record<string, string>
  labels?: Record<string, string>
}

export interface VolumePruneResult {
  volumesDeleted: string[]
  spaceReclaimed: number
}
