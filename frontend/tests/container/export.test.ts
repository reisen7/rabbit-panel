import { describe, expect, it } from 'vitest'
import { parse, parseDocument, Scalar, visit } from 'yaml'
import {
  escapeComposeValue, generateComposeYaml, generateDockerRunCommand, quotePosix, sanitizeServiceName,
} from '@/features/container/export'
import type { ContainerConfig, ContainerExportDetails } from '@/features/container/types'

function config(overrides: Partial<ContainerConfig> = {}, details: Partial<ContainerExportDetails> = {}): ContainerConfig {
  return {
    id: '123456789abc', fullId: '123456789abcdef0', name: '/Web', image: 'example/web:1',
    revision: '', isSelf: false, autoRemove: false, imageId: '', created: '', started: '', finished: '',
    state: 'running', running: true, restartCount: 0, paused: false, pid: 1, exitCode: 0, platform: 'linux',
    hostname: '123456789abc', domainname: '', networkMode: 'bridge', ports: [], dns: [], dnsSearch: [],
    extraHosts: [], macAddress: '', ipAddress: '', gateway: '', volumes: [], workingDir: '', readOnly: false,
    env: [], cmd: null, entrypoint: null, user: '', tty: false, stdin: false, restart: 'no', restartMaxRetry: 0,
    memory: 0, memorySwap: 0, memoryRes: 0, cpus: 0, cpuShares: 0, cpusetCpus: '', cpusetMems: '',
    cpuPeriod: 0, cpuQuota: 0, pidsLimit: 0, oomKillDisable: false, privileged: false,
    capAdd: null, capDrop: null, securityOpt: [], labels: {}, logDriver: '', logOptions: {},
    exportDetails: {
      devices: [], networks: [], mounts: [], healthcheck: null, exposedPorts: [], publishAllPorts: false,
      memoryBytes: '0', memorySwapBytes: '0', memoryReservationBytes: '0', volumesFrom: [], tmpfs: {},
      ...details,
    },
    ...overrides,
  }
}

function compose(input: ContainerConfig) {
  return parse(generateComposeYaml(input).text)
}

const generators = [generateComposeYaml, generateDockerRunCommand]

describe('Compose serialization', () => {
  it('normalizes only the service key and omits defaults, version and project name', () => {
    expect(sanitizeServiceName('/--My A + B.c_d--')).toBe('my-a-b.c_d')
    expect(sanitizeServiceName('///.._!!!')).toBe('service')
    expect(compose(config())).toEqual({ services: { web: { image: 'example/web:1', container_name: 'Web' } } })
    expect(generateDockerRunCommand(config({ fullId: '' })).text).not.toContain('--hostname')
  })

  it('double-quotes all strings, including mapping keys, without coercing arguments', () => {
    const values = ['yes', 'on', 'true', 'null', '00123', '1.0', '0x10', 'a: b', '#v', '---', '', 'a\nb']
    const { text } = generateComposeYaml(config({ cmd: values, tty: true, cpus: 1.5 }))
    expect(parse(text).services.web).toMatchObject({ command: values, tty: true, cpus: 1.5 })
    visit(parseDocument(text), {
      Scalar(_, node) {
        if (typeof node.value === 'string') expect(node.type).toBe(Scalar.QUOTE_DOUBLE)
      },
    })
  })

  it('escapes dollar signs once in every interpolated field, never in shell arguments', () => {
    const value = '$HOME ${TOKEN} $$'
    const escaped = '$$HOME $${TOKEN} $$$$'
    expect(escapeComposeValue(value)).toBe(escaped)
    const input = config({
      image: 'web:$TAG', workingDir: '/$HOME', env: [{ key: 'X', value }], labels: { title: value },
      cmd: [value], entrypoint: [value], logDriver: 'local', logOptions: { tag: value },
    }, {
      mounts: [{ type: 'bind', source: '/$src', target: '/$dst', readOnly: false }],
      healthcheck: { test: ['CMD-SHELL', value] },
    })
    expect(compose(input).services.web).toMatchObject({
      image: 'web:$$TAG', working_dir: '/$$HOME', environment: ['X=' + escaped], labels: { title: escaped },
      command: [escaped], entrypoint: [escaped], logging: { options: { tag: escaped } },
      volumes: [{ source: '/$$src', target: '/$$dst' }], healthcheck: { test: ['CMD-SHELL', escaped] },
    })
    expect(generateDockerRunCommand(input).text).toContain("'" + value + "'")
  })

  it('preserves prototype-like resource and label keys and empty label values', () => {
    const labels = Object.fromEntries([['__proto__', 'yes'], ['constructor', '00123'], ['empty', '']])
    const doc = compose(config({ labels, logOptions: labels, logDriver: 'local', networkMode: 'constructor' }, {
      mounts: [{ type: 'volume', source: '__proto__', target: '/data', readOnly: false }],
    }))
    for (const map of [doc.services.web.labels, doc.services.web.logging.options]) {
      expect(Object.entries(map)).toEqual(Object.entries(labels))
    }
    expect(Object.hasOwn(doc.volumes, '__proto__')).toBe(true)
    expect(doc.volumes.__proto__).toEqual({ external: true, name: '__proto__' })
    expect(doc.networks.constructor).toEqual({ external: true, name: 'constructor' })
  })

  it('keeps exact byte limits and native CPU values without mixing in legacy quotas', () => {
    const input = config({
      memory: 512, memorySwap: 1024, memoryRes: 128, cpus: 1.25, cpuShares: 64, cpusetCpus: '1-2',
      cpuPeriod: 100000, cpuQuota: 125000, pidsLimit: -1, restart: 'on-failure', restartMaxRetry: 3,
    }, { memoryBytes: '9007199254740993', memorySwapBytes: '-1' })
    const service = compose(input).services.web
    expect(service).toMatchObject({
      mem_limit: '9007199254740993b', memswap_limit: '-1', cpus: 1.25, cpu_shares: 64, cpuset: '1-2',
      pids_limit: -1, restart: 'on-failure:3',
    })
    expect(Object.keys(service)).toEqual(['image', 'container_name', 'restart', 'mem_limit', 'memswap_limit',
      'cpus', 'cpu_shares', 'cpuset', 'pids_limit'])
    const run = generateDockerRunCommand(input).text
    expect(run).toContain("--memory '9007199254740993b'")
    expect(run).toContain("--memory-swap '-1'")
    expect(run).not.toContain('--memory-reservation')
    expect(run).not.toMatch(/--cpu-(quota|period)/)
  })
})

describe('shared normalization', () => {
  it.each(generators)('%s masks once per visible entry, preserving innocuous words and raw opt-out', generate => {
    const url = 'https://alice:example@localhost'
    const input = config({
      env: [
        { key: 'API_TOKEN', value: url }, { key: 'LINK', value: url },
        { key: 'keyboard', value: 'qwerty' }, { key: 'bypass', value: 'enabled' },
      ],
      labels: { password: 'hidden1', 'com.docker.compose.secret': 'hidden2', title: 'hello' },
      logDriver: 'local', logOptions: { auth: 'hidden3' },
    })
    const masked = generate(input)
    expect(masked.maskedCount).toBe(4)
    expect(masked.text.match(/\[REDACTED\]/g)).toHaveLength(4)
    expect(masked.text).not.toMatch(/alice|hidden|com\.docker\.compose/)
    expect(masked.text).toContain('keyboard=qwerty')
    expect(masked.text).toContain('bypass=enabled')
    const raw = generate(input, { maskSensitiveEnv: false })
    expect(raw.maskedCount).toBe(0)
    for (const value of [url, 'hidden1', 'hidden3']) expect(raw.text).toContain(value)
    expect(raw.text).not.toContain('hidden2')
    const internal = generate(input, { includeInternalLabels: true })
    expect(internal.maskedCount).toBe(5)
    expect(internal.text).toContain('com.docker.compose.secret')
  })

  it.each(generators)('%s masks compact env passwords, CLI flags, entrypoints and health checks', generate => {
    const input = config({
      env: [{ key: 'PGPASSWORD', value: 'pg-env-secret' }],
      cmd: ['redis-server', '--requirepass', 'mypass'],
      entrypoint: ['sh', '-c', 'echo ok --password=entrypoint-secret'],
    }, {
      healthcheck: { test: ['CMD-SHELL', 'redis-cli --requirepass "health-secret" ping'] },
    })
    const original = structuredClone(input)

    const result = generate(input)

    expect(result.maskedCount).toBe(4)
    expect(result.text).toContain('[REDACTED]')
    expect(result.text).not.toMatch(/pg-env-secret|mypass|entrypoint-secret|health-secret/)
    expect(generate(input)).toEqual(result)
    expect(input).toEqual(original)
    const raw = generate(input, { maskSensitiveEnv: false })
    expect(raw.maskedCount).toBe(0)
    expect(raw.text).toContain('mypass')
    expect(raw.text).toContain('health-secret')
  })

  it.each(generators)('%s masks HTTP credentials once per header or token across export fields', generate => {
    const input = config({
      env: [{ key: 'EXTRA', value: 'Authorization: Bearer env-value' }, { key: 'NOTE', value: 'Basic env-basic==' }],
      labels: { title: 'Cookie: sid=cookie-value; user=second-value' },
      logDriver: 'local', logOptions: { tag: 'Set-Cookie: sid=session-value; Path=/' },
      cmd: ['curl', '-H', 'Proxy-Authorization: Basic cmd-value==', '-H', 'Authorization: Bearer cmd-bearer'],
    }, {
      healthcheck: { test: ['CMD-SHELL', "curl -H 'Authorization: Bearer secret123' -H 'Cookie: id=health-value' http://localhost/health"] },
    })
    const masked = generate(input)
    expect(masked.maskedCount).toBe(8)
    expect(masked.text.match(/\[REDACTED\]/g)).toHaveLength(8)
    expect(masked.text).toContain('http://localhost/health')
    expect(masked.text).not.toMatch(/secret123|env-value|env-basic|cmd-value|cmd-bearer|cookie-value|second-value|session-value|health-value/)
    const raw = generate(input, { maskSensitiveEnv: false })
    expect(raw.maskedCount).toBe(0)
    expect(raw.text).toContain('secret123')
  })

  it.each(generators)('%s masks attached headers and adjacent shell fragments exactly once', generate => {
    const input = config({
      cmd: ['curl', '-HCookie:sid=demoCookie', '-HAuthorization:demoAuth',
        '-HProxy-Authorization:demoProxy', '-HSet-Cookie:sid=demoSetCookie',
        '--header=Authorization:demoLong', '-H"Authorization: demoQuoted"', "-H'Cookie: demoSingle'"],
    }, {
      healthcheck: { test: ['CMD-SHELL', [
        'curl -H "Authorization: Bearer "demoToken',
        `-H 'Authorization: Bearer '"demoSecond"`,
        '-H "Authorization: Bearer "$SECRET',
        `-H 'Cookie: sid='demoThird"demoTail"`,
        'http://localhost/health',
      ].join(' ')] },
    })
    const masked = generate(input)
    expect(masked.text).not.toMatch(/demo|SECRET/)
    expect(masked.maskedCount).toBe(11)
    expect(masked.text.match(/\[REDACTED\]/g)).toHaveLength(11)
    expect(masked.text).toContain('http://localhost/health')
    expect(generate(input, { maskSensitiveEnv: false }).text).toMatch(/demoToken/)
  })

  it.each(generators)('%s masks complete shell words and preserves delimiters and placeholders', generate => {
    const input = config({ cmd: ['sh', '-c', [
      `curl -HCookie:sid=demoCookie -HAuthorization:demoAuth -H "Authorization: Bearer "demoToken;echo visible`,
      `echo Bearer "demoFirst"demoEnd|echo Basic demoBasic'demoMore'&echo "Bearer "demoLast`,
      `curl -H"Authorization: Bearer [REDACTED]" -H 'Cookie: CHANGE_ME' --header=Authorization:CHANGE_ME`,
      `echo Bearer "[REDACTED]" Basic CHANGE_ME non-HCookie:visible myAuthorization:visible`,
    ].join('\n')] })
    const masked = generate(input)
    expect(masked.text).not.toContain('demo')
    expect(masked.maskedCount).toBe(6)
    expect(masked.text).toContain(';echo visible')
    expect(masked.text).toContain('|echo Basic')
    expect(masked.text).toContain('&echo')
    expect(masked.text).toContain('non-HCookie:visible myAuthorization:visible')
    expect(masked.text.match(/CHANGE_ME/g)).toHaveLength(3)
    expect(masked.text.match(/\[REDACTED\]/g)).toHaveLength(8)
  })

  it.each(generators)('%s keeps attached argv cookie lists and multi-part schemes private', generate => {
    const input = config({ cmd: [
      'curl', '-HCookie:sid=demoCookie; other=demoSecond',
      '--header=Authorization:Digest username=demoUser, response=demoDigest',
      '-HAuthorization:Bearer CHANGE_ME', 'Bearer [REDACTED], Basic CHANGE_ME)',
    ] })
    const masked = generate(input)
    expect(masked.text).not.toContain('demo')
    expect(masked.maskedCount).toBe(2)
    expect(masked.text).toContain('Bearer [REDACTED], Basic CHANGE_ME)')
  })

  it.each(generators)('%s hides opaque credentials in quoted header fields', generate => {
    const input = config({
      env: [{ key: 'HEADERS', value: '{"Authorization":"opaque-value"}' }],
      cmd: ['curl', '-H', 'Cookie: a=one-private; b=two-private'],
    })
    const result = generate(input)
    expect(result.maskedCount).toBe(2)
    expect(result.text).not.toMatch(/opaque-value|one-private|two-private/)
  })

  it.each(generators)('%s masks exec healthcheck credentials and skips existing placeholders', generate => {
    const input = config({
      cmd: ['sh', '-c', 'echo Bearer token-value; echo Basic CHANGE_ME'],
      env: [{ key: 'PASSWORD', value: 'CHANGE_ME' }, { key: 'EXTRA', value: 'Authorization: Bearer [REDACTED]' }],
      labels: { token: '[REDACTED]', note: 'Set-Cookie: CHANGE_ME' },
    }, {
      healthcheck: { test: ['CMD', 'curl', '-H', 'Authorization: Basic health-basic==', '-H', 'Authorization: Bearer secret123', 'http://localhost/health'] },
    })
    const masked = generate(input)
    expect(masked.maskedCount).toBe(3)
    expect(masked.text).not.toMatch(/health-basic|secret123|token-value/)
    expect(masked.text).toContain('CHANGE_ME')
  })

  it.each(generators)('%s redacts CLI secret flags embedded in env values', generate => {
    const input = config({ env: [{ key: 'REDIS_ARGS', value: '--requirepass DemoValue' }] })

    const result = generate(input)

    expect(result.text).not.toContain('DemoValue')
    expect(result.text).toContain('REDIS_ARGS=--requirepass [REDACTED]')
    expect(result.maskedCount).toBeGreaterThanOrEqual(1)
  })

  it.each(generators)('%s redacts leading-punctuation env flags and Redis CLI -a argv', generate => {
    const input = config({
      env: [{ key: 'REDIS_ARGS', value: '--requirepass ]DemoValue' }],
      cmd: ['redis-cli', '-a', 'DemoValue'],
    })

    const result = generate(input)

    expect(result.text).not.toContain('DemoValue')
    expect(result.text).toContain('REDIS_ARGS=--requirepass [REDACTED]')
    expect(result.maskedCount).toBeGreaterThanOrEqual(2)
  })

  it.each(generators)('%s masks secrets split across entrypoint and cmd argv', generate => {
    const input = config({
      entrypoint: ['redis-server', '--requirepass'],
      cmd: ['DemoValue'],
    })

    const result = generate(input)

    expect(result.text).not.toContain('DemoValue')
    expect(result.maskedCount).toBeGreaterThanOrEqual(1)
    if (generate === generateComposeYaml) {
      expect(parse(result.text).services.web).toMatchObject({
        entrypoint: ['redis-server', '--requirepass'],
        command: ['[REDACTED]'],
      })
    } else {
      expect(result.text).toContain("--entrypoint 'redis-server'")
      expect(result.text).toContain("'example/web:1' '--requirepass' '[REDACTED]'")
    }
  })

  it.each(generators)('%s retains the last env value and produces deterministic, unique warnings', generate => {
    const input = config({ env: ['first', 'second', 'last'].map(value => ({ key: 'MODE', value })) }, {
      warnings: ['bad mount'], volumesFrom: ['other:ro'],
      mounts: [{ type: 'npipe', source: 'x', target: 'y', readOnly: false }],
    })
    const original = structuredClone(input)
    const result = generate(input)
    expect(result.text).toContain('MODE=last')
    expect(result.text).not.toMatch(/first|second/)
    expect(result.warnings).toEqual(['volumesFromExternal', 'duplicateEnv', 'unsupportedMount'])
    expect(generate(input)).toEqual(result)
    expect(input).toEqual(original)
  })

  it('supports older workers with MiB limits, legacy bind and named volumes and health warnings', () => {
    const input = config({
      exportDetails: undefined, has_healthcheck: true, memory: 64, memorySwap: 128, memoryRes: 16,
      volumes: [{ host: '/host', container: '/app', mode: 'ro' }, { host: 'db', container: '/db', mode: 'rw' }],
    })
    for (const generate of generators) {
      expect(generate(input).warnings).toEqual(['legacyLimited', 'healthcheckUnavailable', 'externalResources'])
    }
    expect(compose(input).services.web).toMatchObject({
      mem_limit: '64m', memswap_limit: '128m', mem_reservation: '16m',
      volumes: [{ type: 'bind', source: '/host', read_only: true }, { type: 'volume', source: 'db' }],
    })
    expect(generateDockerRunCommand(input).text).toContain("-v '/host:/app:ro'")
  })
})

describe('mounts, ports and networks', () => {
  const ports = [
    { hostIP: '127.0.0.1', host: '8080', container: '80/tcp' },
    { hostIP: '::1', host: '5353', container: '53/udp' },
    { hostIP: '', host: '4000', container: '4000' },
    { hostIP: '0.0.0.0', host: '', container: '9000/tcp' },
  ]

  it('brackets IPv6, preserves protocols and omits random host bindings', () => {
    const input = config({ ports }, { publishAllPorts: true, exposedPorts: ['123/udp'] })
    const expected = ['127.0.0.1:8080:80/tcp', '[::1]:5353:53/udp', '4000:4000', '9000/tcp']
    expect(compose(input).services.web).toMatchObject({ ports: expected, expose: ['123/udp'] })
    const run = generateDockerRunCommand(input).text
    for (const port of expected) expect(run).toContain(`-p '${port}'`)
    expect(run).toContain('-P')
    expect(run).toContain("--expose '123/udp'")
  })

  it('declares only named volumes as external and does not duplicate tmpfs', () => {
    const input = config({ volumes: [{ host: 'ignored', container: '/ignored', mode: 'rw' }] }, {
      mounts: [
        { type: 'bind', source: '/path a', target: '/a', readOnly: true },
        { type: 'volume', source: 'db', target: '/b', readOnly: false },
        { type: 'volume', source: '', target: '/c', readOnly: false },
        { type: 'tmpfs', source: '', target: '/tmp', readOnly: false },
      ],
      tmpfs: { '/tmp': 'size=1m' }, devices: [{ hostPath: '/dev/x', containerPath: '/dev/y', permissions: 'rw' }],
    })
    const doc = compose(input)
    expect(doc.volumes).toEqual({ db: { external: true, name: 'db' } })
    expect(doc.services.web.volumes).toEqual([
      { type: 'bind', source: '/path a', target: '/a', read_only: true },
      { type: 'volume', source: 'db', target: '/b' }, { type: 'volume', target: '/c' },
    ])
    expect(doc.services.web.tmpfs).toEqual(['/tmp:size=1m'])
    const run = generateDockerRunCommand(input)
    expect(run.warnings).toEqual(['externalResources'])
    for (const flag of ["-v '/path a:/a:ro'", "-v 'db:/b'", "-v '/c'", "--tmpfs '/tmp:size=1m'", "--device '/dev/x:/dev/y:rw'"]) {
      expect(run.text).toContain(flag)
    }
  })

  it.each(['host', 'none', 'bridge', 'default', 'container:peer', 'custom'])('selects one network form for %s', mode => {
    const input = config({ networkMode: mode, ports })
    const doc = compose(input)
    const service = doc.services.web
    const run = generateDockerRunCommand(input)
    const explicit = ['host', 'none', 'container:peer'].includes(mode)
    expect(service.network_mode).toBe(explicit ? mode : undefined)
    expect(service.networks).toEqual(mode === 'custom' ? ['custom'] : undefined)
    expect(doc.networks).toEqual(mode === 'custom' ? { custom: { external: true, name: 'custom' } } : undefined)
    expect(run.text.includes('--network')).toBe(explicit || mode === 'custom')
    expect(run.warnings.includes('networkDependency')).toBe(mode === 'container:peer')
    if (mode === 'host' || mode === 'none') {
      expect(service.ports).toBeUndefined()
      expect(run.text).not.toContain('-p ')
    }
  })

  it('keeps explicit endpoint settings and warns when run only attaches the first custom network', () => {
    const input = config({ networkMode: 'web' }, { networks: [
      { name: 'db', aliases: [] }, { name: 'web', aliases: ['app'], ipv4Address: '10.0.0.3' },
    ] })
    const doc = compose(input)
    expect(doc.services.web.network_mode).toBeUndefined()
    expect(doc.services.web.networks).toEqual({ web: { aliases: ['app'], ipv4_address: '10.0.0.3' }, db: {} })
    expect(Object.keys(doc.networks)).toEqual(['db', 'web'])
    const run = generateDockerRunCommand(input)
    expect(run.text).toContain("--network 'db'")
    expect(run.text).not.toContain("'web'")
    expect(run.warnings).toEqual(['externalResources', 'multiNetworkRunLimited'])
  })
})

describe('commands and health checks', () => {
  it('quotes every flag value and emits one option per line in stable order', () => {
    const input = config({
      hostname: 'web-01', domainname: 'example.org', restart: 'always', user: '1000:1000',
      workingDir: '/app dir', tty: true, stdin: true, readOnly: true, privileged: true,
      dns: ['1.1.1.1', '8.8.8.8'], dnsSearch: ['example.org'], extraHosts: ['db:10.0.0.2'],
      capAdd: ['NET_ADMIN'], capDrop: ['SYS_ADMIN'], securityOpt: ['no-new-privileges:true'],
      cpus: 0.5, cpuShares: 32, cpusetCpus: '0', pidsLimit: 12, logDriver: 'json-file',
      logOptions: { 'max-size': '1m' }, labels: { note: 'a b' },
    }, { memoryReservationBytes: '4096' })
    expect(generateDockerRunCommand(input).text.split(' \\\n  ')).toEqual([
      'docker run -d', "--name 'Web'", "--hostname 'web-01'", "--restart 'always'",
      "--user '1000:1000'", "--workdir '/app dir'", '-t', '-i', '--read-only', '--privileged',
      "--dns '1.1.1.1'", "--dns '8.8.8.8'", "--dns-search 'example.org'", "--add-host 'db:10.0.0.2'",
      "--cap-add 'NET_ADMIN'", "--cap-drop 'SYS_ADMIN'", "--security-opt 'no-new-privileges:true'",
      "--memory-reservation '4096b'", "--cpus '0.5'", "--cpu-shares '32'", "--cpuset-cpus '0'",
      "--pids-limit '12'", "--log-driver 'json-file'", "--log-opt 'max-size=1m'", "-l 'note=a b'", "'example/web:1'",
    ])
    expect(compose(input).services.web).toMatchObject({
      hostname: 'web-01', domainname: 'example.org', read_only: true, stdin_open: true,
      cap_add: ['NET_ADMIN'], cap_drop: ['SYS_ADMIN'], mem_reservation: '4096b',
    })
  })

  it('distinguishes inherited commands from empty overrides and warns only for the affected format', () => {
    const input = config({ cmd: [], entrypoint: [], autoRemove: true })
    expect(compose(input).services.web).toMatchObject({ command: [], entrypoint: [] })
    expect(generateComposeYaml(input).warnings).toEqual(['unsupportedAutoRemove'])
    const run = generateDockerRunCommand(input)
    expect(run.text).toContain("--entrypoint ''")
    expect(run.text).toContain('--rm')
    expect(run.warnings).toEqual(['emptyCmdNotExpressible'])
    expect(generateDockerRunCommand(config()).text).not.toContain('--entrypoint')
  })

  it('keeps metacharacters inside one argument and puts entrypoint tail before command args', () => {
    const input = config({ entrypoint: ['tool', '--format', 'one two'], cmd: ["$(id) `id` ; && it's", ''] })
    expect(generateDockerRunCommand(input).text).toBe([
      'docker run -d', "  --name 'Web'", "  --entrypoint 'tool'",
      "  'example/web:1' '--format' 'one two' '$(id) `id` ; && it'\"'\"'s' ''",
    ].join(' \\\n'))
  })

  it('rejects NUL arguments and missing or option-like images', () => {
    expect(() => quotePosix('x\0')).toThrow(/NUL/)
    expect(() => generateDockerRunCommand(config({ cmd: ['x\0'] }))).toThrow(/NUL/)
    for (const image of ['', '  ', '--help', ' -v']) {
      expect(() => generateDockerRunCommand(config({ image }))).toThrow(/image/)
    }
  })

  it('emits health timings for CMD-SHELL and preserves exec array checks only in Compose', () => {
    const healthcheck = {
      test: ['CMD-SHELL', 'check ok'], interval: '1m', timeout: '5s', startPeriod: '10s', startInterval: '2s', retries: 3,
    }
    const input = config({}, { healthcheck })
    expect(compose(input).services.web.healthcheck).toEqual({
      test: healthcheck.test, interval: '1m', timeout: '5s', start_period: '10s', start_interval: '2s', retries: 3,
    })
    const run = generateDockerRunCommand(input)
    for (const option of ["cmd 'check ok'", "interval '1m'", "timeout '5s'", "start-period '10s'", "retries '3'"]) {
      expect(run.text).toContain('--health-' + option)
    }
    const test = ['CMD', 'check', 'a b']
    const exec = config({}, { healthcheck: { test } })
    expect(compose(exec).services.web.healthcheck.test).toEqual(test)
    expect(generateDockerRunCommand(exec).text).not.toContain('--health-')
    expect(generateDockerRunCommand(exec).warnings).toEqual(['unsupportedHealthcheck'])
  })

  it('preserves an explicitly disabled healthcheck', () => {
    const input = config({}, { healthcheck: { test: ['NONE'] } })
    expect(compose(input).services.web.healthcheck).toEqual({ disable: true })
    expect(generateDockerRunCommand(input).text).toContain('--no-healthcheck')
  })
})
