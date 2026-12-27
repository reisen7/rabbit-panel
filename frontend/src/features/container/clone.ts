import type { ContainerCreateForm } from './createStore'
import type { ContainerConfig, ContainerExportDetails } from './types'

type CloneEnvEntry = { key: string; value: string } | string
type CloneMountEntry = {
  type?: string
  source?: string
  host?: string
  destination?: string
  target?: string
  container?: string
  readOnly?: boolean
  rw?: boolean
  mode?: string
}
type CloneNetworkEntry = string | { name?: string }

export type ContainerInspect = Omit<ContainerConfig, 'env' | 'exportDetails'> & {
  restartPolicy?: string
  networks?: CloneNetworkEntry[] | string
  mounts?: CloneMountEntry[]
  env?: CloneEnvEntry[]
  exportDetails?: (ContainerExportDetails & {
    restartPolicy?: string
    networkMode?: string
  }) | undefined
}

export interface ContainerCloneResult {
  form: ContainerCreateForm
  clearedHostPortsCount: number
}

const restartPolicies = new Set(['no', 'always', 'unless-stopped', 'on-failure'])

function firstNonEmpty(values: Array<string | undefined>): string {
  for (const value of values) {
    if (typeof value === 'string' && value.trim()) return value.trim()
  }
  return ''
}

export function buildCloneName(originalName: string): string {
  const name = originalName.trim().replace(/^\/+/, '').trim()
  if (!name) return ''
  const numbered = /^(.*)-copy-(\d+)$/.exec(name)
  if (numbered) return `${numbered[1]}-copy-${Number(numbered[2]) + 1}`
  if (name.endsWith('-copy')) return `${name}-2`
  return `${name}-copy`
}

function resolveRestartPolicy(inspect: ContainerInspect): string {
  const raw = inspect.restartPolicy ?? inspect.exportDetails?.restartPolicy ?? inspect.restart
  return raw && restartPolicies.has(raw) ? raw : 'no'
}

function networkName(entry: CloneNetworkEntry | undefined): string {
  if (typeof entry === 'string') return entry.trim()
  if (entry && typeof entry.name === 'string') return entry.name.trim()
  return ''
}

function isUsableNetwork(name: string): boolean {
  return !!name && name !== 'default'
}

function resolveNetwork(inspect: ContainerInspect): string {
  const topLevel = Array.isArray(inspect.networks)
    ? inspect.networks.map(networkName).find(isUsableNetwork)
    : typeof inspect.networks === 'string' ? inspect.networks.trim() : ''
  if (topLevel && isUsableNetwork(topLevel)) return topLevel

  const mode = firstNonEmpty([inspect.exportDetails?.networkMode, inspect.networkMode])
  if (isUsableNetwork(mode)) return mode

  const detail = (inspect.exportDetails?.networks ?? []).map(networkName).find(isUsableNetwork)
  return detail || 'bridge'
}

function mapPorts(inspect: ContainerInspect): Pick<ContainerCreateForm, 'ports'> & { clearedHostPortsCount: number } {
  const ports: ContainerCreateForm['ports'] = []
  const seen = new Set<string>()
  let clearedHostPortsCount = 0
  for (const port of inspect.ports ?? []) {
    const container = (port?.container ?? '').trim()
    if (!container) continue
    const key = container.toLowerCase()
    if (seen.has(key)) continue
    seen.add(key)
    if ((port?.host ?? '').trim()) clearedHostPortsCount++
    ports.push({ host: '', container })
  }
  return { ports, clearedHostPortsCount }
}

function mountType(entry: CloneMountEntry): string {
  return typeof entry.type === 'string' ? entry.type.trim().toLowerCase() : ''
}

function isReadOnlyMount(entry: CloneMountEntry): boolean {
  if (entry.readOnly === true || entry.rw === false) return true
  if (typeof entry.mode === 'string') {
    const parts = entry.mode.split(',').map((part) => part.trim().toLowerCase())
    if (parts.includes('ro')) return true
  }
  return false
}

function mapVolumes(inspect: ContainerInspect): ContainerCreateForm['volumes'] {
  const volumes: ContainerCreateForm['volumes'] = []
  const seen = new Map<string, number>()
  const mounts: CloneMountEntry[] = [
    ...(inspect.mounts ?? []),
    ...(inspect.exportDetails?.mounts ?? []),
    ...(inspect.volumes ?? []),
  ]
  for (const mount of mounts) {
    if (!mount) continue
    const type = mountType(mount)
    if (type && type !== 'bind' && type !== 'volume') continue
    const host = firstNonEmpty([mount.source, mount.host])
    const container = firstNonEmpty([mount.destination, mount.target, mount.container])
    if (!host || !container) continue
    const readOnly = isReadOnlyMount(mount)
    const key = `${host}\0${container}`
    const existingIndex = seen.get(key)
    if (existingIndex !== undefined) {
      if (readOnly) volumes[existingIndex]!.readOnly = true
      continue
    }
    seen.set(key, volumes.length)
    volumes.push(readOnly ? { host, container, readOnly: true } : { host, container })
  }
  return volumes
}

function mapEnvs(inspect: ContainerInspect): ContainerCreateForm['envs'] {
  const envs: ContainerCreateForm['envs'] = []
  for (const entry of inspect.env ?? []) {
    let key = ''
    let value = ''
    if (typeof entry === 'string') {
      const separator = entry.indexOf('=')
      if (separator === -1) {
        key = entry
      } else {
        key = entry.slice(0, separator)
        value = entry.slice(separator + 1)
      }
    } else if (entry && typeof entry === 'object') {
      key = typeof entry.key === 'string' ? entry.key : ''
      value = typeof entry.value === 'string' ? entry.value : String(entry.value ?? '')
    }
    if (!key) continue
    envs.push({ key, value })
  }
  return envs
}

export function buildCloneFormFromInspect(inspect: ContainerInspect): ContainerCloneResult {
  const { ports, clearedHostPortsCount } = mapPorts(inspect)
  const form: ContainerCreateForm = {
    image: inspect.image || '',
    name: buildCloneName(inspect.name || ''),
    restart: resolveRestartPolicy(inspect),
    network: resolveNetwork(inspect),
    ports,
    volumes: mapVolumes(inspect),
    envs: mapEnvs(inspect),
  }
  return { form, clearedHostPortsCount }
}
