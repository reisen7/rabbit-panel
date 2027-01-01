export interface ContainerInfo {
  id: string
  name: string
  image: string
  status: string
  ports: string
  memory: string
  created: string
  state: 'running' | 'exited' | 'paused' | 'created' | 'dead' | 'restarting' | 'removing'
}

export interface ContainerPruneResult {
  containersDeleted: string[]
  spaceReclaimed: number
}

export interface ContainerProcesses {
  titles: string[]
  processes: string[][]
}

export interface ClusterContainer extends ContainerInfo {
  node_id: string
  node_name: string
}

export interface ContainerNodeMetadata {
  node_id: string
  node_name: string
  mode: 'master' | 'worker'
  status: 'online' | 'offline' | 'error'
  docker_healthy: boolean
  docker_error: string
  error: string
  container_count: number
}

export interface ContainerOverview {
  containers: ClusterContainer[]
  nodes: ContainerNodeMetadata[]
}

export interface PortMapping {
  node_id: string
  node_name: string
  container_id: string
  container_name: string
  container_state: string
  image: string
  host_ip: string
  host_port: number
  container_port: number
  protocol: string
  public: boolean
}

export interface PortMapResponse {
  ports: PortMapping[]
  nodes?: ContainerNodeMetadata[]
}

/** Additive inspect data for exporting a container; mirrors backend/model/container/export.go. */
export interface ContainerExportDetails {
  devices: Array<{ hostPath: string; containerPath: string; permissions: string }>
  networks: Array<{ name: string; aliases: string[]; ipv4Address?: string; ipv6Address?: string }>
  mounts: Array<{
    type: string
    source: string
    target: string
    readOnly: boolean
    propagation?: string
    selinux?: string
    noCopy?: boolean
  }>
  /** null = no healthcheck configured; test ["NONE"] = explicitly disabled. */
  healthcheck: {
    test: string[]
    interval?: string
    timeout?: string
    startPeriod?: string
    startInterval?: string
    retries?: number
  } | null
  exposedPorts: string[]
  publishAllPorts: boolean
  /** Decimal strings so int64 values keep precision; swap "-1" means unlimited. */
  memoryBytes: string
  memorySwapBytes: string
  memoryReservationBytes: string
  volumesFrom: string[]
  tmpfs: Record<string, string>
  warnings?: string[]
}

export interface ContainerConfig {
  /** Missing on Workers that predate the export feature. */
  exportDetails?: ContainerExportDetails
  revision: string
  isSelf: boolean
  autoRemove: boolean
  id: string
  fullId: string
  name: string
  image: string
  imageId: string
  created: string
  started: string
  finished: string
  state: string
  running: boolean
  has_healthcheck?: boolean
  oomKilled?: boolean
  restartCount?: number
  paused: boolean
  pid: number
  exitCode: number
  platform: string
  hostname: string
  domainname: string
  networkMode: string
  ports: Array<{ host: string; container: string; hostIP: string }>
  dns: string[]
  dnsSearch: string[]
  extraHosts: string[]
  macAddress: string
  ipAddress: string
  gateway: string
  volumes: Array<{ host: string; container: string; mode: string; original?: string }>
  workingDir: string
  readOnly: boolean
  env: Array<{ key: string; value: string }>
  cmd: string[] | null
  entrypoint: string[] | null
  user: string
  tty: boolean
  stdin: boolean
  restart: string
  restartMaxRetry: number
  memory: number
  memorySwap: number
  memoryRes: number
  cpus: number
  cpuShares: number
  cpusetCpus: string
  cpusetMems: string
  cpuPeriod: number
  cpuQuota: number
  pidsLimit: number
  oomKillDisable: boolean
  privileged: boolean
  capAdd: string[] | null
  capDrop: string[] | null
  securityOpt: string[]
  labels: Record<string, string>
  logDriver: string
  logOptions: Record<string, string>
}

export interface ContainerStats {
  cpu_percent: number
  cpu_cores: number
  memory_usage: number
  memory_limit: number
  memory_percent: number
  has_memory_limit: boolean  // 是否设置了内存限制
  network_rx: number
  network_tx: number
  block_read: number
  block_write: number
  pids: number
}

export interface CreateContainerRequest {
  image: string
  name: string
  restart: string
  network: string
  ports: Array<{ host: string; container: string }>
  env: Array<{ key: string; value: string }>
  volumes: Array<{ host: string; container: string; readOnly?: boolean }>
}

export type ContainerChanges = Partial<Pick<ContainerConfig,
  'name' | 'image' | 'hostname' | 'ports' | 'volumes' | 'env' | 'memory' | 'cpus' | 'restart'
  | 'user' | 'privileged' | 'workingDir'
> & {
  network: string
  // Inspect can return null. A patch uses omission to preserve and [] to clear.
  capAdd: string[]
  capDrop: string[]
  cmd: string[]
  entrypoint: string[]
}>

export interface RecreationCheckInput {
  stability_seconds?: number
  health_timeout_seconds?: number
}

export type ContainerConfigRequest = {
  container_id: string
  revision: string
  changes: ContainerChanges
  confirm_recreate: boolean
} & Partial<RecreationCheckInput>

export type ContainerUpdateStatus = 'update_available' | 'up_to_date' | 'skipped' | 'error'

export interface ContainerUpdateItem {
  containerId: string
  containerName: string
  image: string
  status: ContainerUpdateStatus
  reason?: string
  localDigest?: string
  remoteDigest?: string
  isSelf?: boolean
  error?: string
  checkedAt: string
}

export interface ContainerUpdatesSummary {
  updateAvailable: number
  upToDate: number
  skipped: number
  failed: number
}

export interface ContainerUpdatesResponse {
  items: ContainerUpdateItem[]
  checkedAt: string
  summary: ContainerUpdatesSummary
}

export interface ContainerUpgradeResult {
  status: 'success' | 'up_to_date'
  containerId: string
  recreated: boolean
  updated: boolean
  warning?: string
}
