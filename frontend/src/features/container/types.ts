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

export interface ContainerConfig {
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
  volumes: Array<{ host: string; container: string }>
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
