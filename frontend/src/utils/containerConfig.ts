import type { ContainerConfig, ContainerChanges } from '@/types'

export const fieldLabels = {
  name: 'container.containerName', image: 'container.image', hostname: 'config.hostname',
  network: 'config.networkMode', ports: 'container.ports', volumes: 'container.volumes',
  env: 'container.envVars', memory: 'config.memory', cpus: 'config.cpus', restart: 'container.restartPolicy',
  privileged: 'config.privileged', user: 'config.user', capAdd: 'config.capAdd', capDrop: 'config.capDrop',
  entrypoint: 'config.entrypoint', cmd: 'config.cmd', workingDir: 'config.workingDir',
} satisfies Record<keyof ContainerChanges, string>
type Field = keyof ContainerChanges
type Values = Required<ContainerChanges>
const fields = Object.keys(fieldLabels) as Field[]

function values(c: ContainerConfig): Values {
  return {
    name: c.name, image: c.image, hostname: c.hostname, network: c.networkMode || 'default',
    ports: c.ports ?? [], volumes: c.volumes ?? [], env: c.env ?? [],
    memory: c.memory, cpus: c.cpus, restart: c.restart || 'no',
    privileged: c.privileged, user: c.user, capAdd: c.capAdd ?? [], capDrop: c.capDrop ?? [],
    entrypoint: c.entrypoint ?? [], cmd: c.cmd ?? [], workingDir: c.workingDir,
  }
}

export function makeDraft(c: ContainerConfig) {
  const v = values(c)
  return {
    ...v,
    ports: v.ports.map(p => {
      const [container, protocol = 'tcp'] = p.container.split('/')
      return { ...p, container: container ?? '', protocol }
    }),
    env: v.env.map(e => ({ ...e })),
    volumes: v.volumes.map(m => ({ ...m })),
    capAdd: v.capAdd.join(', '), capDrop: v.capDrop.join(', '),
    entrypoint: JSON.stringify(v.entrypoint), cmd: JSON.stringify(v.cmd),
  }
}
export type ConfigDraft = ReturnType<typeof makeDraft>

export function mergeEnv(env: ConfigDraft['env'], text: string) {
  const merged = env.map(e => ({ ...e }))
  for (const line of text.split(/\r?\n/)) {
    if (!line.trim() || line.trimStart().startsWith('#')) continue
    const i = line.indexOf('=')
    const key = line.slice(0, i).trim()
    if (i < 1 || !key) return null
    const value = line.slice(i + 1)
    const existing = merged.find(e => e.key === key)
    if (existing) existing.value = value
    else merged.push({ key, value })
  }
  return merged
}

function args(text: string): string[] | null {
  try {
    const arr = JSON.parse(text)
    return Array.isArray(arr) && arr.every(v => typeof v === 'string') ? arr : null
  } catch { return null }
}
const caps = (s: string) => s.split(',').map(v => v.trim()).filter(Boolean)
const validPort = (s: string) => /^\d+$/.test(s) && Number(s) > 0 && Number(s) <= 65535
const unique = (items: string[]) => new Set(items).size === items.length

function validate(d: ConfigDraft, p: ContainerChanges) {
  if (p.name !== undefined && !/^[a-zA-Z0-9][a-zA-Z0-9_.-]+$/.test(d.name.trim())) return 'invalidName'
  if (!d.image.trim() || !d.network.trim()) return 'required'
  if (p.network !== undefined || p.ports) {
    if (d.ports.length && /^(host$|none$|container:)/.test(d.network.trim())) return 'noPorts'
    if (d.ports.some(r => !validPort(r.container) || (r.host && !validPort(r.host))) ||
      !unique(d.ports.map(r => JSON.stringify(r)))) return 'invalidPort'
  }
  if (p.volumes && (!unique(d.volumes.map(r => r.container)) || d.volumes.some(r =>
    !r.host.trim() || !r.container.startsWith('/') || r.container === '/' || r.host.includes(':')))) return 'invalidVolume'
  if (p.env && (d.env.some(e => !e.key.trim() || /[=\r\n]/.test(e.key)) || !unique(d.env.map(e => e.key)))) return 'invalidEnv'
  if (String(d.memory) === '' || String(d.cpus) === '' ||
    (p.memory !== undefined && (!Number.isSafeInteger(p.memory) || (p.memory !== 0 && p.memory < 6))) ||
    !Number.isFinite(Number(d.cpus)) || Number(d.cpus) < 0) return 'invalidResource'
  if (p.workingDir && !p.workingDir.startsWith('/')) return 'invalidDir'
  return ''
}

export function planChanges(c: ContainerConfig, d: ConfigDraft) {
  const before = values(c)
  const cmd = args(d.cmd)
  const entrypoint = args(d.entrypoint)
  const after: Values = {
    ...d, name: d.name.trim(), image: d.image.trim(), network: d.network.trim(),
    memory: Number(d.memory), cpus: Number(d.cpus),
    cmd: cmd ?? [], entrypoint: entrypoint ?? [], capAdd: caps(d.capAdd), capDrop: caps(d.capDrop),
    ports: d.ports.map(({ host, hostIP, container, protocol }) => ({
      host, hostIP, container: container + '/' + protocol,
    })),
  }
  // Compare port fields in a stable order, independent of the API JSON key order.
  before.ports = before.ports.map(({ host, hostIP, container }) => ({ host, hostIP, container }))
  const keys = fields.filter(k => JSON.stringify(before[k]) !== JSON.stringify(after[k]))
  const changes: ContainerChanges = Object.fromEntries(keys.map(k => [k, after[k]]))
  const recreate = keys.some(k => !['name', 'memory', 'cpus', 'restart'].includes(k)) ||
    changes.memory === 0 || changes.cpus === 0
  const error = !cmd || !entrypoint ? 'invalidArgs' : validate(d, changes)
  const blocked = !c.revision || (recreate && (c.isSelf || c.autoRemove))
  const rows = keys.map(key => ({
    key, label: fieldLabels[key], before: describe(before, key, after), after: describe(after, key, before),
  }))
  return { changes, recreate, rows, blocked, error }
}

function describe(v: Values, key: Field, other: Values) {
  switch (key) {
    case 'env': {
      const compared = new Map(other.env.map(e => [e.key, e.value]))
      return v.env.filter(e => compared.get(e.key) !== e.value)
        .map(e => e.key + (compared.has(e.key) ? ' •••' : '')).join(', ')
    }
    case 'ports': return v.ports.map(p => (p.hostIP || '*') + ':' + (p.host || '*') + ' → ' + p.container).join('\n')
    case 'volumes': return v.volumes.map(m => m.host + ' → ' + m.container + ' (' + m.mode + ')').join('\n')
    case 'entrypoint': case 'cmd': return JSON.stringify(v[key])
    case 'memory': return v.memory + ' MiB'
    default: return String(v[key])
  }
}
