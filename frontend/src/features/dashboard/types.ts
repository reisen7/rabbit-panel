export interface SystemStats {
  cpu: number
  memory: number
  memoryUsed: number  // 已用内存 (KB)
  memoryTotal: number // 总内存 (KB)
  disk: number
  diskUsed: number    // 已用磁盘 (KB)
  diskTotal: number   // 总磁盘 (KB)
  time: string
}
