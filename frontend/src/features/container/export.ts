import { Document, Scalar, YAMLMap, YAMLSeq } from 'yaml'
import {
  isSecretPlaceholder, isSensitiveKey, isSensitiveValue,
  redactCliSecretArgs, redactCliSecretText, redactHttpSecrets,
} from '@/shared/sensitiveKeys'
import type { ContainerConfig, ContainerExportDetails } from './types'

export interface ContainerExportOptions {
  maskSensitiveEnv?: boolean
  includeInternalLabels?: boolean
}

export type ExportWarningCode =
  | 'legacyLimited' | 'externalResources' | 'containerNameConflict' | 'unsupportedMount'
  | 'healthcheckUnavailable' | 'unsupportedHealthcheck' | 'networkDependency' | 'unsupportedAutoRemove'
  | 'duplicateEnv' | 'emptyCmdNotExpressible' | 'multiNetworkRunLimited' | 'volumesFromExternal'

export interface ContainerExportResult {
  text: string
  maskedCount: number
  warnings: ExportWarningCode[]
}

type Warnings = Set<ExportWarningCode>
type Mount = ContainerExportDetails['mounts'][number]
type Healthcheck = ContainerExportDetails['healthcheck']

export function sanitizeServiceName(name: string): string {
  return name.replace(/^\/+/, '').toLowerCase()
    .replace(/[^a-z0-9_.-]+/g, '-').replace(/^[^a-z0-9]+|[^a-z0-9]+$/g, '') || 'service'
}

export function quotePosix(value: string): string {
  if (value.includes('\0')) throw new Error('Shell arguments cannot contain NUL')
  return "'" + value.replace(/'/g, `'"'"'`) + "'"
}

export function escapeComposeValue(value: string): string {
  // ES2020 lacks replaceAll; a callback keeps both dollar signs literal.
  return value.replace(/\$/g, () => '$$')
}

const REDACTED_VALUE = '[REDACTED]'

function maskSecretAssignments(text: string): { text: string; maskedCount: number } {
  let maskedCount = 0
  const output = text.replace(
    /(^|[\s"'`(;&|])([A-Za-z_][A-Za-z0-9_.-]*)(=)("(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[^\s"'`;|&)]+)/g,
    (full, prefix: string, key: string, equals: string, rawValue: string) => {
      if (!isSensitiveKey(key)) return full
      const quote = rawValue[0] === '"' || rawValue[0] === "'" ? rawValue[0] : ''
      const inner = quote ? rawValue.slice(1, -1) : rawValue
      if (!inner || isSecretPlaceholder(inner)) return full
      maskedCount++
      return `${prefix}${key}${equals}${quote}${REDACTED_VALUE}${quote}`
    },
  )
  return { text: output, maskedCount }
}

function maskSecretText(text: string, enabled: boolean): { text: string; maskedCount: number } {
  if (!enabled || !text) return { text, maskedCount: 0 }
  const http = redactHttpSecrets(text)
  const cli = redactCliSecretText(http.text, REDACTED_VALUE)
  const assignments = maskSecretAssignments(cli.text)
  let maskedCount = http.maskedCount + cli.maskedCount + assignments.maskedCount
  let output = assignments.text
  if (isSensitiveValue(output)) {
    output = REDACTED_VALUE
    maskedCount++
  }
  return { text: output, maskedCount }
}

function maskCommandArgs(
  args: readonly string[] | null | undefined,
  enabled: boolean,
): { args: string[] | null; maskedCount: number } {
  if (args == null) return { args: null, maskedCount: 0 }
  if (!enabled) return { args: [...args], maskedCount: 0 }
  const cli = redactCliSecretArgs(args, REDACTED_VALUE)
  let maskedCount = cli.maskedCount
  const maskedArgs = cli.args.map((arg) => {
    const masked = maskSecretText(arg, enabled)
    maskedCount += masked.maskedCount
    return masked.text
  })
  return { args: maskedArgs, maskedCount }
}

function maskHealthcheck(health: Healthcheck, enabled: boolean): { health: Healthcheck; maskedCount: number } {
  if (!health) return { health, maskedCount: 0 }
  const rawTest: unknown = health.test
  if (typeof rawTest === 'string') {
    const masked = maskSecretText(rawTest, enabled)
    return {
      health: { ...health, test: masked.text as unknown as string[] },
      maskedCount: masked.maskedCount,
    }
  }
  const test = Array.isArray(rawTest) ? rawTest.map((item) => String(item)) : []
  const masked = maskCommandArgs(test, enabled)
  return {
    health: { ...health, test: masked.args ?? [] },
    maskedCount: masked.maskedCount,
  }
}

function normalizeEntries(config: ContainerConfig, options: ContainerExportOptions, warnings: Warnings) {
  let maskedCount = 0
  function mask(key: string, value: string): string {
    if (options.maskSensitiveEnv === false || isSecretPlaceholder(value)) return value
    if (isSensitiveKey(key) || isSensitiveValue(value)) {
      maskedCount++
      return REDACTED_VALUE
    }
    const redacted = maskSecretText(value, true)
    maskedCount += redacted.maskedCount
    return redacted.text
  }

  const env = new Map<string, string>()
  for (const { key, value } of config.env ?? []) {
    if (env.has(key)) warnings.add('duplicateEnv')
    env.set(key, value)
  }
  const environment = Array.from(env, ([key, value]) => `${key}=${mask(key, value)}`)
  const labels = new Map<string, string>()
  for (const [key, value] of Object.entries(config.labels ?? {})) {
    if (!options.includeInternalLabels && key.startsWith('com.docker.compose.')) continue
    labels.set(key, mask(key, value))
  }
  const logOptions = new Map<string, string>()
  for (const [key, value] of Object.entries(config.logOptions ?? {})) {
    logOptions.set(key, mask(key, value))
  }
  return { environment, labels, logOptions, maskedCount }
}

function normalizeMounts(config: ContainerConfig, warnings: Warnings) {
  const details = config.exportDetails
  const mounts: Mount[] = details?.mounts ?? (config.volumes ?? []).map(({ host, container, mode }) => ({
    type: /^(?:\/|[a-z]:[\\/]|\\\\)/i.test(host) ? 'bind' : 'volume',
    source: host, target: container, readOnly: mode.split(',').includes('ro'),
  }))
  const tmpfs = new Map(Object.entries(details?.tmpfs ?? {}))
  const namedVolumes = new Set<string>()
  const volumes: Mount[] = []
  if (details?.warnings?.length) warnings.add('unsupportedMount')
  for (const mount of mounts) {
    const { type, source, target } = mount
    if (type === 'tmpfs' && target) {
      if (!tmpfs.has(target)) tmpfs.set(target, mount.readOnly ? 'ro' : '')
      continue
    }
    const supported = type === 'volume' || (type === 'bind' && source)
    if (!target || !supported) {
      warnings.add('unsupportedMount')
      continue
    }
    if (mount.noCopy || mount.selinux || (mount.propagation && mount.propagation !== 'rprivate')) {
      warnings.add('unsupportedMount')
    }
    if (type === 'volume' && source) namedVolumes.add(source)
    volumes.push(mount)
  }
  const tmpfsSpecs = Array.from(tmpfs, ([path, opts]) => opts ? `${path}:${opts}` : path)
  return { volumes, namedVolumes, tmpfs: tmpfsSpecs }
}

function formatPort({ host, hostIP, container }: ContainerConfig['ports'][number]): string {
  if (!host || host === '0') return container
  const ip = hostIP?.includes(':') && !hostIP.startsWith('[') ? `[${hostIP}]` : hostIP
  return ip ? `${ip}:${host}:${container}` : `${host}:${container}`
}

function normalizeNetwork(config: ContainerConfig, warnings: Warnings) {
  const mode = config.networkMode
  const shared = mode?.startsWith('container:')
  if (shared) warnings.add('networkDependency')
  const isolated = mode === 'host' || mode === 'none'
  const networkMode = isolated || shared ? mode : undefined
  const ports = isolated ? [] : (config.ports ?? []).map(formatPort)
  const publishAll = !isolated && config.exportDetails?.publishAllPorts
  const custom = (name: string) => name && !['host', 'none', 'bridge', 'default'].includes(name)
  const networks = new Map<string, ContainerExportDetails['networks'][number]>()
  if (!networkMode) {
    for (const network of config.exportDetails?.networks ?? []) {
      if (custom(network.name)) networks.set(network.name, network)
    }
    if (!networks.size && custom(mode)) networks.set(mode, { name: mode, aliases: [] })
  }
  return { networkMode, networks, ports, publishAll }
}

function formatMemory(bytes: string | undefined, mib: number): string | undefined {
  if (bytes) return bytes === '0' ? undefined : bytes === '-1' ? '-1' : `${bytes}b`
  if (mib) return mib === -1 ? '-1' : `${mib}m`
}

function normalizeExportConfig(config: ContainerConfig, options: ContainerExportOptions) {
  const warnings: Warnings = new Set()
  const details = config.exportDetails
  if (!details) {
    warnings.add('legacyLimited')
    if (config.has_healthcheck) warnings.add('healthcheckUnavailable')
  }
  if (details?.volumesFrom?.length) warnings.add('volumesFromExternal')
  const entries = normalizeEntries(config, options, warnings)
  const maskingEnabled = options.maskSensitiveEnv !== false
  const entrypointLen = config.entrypoint?.length ?? 0
  const combinedCommand = maskCommandArgs(
    [...(config.entrypoint ?? []), ...(config.cmd ?? [])],
    maskingEnabled,
  )
  const maskedArgs = combinedCommand.args ?? []
  const commandArgs = config.cmd == null ? config.cmd : maskedArgs.slice(entrypointLen)
  const entrypointArgs = config.entrypoint == null
    ? config.entrypoint
    : maskedArgs.slice(0, entrypointLen)
  const healthcheck = maskHealthcheck(details?.healthcheck ?? null, maskingEnabled)
  const maskedCount = entries.maskedCount + combinedCommand.maskedCount + healthcheck.maskedCount
  const mounts = normalizeMounts(config, warnings)
  const network = normalizeNetwork(config, warnings)
  if (mounts.namedVolumes.size || network.networks.size) warnings.add('externalResources')

  const hostname = [config.fullId, config.id].some(id => id?.slice(0, 12) === config.hostname)
    ? undefined : config.hostname
  let restart = config.restart === 'no' ? undefined : config.restart
  if (restart === 'on-failure' && config.restartMaxRetry > 0) restart += `:${config.restartMaxRetry}`
  const devices = (details?.devices ?? []).map(({ hostPath, containerPath, permissions }) =>
    [hostPath, containerPath, permissions].filter(Boolean).join(':'))
  return {
    ...entries, ...mounts, ...network, warnings, devices, hostname, restart,
    maskedCount,
    command: commandArgs,
    entrypoint: entrypointArgs,
    name: config.name.replace(/^\/+/, ''),
    expose: details?.exposedPorts,
    healthcheck: healthcheck.health,
    memory: formatMemory(details?.memoryBytes, config.memory),
    swap: formatMemory(details?.memorySwapBytes, config.memorySwap),
    reservation: formatMemory(details?.memoryReservationBytes, config.memoryRes),
    cpus: config.cpus > 0 ? config.cpus : undefined,
  }
}

// Compose interpolates values, not mapping keys. Keep user keys out of JS object prototypes.
function quoted(value: string): Scalar<string> {
  const scalar = new Scalar(value)
  scalar.type = Scalar.QUOTE_DOUBLE
  return scalar
}

function sequence(values: (string | YAMLMap)[]): YAMLSeq {
  const seq = new YAMLSeq()
  for (const value of values) seq.add(typeof value === 'string' ? quoted(escapeComposeValue(value)) : value)
  return seq
}

type Field = string | number | boolean | YAMLMap | YAMLSeq | string[] | YAMLMap[] | null | undefined

function mapping(...fields: [string, Field][]): YAMLMap {
  const map = new YAMLMap()
  for (const [key, value] of fields) {
    if (!value || (value instanceof YAMLMap && !value.items.length)) continue
    if (Array.isArray(value)) {
      if (value.length) map.set(quoted(key), sequence(value))
      continue
    }
    if (typeof value === 'string') map.set(quoted(key), quoted(escapeComposeValue(value)))
    else map.set(quoted(key), typeof value === 'object' ? value : new Scalar(value))
  }
  return map
}

function stringMapping(entries: Map<string, string>): YAMLMap {
  const map = new YAMLMap()
  for (const [key, value] of entries) map.set(quoted(key), quoted(escapeComposeValue(value)))
  return map
}

function externalResources(names: Iterable<string>): YAMLMap {
  const resources = new YAMLMap()
  for (const name of names) resources.set(quoted(name), mapping(['external', true], ['name', name]))
  return resources
}

function composeNetworks(networks: ReturnType<typeof normalizeNetwork>['networks']) {
  const attachments = new YAMLMap()
  let hasSettings = false
  for (const [name, network] of networks) {
    const settings = mapping(['aliases', network.aliases], ['ipv4_address', network.ipv4Address],
      ['ipv6_address', network.ipv6Address])
    if (settings.items.length) hasSettings = true
    attachments.set(quoted(name), settings)
  }
  return hasSettings ? attachments : [...networks.keys()]
}

function composeHealthcheck(health: Healthcheck, warnings: Warnings) {
  if (!health) return
  const type = health.test[0]
  if (type === 'NONE') return mapping(['disable', true])
  if (type !== 'CMD' && type !== 'CMD-SHELL') {
    warnings.add('unsupportedHealthcheck')
    return
  }
  return mapping(['test', health.test], ['interval', health.interval], ['timeout', health.timeout],
    ['start_period', health.startPeriod], ['start_interval', health.startInterval], ['retries', health.retries])
}

export function generateComposeYaml(config: ContainerConfig, options: ContainerExportOptions = {}): ContainerExportResult {
  const data = normalizeExportConfig(config, options)
  const { warnings, maskedCount } = data
  if (config.autoRemove) warnings.add('unsupportedAutoRemove')
  const volumes = data.volumes.map(m => mapping(['type', m.type], ['source', m.source],
    ['target', m.target], ['read_only', m.readOnly]))
  const service = mapping(
    ['image', config.image], ['container_name', data.name], ['hostname', data.hostname],
    ['domainname', config.domainname], ['restart', data.restart], ['user', config.user],
    ['working_dir', config.workingDir], ['tty', config.tty], ['stdin_open', config.stdin],
    ['read_only', config.readOnly], ['privileged', config.privileged],
    // Empty sequences explicitly clear the image defaults, unlike omitted fields.
    ['entrypoint', data.entrypoint && sequence(data.entrypoint)],
    ['command', data.command && sequence(data.command)],
    ['ports', data.ports], ['expose', data.expose], ['environment', data.environment],
    ['volumes', volumes], ['tmpfs', data.tmpfs], ['devices', data.devices],
    ['network_mode', data.networkMode], ['networks', composeNetworks(data.networks)],
    ['dns', config.dns], ['dns_search', config.dnsSearch], ['extra_hosts', config.extraHosts],
    ['cap_add', config.capAdd], ['cap_drop', config.capDrop], ['security_opt', config.securityOpt],
    ['mem_limit', data.memory], ['memswap_limit', data.swap], ['mem_reservation', data.reservation],
    ['cpus', data.cpus], ['cpu_shares', config.cpuShares], ['cpuset', config.cpusetCpus],
    ['pids_limit', config.pidsLimit], ['healthcheck', composeHealthcheck(data.healthcheck, warnings)],
    ['logging', mapping(['driver', config.logDriver], ['options', stringMapping(data.logOptions)])],
    ['labels', stringMapping(data.labels)],
  )
  const doc = new Document()
  doc.contents = mapping(
    ['services', mapping([sanitizeServiceName(data.name), service])],
    ['volumes', externalResources(data.namedVolumes)], ['networks', externalResources(data.networks.keys())],
  )
  return { text: doc.toString({ lineWidth: 0 }), maskedCount, warnings: [...warnings] }
}

type AddOption = (flag: string, value: string | number | undefined) => void

function addRunHealthcheck(health: Healthcheck, add: AddOption, warnings: Warnings): void {
  if (!health) return
  if (health.test[0] !== 'CMD-SHELL' || !health.test[1]) {
    warnings.add('unsupportedHealthcheck')
    return
  }
  add('--health-cmd', health.test[1])
  add('--health-interval', health.interval)
  add('--health-timeout', health.timeout)
  add('--health-start-period', health.startPeriod)
  add('--health-retries', health.retries)
}

export function generateDockerRunCommand(config: ContainerConfig, options: ContainerExportOptions = {}): ContainerExportResult {
  if (!config.image?.trim() || config.image.trimStart().startsWith('-')) throw new Error('Invalid Docker image')
  const data = normalizeExportConfig(config, options)
  const { warnings, maskedCount } = data
  const lines = ['docker run -d']
  const add: AddOption = (flag, value) => {
    if (value) lines.push(`${flag} ${quotePosix(String(value))}`)
  }
  const repeat = (flag: string, values?: string[] | null) => {
    for (const value of values ?? []) add(flag, value)
  }

  add('--name', data.name)
  add('--hostname', data.hostname)
  add('--restart', data.restart)
  add('--user', config.user)
  add('--workdir', config.workingDir)
  if (config.tty) lines.push('-t')
  if (config.stdin) lines.push('-i')
  if (config.readOnly) lines.push('--read-only')
  if (config.privileged) lines.push('--privileged')
  if (config.autoRemove) lines.push('--rm')
  if (data.publishAll) lines.push('-P')
  repeat('-p', data.ports)
  repeat('--expose', data.expose)
  repeat('-e', data.environment)
  for (const { source, target, readOnly } of data.volumes) {
    add('-v', (source ? `${source}:` : '') + target + (readOnly ? ':ro' : ''))
  }
  repeat('--tmpfs', data.tmpfs)
  repeat('--device', data.devices)
  if (data.networks.size > 1) warnings.add('multiNetworkRunLimited')
  add('--network', data.networkMode ?? data.networks.keys().next().value)
  repeat('--dns', config.dns)
  repeat('--dns-search', config.dnsSearch)
  repeat('--add-host', config.extraHosts)
  repeat('--cap-add', config.capAdd)
  repeat('--cap-drop', config.capDrop)
  repeat('--security-opt', config.securityOpt)
  add('--memory', data.memory)
  add('--memory-swap', data.swap)
  add('--memory-reservation', data.reservation)
  add('--cpus', data.cpus)
  add('--cpu-shares', config.cpuShares)
  add('--cpuset-cpus', config.cpusetCpus)
  add('--pids-limit', config.pidsLimit)
  add('--log-driver', config.logDriver)
  for (const [key, value] of data.logOptions) add('--log-opt', `${key}=${value}`)
  for (const [key, value] of data.labels) add('-l', `${key}=${value}`)
  if (data.healthcheck?.test[0] === 'NONE') lines.push('--no-healthcheck')
  else addRunHealthcheck(data.healthcheck, add, warnings)

  const [entrypoint = '', ...args] = data.entrypoint ?? []
  if (data.entrypoint) lines.push(`--entrypoint ${quotePosix(entrypoint)}`)
  if (data.command?.length === 0) warnings.add('emptyCmdNotExpressible')
  lines.push([config.image, ...args, ...(data.command ?? [])].map(quotePosix).join(' '))
  return { text: lines.join(' \\\n  '), maskedCount, warnings: [...warnings] }
}
