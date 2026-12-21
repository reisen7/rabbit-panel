import type { ContainerConfig, ContainerChanges, ContainerConfigRequest, RecreationCheckInput } from './types'

export const fieldLabels = {
  name: 'container.containerName', image: 'container.image', hostname: 'config.hostname',
  network: 'config.networkMode', ports: 'container.ports', volumes: 'container.volumes',
  env: 'container.envVars', memory: 'config.memory', cpus: 'config.cpus', restart: 'container.restartPolicy',
  privileged: 'config.privileged', user: 'config.user', capAdd: 'config.capAdd', capDrop: 'config.capDrop',
  entrypoint: 'config.entrypoint', cmd: 'config.cmd', workingDir: 'config.workingDir',
} satisfies Record<keyof ContainerChanges, string>

type Field = keyof ContainerChanges
type EditableValues = Required<ContainerChanges>
type EditorSnapshot = Pick<ContainerConfig,
  Exclude<Field, 'network'> | 'networkMode' | 'fullId' | 'revision' | 'isSelf' | 'autoRemove' | 'has_healthcheck'
>
const fields = Object.keys(fieldLabels) as Field[]
const liveFields = new Set<Field>(['name', 'memory', 'cpus', 'restart'])
const minimumMemoryMiB = 6

export function planChanges(original: EditorSnapshot, draft: ConfigDraft) {
  const before = editableValues(original)
  const { values: after, invalidArguments } = normalizeDraft(draft)
  const changedFields = fields.filter(field => JSON.stringify(before[field]) !== JSON.stringify(after[field]))
  const changes: ContainerChanges = Object.fromEntries(changedFields.map(field => [field, after[field]]))
  const recreate = requiresRecreation(changes)
  const error = invalidArguments ? 'invalidArgs' : validateChanges(draft, changes)
  const blocked = !original.revision || (recreate && (original.isSelf || original.autoRemove))
  const rows = previewChanges(changedFields, before, after)
  return { changes, recreate, rows, blocked, error }
}

export type ConfigPlan = ReturnType<typeof planChanges>

export const recreationCheckLimits = {
  health_timeout_seconds: { recommended: 60, max: 120, presets: [30, 60, 120] },
  stability_seconds: { recommended: 3, max: 60, presets: [3, 10, 30] },
}

export function parseRecreationCheckSeconds(
  field: keyof typeof recreationCheckLimits,
  input: string | number,
): number | null {
  const seconds = Number(input)
  if (!Number.isInteger(seconds) || seconds < 1 || seconds > recreationCheckLimits[field].max) return null
  return seconds
}

export function makeRecreationCheck(hasHealthcheck: boolean, input: string | number): RecreationCheckInput | null {
  const field = hasHealthcheck ? 'health_timeout_seconds' : 'stability_seconds'
  const seconds = parseRecreationCheckSeconds(field, input)
  if (seconds === null) return null
  return hasHealthcheck ? { health_timeout_seconds: seconds } : { stability_seconds: seconds }
}

export function makeImageRecreationChecks(healthInput: string | number, stabilityInput: string | number): RecreationCheckInput | null {
  const healthTimeout = parseRecreationCheckSeconds('health_timeout_seconds', healthInput)
  const stability = parseRecreationCheckSeconds('stability_seconds', stabilityInput)
  if (healthTimeout === null || stability === null) return null
  return { health_timeout_seconds: healthTimeout, stability_seconds: stability }
}

export function buildSaveRequest(original: EditorSnapshot, plan: ConfigPlan, check?: RecreationCheckInput): ContainerConfigRequest {
  // Older Workers reject unknown fields, so omit the checks until they report capability.
  const checks = plan.recreate && typeof original.has_healthcheck === 'boolean' ? check : undefined
  return {
    container_id: original.fullId,
    revision: original.revision,
    changes: plan.changes,
    confirm_recreate: plan.recreate,
    ...(checks ? compactRecreationChecks(checks) : undefined),
  }
}

function compactRecreationChecks(check: RecreationCheckInput): RecreationCheckInput {
  return {
    ...(check.health_timeout_seconds !== undefined ? { health_timeout_seconds: check.health_timeout_seconds } : {}),
    ...(check.stability_seconds !== undefined ? { stability_seconds: check.stability_seconds } : {}),
  }
}

function requiresRecreation(changes: ContainerChanges) {
  // Docker ignores zero in live updates. The server makes the final decision.
  const removesLimit = changes.memory === 0 || changes.cpus === 0
  return removesLimit || fields.some(field => changes[field] !== undefined && !liveFields.has(field))
}

function editableValues(config: EditorSnapshot): EditableValues {
  return {
    name: config.name, image: config.image, hostname: config.hostname,
    network: config.networkMode || 'default',
    // Keep the same key order as normalizeDraft, regardless of Docker's JSON order.
    ports: (config.ports ?? []).map(({ host, hostIP, container }) => ({ host, hostIP, container })),
    volumes: config.volumes ?? [], env: config.env ?? [],
    memory: config.memory, cpus: config.cpus, restart: config.restart || 'no',
    privileged: config.privileged, user: config.user,
    capAdd: config.capAdd ?? [], capDrop: config.capDrop ?? [],
    entrypoint: config.entrypoint ?? [], cmd: config.cmd ?? [], workingDir: config.workingDir,
  }
}

export function makeDraft(config: EditorSnapshot) {
  const values = editableValues(config)
  return {
    ...values,
    ports: values.ports.map(port => {
      const [container, protocol = 'tcp'] = port.container.split('/')
      return { ...port, container: container ?? '', protocol }
    }),
    env: values.env.map(variable => ({ ...variable })),
    volumes: values.volumes.map(volume => ({ ...volume })),
    capAdd: values.capAdd.join(', '),
    capDrop: values.capDrop.join(', '),
    entrypoint: JSON.stringify(values.entrypoint),
    cmd: JSON.stringify(values.cmd),
  }
}

export type ConfigDraft = ReturnType<typeof makeDraft>

function normalizeDraft(draft: ConfigDraft) {
  const cmd = parseArguments(draft.cmd)
  const entrypoint = parseArguments(draft.entrypoint)
  const values: EditableValues = {
    ...draft,
    name: draft.name.trim(), image: draft.image.trim(), network: draft.network.trim(),
    memory: Number(draft.memory), cpus: Number(draft.cpus),
    cmd: cmd ?? [], entrypoint: entrypoint ?? [],
    capAdd: parseCapabilities(draft.capAdd), capDrop: parseCapabilities(draft.capDrop),
    ports: draft.ports.map(({ host, hostIP, container, protocol }) => ({
      host, hostIP, container: container + '/' + protocol,
    })),
  }
  return { values, invalidArguments: cmd === null || entrypoint === null }
}

function parseArguments(text: string): string[] | null {
  try {
    const args: unknown = JSON.parse(text)
    return Array.isArray(args) && args.every(arg => typeof arg === 'string') ? args : null
  } catch { return null }
}

function parseCapabilities(text: string) {
  return text.split(',').map(capability => capability.trim()).filter(Boolean)
}

export function mergeEnv(env: ConfigDraft['env'], text: string) {
  const merged = env.map(variable => ({ ...variable }))
  for (const line of text.split(/\r?\n/)) {
    if (!line.trim() || line.trimStart().startsWith('#')) continue
    const separator = line.indexOf('=')
    const key = line.slice(0, separator).trim()
    if (separator < 1 || !key) return null
    const value = line.slice(separator + 1)
    const existing = merged.find(variable => variable.key === key)
    if (existing) existing.value = value
    else merged.push({ key, value })
  }
  return merged
}

function validateChanges(draft: ConfigDraft, changes: ContainerChanges) {
  if (changes.name !== undefined && !/^[a-zA-Z0-9][a-zA-Z0-9_.-]+$/.test(changes.name)) return 'invalidName'
  if (!draft.image.trim() || !draft.network.trim()) return 'required'
  if (changes.network !== undefined || changes.ports) {
    const networkError = validateNetwork(draft)
    if (networkError) return networkError
  }
  if (changes.volumes && !validVolumes(changes.volumes)) return 'invalidVolume'
  if (changes.env && !validEnvironment(changes.env)) return 'invalidEnv'
  if (!validResources(draft, changes)) return 'invalidResource'
  if (changes.workingDir && !changes.workingDir.startsWith('/')) return 'invalidDir'
  return ''
}

const unique = (items: string[]) => new Set(items).size === items.length
const validPort = (port: string) => /^\d+$/.test(port) && Number(port) > 0 && Number(port) <= 65535

function validateNetwork({ network, ports }: ConfigDraft) {
  if (ports.length && /^(host$|none$|container:)/.test(network.trim())) return 'noPorts'
  const invalidPort = ports.some(port => !validPort(port.container) || (port.host && !validPort(port.host)))
  if (invalidPort || !unique(ports.map(port => JSON.stringify(port)))) return 'invalidPort'
  return ''
}

function validVolumes(volumes: EditableValues['volumes']) {
  return unique(volumes.map(volume => volume.container)) &&
    volumes.every(({ host, container }) => host.trim() && !host.includes(':') &&
      container.startsWith('/') && container !== '/')
}

function validEnvironment(env: EditableValues['env']) {
  const keys = env.map(variable => variable.key)
  return unique(keys) && keys.every(key => key.trim() && !/[=\r\n]/.test(key))
}

function validResources(draft: ConfigDraft, { memory }: ContainerChanges) {
  // An empty number input is not an explicit request to remove the limit.
  if (String(draft.memory) === '' || String(draft.cpus) === '') return false
  if (memory !== undefined && (!Number.isSafeInteger(memory) || (memory !== 0 && memory < minimumMemoryMiB))) return false
  return Number.isFinite(Number(draft.cpus)) && Number(draft.cpus) >= 0
}

function previewChanges(changedFields: Field[], before: EditableValues, after: EditableValues) {
  return changedFields.map(key => ({
    key, label: fieldLabels[key],
    before: describeValue(before, key, after),
    after: describeValue(after, key, before),
  }))
}

function describeValue(values: EditableValues, key: Field, other: EditableValues) {
  switch (key) {
    case 'env': {
      // Only changed keys, never environment values, belong in the review dialog.
      const compared = new Map(other.env.map(variable => [variable.key, variable.value]))
      return values.env.filter(variable => compared.get(variable.key) !== variable.value)
        .map(variable => variable.key + (compared.has(variable.key) ? ' •••' : '')).join(', ')
    }
    case 'ports': return values.ports.map(port => (port.hostIP || '*') + ':' + (port.host || '*') + ' → ' + port.container).join('\n')
    case 'volumes': return values.volumes.map(volume => volume.host + ' → ' + volume.container + ' (' + volume.mode + ')').join('\n')
    case 'entrypoint': case 'cmd': return JSON.stringify(values[key])
    case 'memory': return values.memory + ' MiB'
    default: return String(values[key])
  }
}
