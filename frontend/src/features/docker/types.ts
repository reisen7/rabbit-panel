export interface DockerConfig {
  registryMirrors: string[]
  insecureRegistries: string[]
  ipv6: boolean
  fixedCidrV6?: string
  logDriver: string
  logOpts: Record<string, string>
  iptables: boolean
  liveRestore: boolean
  cgroupDriver: 'cgroupfs' | 'systemd'
  dataRoot?: string
  storageDriver?: string
}

export interface DockerInfo {
  serverVersion: string
  apiVersion: string
  os: string
  arch: string
  kernelVersion: string
  operatingSystem: string
  containers: number
  containersRunning: number
  containersPaused: number
  containersStopped: number
  images: number
  driver: string
  dockerRootDir: string
  memoryLimit: boolean
  swapLimit: boolean
  cpuCfsPeriod: boolean
  cpuCfsQuota: boolean
}
