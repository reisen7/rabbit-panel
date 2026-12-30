import { existsSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import {
  DIAGNOSIS_LOG_CHAR_LIMIT,
  DIAGNOSIS_PROMPT_CHAR_LIMIT,
  buildDiagnosisPrompt,
  redactDiagnosticText,
  renderDiagnosisMarkdown,
  selectDiagnosticLogs,
  summarizeAlert,
  summarizeContainer,
  type SafeAlertSummary,
} from '@/features/agent/diagnosis'
import { stripDockerTimestamp } from '@/features/container/logs'
import type { ContainerConfig } from '@/features/container/types'
import type { NotifyAlertRecord } from '@/features/notify/api'

// Mirrors backend/router/agent/diagnosis.go containsResidualDiagnosisSecret so
// the frontend redactor is validated against the same acceptance rule.
const backendJwtRe = /eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+/
const backendPemRe = /-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----/i
const backendPemEndRe = /-----END [A-Z0-9 ]*PRIVATE KEY-----/i
const backendBase64LineRe = /^[A-Za-z0-9+/=]{48,}$/
const backendUrlUserinfoRe = /:\/\/([^@/\s]*)@/g
const backendProviderTokenRe =
  /(?:sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9_]{16,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16}|xox[baprs]-[A-Za-z0-9-]{10,})/g
const backendAuthHeaderRe = /\b(?:proxy-)?authorization\b\s*[:=]\s*([^\r\n]*)/gi
const backendCookieHeaderRe = /\b(?:set-)?cookie\s*[:=]\s*([^\r\n]*)/gi
const backendBearerRe = /\b(?:bearer|basic)\s+([^\s,;]+)/gi
const backendKeyValueKeyRe = /([A-Za-z0-9_.-]+)[ \t]*(?:\\?["'])?[ \t]*[:=]/g
const backendSensitiveSegmentRe =
  /(?:^|[_.-])(?:password|passwd|pwd|pass|token|secret|apikey|privatekey|key|auth|authorization|cookie|credential|dsn|session|sessionid)(?:$|[_.-])/i
const backendRedactedHeaderRe = /^\s*(?:(?:bearer|basic)\s+)?\[REDACTED\]\s*$/i

function isRedactedValue(value: string): boolean {
  const trimmed = value.trim().replace(/^["']+|["']+$/g, '')
  const placeholder = '[REDACTED]'
  if (trimmed.length < placeholder.length) return false
  if (trimmed.slice(0, placeholder.length).toLowerCase() !== placeholder.toLowerCase()) return false
  // Only closing punctuation may follow the placeholder (mirrors backend).
  return /^[)\]},;'" \t\r\n]*$/.test(trimmed.slice(placeholder.length))
}

function hasConsecutiveBase64KeyLines(message: string): boolean {
  let consecutive = 0
  for (const rawLine of message.split('\n')) {
    const line = rawLine.replace(/\r+$/, '')
    if (backendBase64LineRe.test(stripDockerTimestamp(line))) {
      consecutive++
      if (consecutive >= 3) return true
      continue
    }
    consecutive = 0
  }
  return false
}

function containsUrlCredentials(message: string): boolean {
  for (const match of message.matchAll(backendUrlUserinfoRe)) {
    const userinfo = match[1] ?? ''
    if (userinfo.toLowerCase() === '[redacted]') continue
    if (userinfo.includes(':')) return true
  }
  return false
}

function containsProviderToken(message: string): boolean {
  backendProviderTokenRe.lastIndex = 0
  let match: RegExpExecArray | null
  while ((match = backendProviderTokenRe.exec(message)) !== null) {
    if (!isRedactedValue(match[0])) return true
    if (match[0].length === 0) backendProviderTokenRe.lastIndex++
  }
  return false
}

function scanQuotedValue(message: string, start: number): { value: string; nextIndex: number } {
  const quote = message[start]
  let value = ''
  let index = start + 1
  for (; index < message.length; index++) {
    const ch = message[index] ?? ''
    if (ch === '\\' && index + 1 < message.length) {
      const next = message[index + 1] ?? ''
      if (next === '"' || next === "'" || next === '\\' || next === '/') value += next
      else if (next === 'n') value += '\n'
      else if (next === 't') value += '\t'
      else value += next
      index++
      continue
    }
    if (ch === quote || ch === '\n' || ch === '\r') break
    value += ch
  }
  return { value, nextIndex: index }
}

function containsKeyValueSecret(message: string): boolean {
  backendKeyValueKeyRe.lastIndex = 0
  let match: RegExpExecArray | null
  while ((match = backendKeyValueKeyRe.exec(message)) !== null) {
    const key = (match[1] ?? '')
      .replace(/([a-z0-9])([A-Z])/g, '$1_$2')
      .replace(/([A-Z])([A-Z][a-z])/g, '$1_$2')
    if (!backendSensitiveSegmentRe.test(key)) continue
    let index = match.index + match[0].length
    while (index < message.length && (message[index] === ' ' || message[index] === '\t')) index++
    if (index >= message.length) continue
    let value = ''
    const first = message[index] ?? ''
    if (message.startsWith('\\"', index)) {
      const end = message.indexOf('\\"', index + 2)
      if (end < 0) return true
      value = message.slice(index + 2, end)
    } else if (first === '"' || first === "'") {
      value = scanQuotedValue(message, index).value
    } else {
      const start = index
      while (index < message.length) {
        const ch = message[index] ?? ''
        if (
          ch === ' ' || ch === '\t' || ch === '\r' || ch === '\n' ||
          ch === '"' || ch === "'" || ch === ',' || ch === ';' || ch === '}'
        ) {
          break
        }
        index++
      }
      value = message.slice(start, index)
      if (/^(bearer|basic)$/i.test(value) && /[ \t]/.test(message[index] ?? '')) continue
    }
    if (value === '') continue
    if (!isRedactedValue(value)) return true
  }
  return false
}

function containsResidualSecret(message: string): boolean {
  if (
    backendJwtRe.test(message) ||
    backendPemRe.test(message) ||
    backendPemEndRe.test(message) ||
    hasConsecutiveBase64KeyLines(message) ||
    containsUrlCredentials(message) ||
    containsProviderToken(message)
  ) {
    return true
  }
  for (const match of message.matchAll(backendAuthHeaderRe)) {
    if (!backendRedactedHeaderRe.test(match[1] ?? '')) return true
  }
  for (const match of message.matchAll(backendCookieHeaderRe)) {
    const value = (match[1] ?? '').trim().replace(/^["']+|["']+$/g, '')
    if (value.toLowerCase() !== '[redacted]' && !backendRedactedHeaderRe.test(value)) return true
  }
  for (const match of message.matchAll(backendBearerRe)) {
    if (!isRedactedValue(match[1] ?? '')) return true
  }
  return containsKeyValueSecret(message)
}

function makeContainerConfig(overrides: Partial<ContainerConfig> = {}): ContainerConfig {
  return {
    revision: '1',
    isSelf: false,
    autoRemove: false,
    id: 'cid-1',
    fullId: 'cid-1-full',
    name: 'web',
    image: 'nginx:latest',
    imageId: 'sha256:abc',
    created: '2026-12-23T00:00:00Z',
    started: '2026-12-23T00:00:01Z',
    finished: '',
    state: 'running',
    running: true,
    paused: false,
    pid: 123,
    exitCode: 0,
    oomKilled: false,
    restartCount: 2,
    platform: 'linux',
    hostname: 'web',
    domainname: '',
    networkMode: 'bridge',
    ports: [{ host: '8080', container: '80/tcp', hostIP: '172.17.0.1' }],
    dns: [],
    dnsSearch: [],
    extraHosts: [],
    macAddress: '',
    ipAddress: '',
    gateway: '',
    volumes: [{ host: '/var/lib/data', container: '/data', mode: 'ro' }],
    workingDir: '/',
    readOnly: false,
    env: [{ key: 'SECRET_KEY', value: 'secret-key-value' }],
    cmd: ['/bin/sh', '-c', 'echo secret'],
    entrypoint: ['/docker-entrypoint.sh'],
    user: '',
    tty: false,
    stdin: false,
    restart: 'always',
    restartMaxRetry: 0,
    memory: 0,
    memorySwap: 0,
    memoryRes: 0,
    cpus: 0,
    cpuShares: 0,
    cpusetCpus: '',
    cpusetMems: '',
    cpuPeriod: 0,
    cpuQuota: 0,
    pidsLimit: 0,
    oomKillDisable: false,
    privileged: false,
    capAdd: null,
    capDrop: null,
    securityOpt: [],
    labels: { 'com.example.token': 'label-secret-value' },
    logDriver: 'json-file',
    logOptions: { 'max-size': '10m', 'log-option-secret': 'logopt-secret-value' },
    ...overrides,
  } as unknown as ContainerConfig
}

describe('redactDiagnosticText', () => {
  it('strips ANSI codes and normalizes CRLF before redaction', () => {
    const redacted = redactDiagnosticText('\x1b[31mERROR\x1b[0m password=hunter2\r\nnext line\r\n')
    expect(redacted).toBe('ERROR password=[REDACTED]\nnext line\n')
  })

  it('redacts quoted JSON secrets for all sensitive keys', () => {
    const raw = JSON.stringify({
      password: 'pw-value',
      api_key: 'api-key-value',
      token: 'token-value',
      secret: 'secret-value',
      access_token: 'access-value',
      refresh_token: 'refresh-value',
    })

    const redacted = redactDiagnosticText(raw)

    expect(redacted).not.toMatch(
      /pw-value|api-key-value|token-value|secret-value|access-value|refresh-value/,
    )
    const parsed = JSON.parse(redacted) as Record<string, string>
    expect(Object.values(parsed)).toEqual(Array(6).fill('[REDACTED]'))
    expect(containsResidualSecret(redacted)).toBe(false)
  })

  it('redacts colon, equals and URL query parameter secrets', () => {
    const raw = [
      'password=equals-secret',
      'token: colon-secret',
      'secret=equals-secret-2',
      'access_token=url-token',
      'https://panel.example.com/callback?api_key=query-api-key&refresh_token=query-refresh&next=%2Fhome',
    ].join('\n')

    const redacted = redactDiagnosticText(raw)

    expect(redacted).not.toMatch(
      /equals-secret|colon-secret|equals-secret-2|url-token|query-api-key|query-refresh/,
    )
    expect(redacted).toContain('password=[REDACTED]')
    expect(redacted).toContain('token: [REDACTED]')
    expect(redacted).toContain('https://panel.example.com/callback?[REDACTED]&[REDACTED]&next=%2Fhome')
    expect(containsResidualSecret(redacted)).toBe(false)
  })

  it('redacts Authorization, Proxy-Authorization, Cookie and Set-Cookie header values cleanly', () => {
    const raw = [
      'Authorization: Bearer auth-header-token',
      'Proxy-Authorization: Basic dXNlcjpwYXNz',
      'Cookie: sessionid=cookie-session; theme=dark',
      'Set-Cookie: sid=set-cookie-sid; Path=/; HttpOnly',
    ].join('\n')

    const redacted = redactDiagnosticText(raw)

    expect(redacted).toBe(
      [
        'Authorization: [REDACTED]',
        'Proxy-Authorization: [REDACTED]',
        'Cookie: [REDACTED]',
        'Set-Cookie: [REDACTED]',
      ].join('\n'),
    )
    expect(containsResidualSecret(redacted)).toBe(false)
  })

  it('redacts attached curl headers and the entire concatenated credential', () => {
    const raw = [
      'curl -HCookie:sid=demoCookie',
      'curl -HAuthorization:demoAuth',
      'curl -H "Authorization: Bearer "demoToken',
    ].join('\n')
    const redacted = redactDiagnosticText(raw)
    expect(redacted).not.toMatch(/demoCookie|demoAuth|demoToken/)
    expect(redacted.match(/\[REDACTED\]/g)).toHaveLength(3)
  })

  it('redacts standalone Bearer and Basic credentials', () => {
    const redacted = redactDiagnosticText('Bearer standalone-bearer-token\nBasic c3RhbmRhbG9uZA==')

    expect(redacted).toBe('Bearer [REDACTED]\nBasic [REDACTED]')
    expect(containsResidualSecret(redacted)).toBe(false)
  })

  it('redacts JWTs and URL credentials', () => {
    const jwt = 'eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiJ1c2VyLTEifQ.signature-part_value'
    const redacted = redactDiagnosticText(`token=${jwt}\npostgres://dbuser:dbpass@db.internal:5432/appdb`)

    expect(redacted).not.toContain('eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9')
    expect(redacted).not.toContain('signature-part_value')
    expect(redacted).not.toContain('dbuser')
    expect(redacted).not.toContain('dbpass')
    expect(redacted).toContain('postgres://[REDACTED]@db.internal:5432/appdb')
    expect(containsResidualSecret(redacted)).toBe(false)
  })

  it('redacts closed and unclosed PEM private key blocks', () => {
    const closed =
      'before\n-----BEGIN RSA PRIVATE KEY-----\nMIIEclosedkeymaterial\n-----END RSA PRIVATE KEY-----\nafter'
    const redactedClosed = redactDiagnosticText(closed)
    expect(redactedClosed).toBe('before\n[REDACTED]\nafter')
    expect(redactedClosed).not.toContain('closedkeymaterial')

    const unclosed = 'before\n-----BEGIN EC PRIVATE KEY-----\nMHcCAQEEunclosedkeymaterialtruncated'
    const redactedUnclosed = redactDiagnosticText(unclosed)
    expect(redactedUnclosed).toBe('before\n[REDACTED]')
    expect(redactedUnclosed).not.toContain('unclosedkeymaterial')
    expect(containsResidualSecret(redactedUnclosed)).toBe(false)
  })

  it('redacts sensitive environment dump lines and keeps non-sensitive lines', () => {
    const redacted = redactDiagnosticText(
      [
        'DB_PASSWORD=env-db-password',
        'OPENAI_API_KEY=env-openai-key',
        'SESSION_TOKEN=env-session-token',
        'NORMAL_SETTING=keep-this-value',
      ].join('\n'),
    )

    expect(redacted).toBe(
      [
        'DB_PASSWORD=[REDACTED]',
        'OPENAI_API_KEY=[REDACTED]',
        'SESSION_TOKEN=[REDACTED]',
        'NORMAL_SETTING=keep-this-value',
      ].join('\n'),
    )
    expect(containsResidualSecret(redacted)).toBe(false)
  })

  it('redacts compact credential env keys and CLI password flags', () => {
    const redacted = redactDiagnosticText(
      [
        'PGPASSWORD=supersecret',
        'mysqlpwd=mysql-secret',
        'redis-server --requirepass mypass --masterauth "master secret"',
        'redis-cli --requirepass=inlinepass --port 6379',
        'keyboard=en bypass=true author=alice max_tokens=10',
      ].join('\n'),
    )

    expect(redacted).not.toMatch(/supersecret|mysql-secret|mypass|master secret|inlinepass/)
    expect(redacted).toContain('PGPASSWORD=[REDACTED]')
    expect(redacted).toContain('--requirepass [REDACTED]')
    expect(redacted).toContain('--masterauth "[REDACTED]"')
    expect(redacted).toContain('--requirepass=[REDACTED]')
    expect(redacted).toContain('keyboard=en bypass=true author=alice max_tokens=10')
    expect(containsResidualSecret(redacted)).toBe(false)
  })

  it('redacts structured quoted JSON argv CLI secrets while preserving quotes and placeholders', () => {
    const redacted = redactDiagnosticText(
      [
        '{"args":["redis-server","--requirepass","DemoValue"]}',
        "['redis-server', '--requirepass', 'DemoValue']",
        '{"args":["redis-server","--requirepass","[REDACTED]"]}',
      ].join('\n'),
    )

    expect(redacted).toBe(
      [
        '{"args":["redis-server","--requirepass","[REDACTED]"]}',
        "['redis-server', '--requirepass', '[REDACTED]']",
        '{"args":["redis-server","--requirepass","[REDACTED]"]}',
      ].join('\n'),
    )
    expect(redacted).not.toContain('DemoValue')
    expect(containsResidualSecret(redacted)).toBe(false)
  })

  it('redacts Redis CLI -a flags and quoted flag=value tokens without leaking trailing text', () => {
    const redacted = redactDiagnosticText(
      [
        '{"args":["redis-cli","-a","DemoValue"]}',
        '{"args":["redis-cli","-a=DemoValue"]}',
        '{"args":["--requirepass=Some DemoValue"]}',
        'redis-cli -h 127.0.0.1 -a DemoValue ping',
        'redis-cli -a ]DemoValue',
        'REDIS_ARGS=--requirepass ]DemoValue',
      ].join('\n'),
    )

    expect(redacted).not.toContain('DemoValue')
    expect(redacted).toContain('{"args":["redis-cli","-a","[REDACTED]"]}')
    expect(redacted).toContain('{"args":["redis-cli","-a=[REDACTED]"]}')
    expect(redacted).toContain('{"args":["--requirepass=[REDACTED]"]}')
    expect(redacted).toContain('redis-cli -h 127.0.0.1 -a [REDACTED] ping')
    expect(redacted).toContain('REDIS_ARGS=--requirepass [REDACTED]')
    expect(containsResidualSecret(redacted)).toBe(false)
  })

  it('does not treat generic -a flags on unrelated commands as secrets', () => {
    const redacted = redactDiagnosticText(
      [
        'docker ps -a',
        'cp -a /src /dst',
        'docker ps -a && redis-cli -a DemoValue ping',
      ].join('\n'),
    )

    expect(redacted).toContain('docker ps -a')
    expect(redacted).toContain('cp -a /src /dst')
    expect(redacted).toContain('docker ps -a && redis-cli -a [REDACTED] ping')
    expect(redacted).not.toContain('DemoValue')
  })
})

describe('redaction fixture vectors', () => {
  interface RedactionVector {
    name: string
    input: string
    redacted: string
    forbidden: string[]
  }
  interface RedactionFixture {
    mustRedactAndBackendReject: RedactionVector[]
    mustPassBackendAfterRedaction: string[]
  }
  const fixturePath = [
    resolve(process.cwd(), '../backend/router/agent/testdata/diagnosis_redaction_vectors.json'),
    resolve(process.cwd(), 'backend/router/agent/testdata/diagnosis_redaction_vectors.json'),
  ].find((candidate) => existsSync(candidate))
  if (!fixturePath) throw new Error('diagnosis redaction fixture not found')
  const fixture = JSON.parse(readFileSync(fixturePath, 'utf8')) as RedactionFixture

  it('redacts every forbidden value in all shared backend vectors', () => {
    expect(fixture.mustRedactAndBackendReject.length).toBeGreaterThan(0)
    for (const vector of fixture.mustRedactAndBackendReject) {
      expect(containsResidualSecret(vector.input), vector.name).toBe(true)
      const redacted = redactDiagnosticText(vector.input)
      expect(redacted, vector.name).toBe(vector.redacted)
      for (const forbidden of vector.forbidden) {
        expect(redacted, `${vector.name} leaked ${forbidden}`).not.toContain(forbidden)
      }
      expect(
        containsResidualSecret(redacted),
        `${vector.name} output rejected by backend rule: ${redacted}`,
      ).toBe(false)
    }
  })

  it('accepts the shared backend-safe strings without false positives', () => {
    for (const safe of fixture.mustPassBackendAfterRedaction) {
      expect(containsResidualSecret(safe), safe).toBe(false)
      expect(redactDiagnosticText(safe)).toBe(safe)
    }
  })

  it('matches sensitive words at camelCase, acronym and segment boundaries only', () => {
    for (const key of ['dbPassword', 'apiKey', 'APIKey', 'service.token', 'redis-pass', 'authToken']) {
      expect(containsResidualSecret(key + '=hidden')).toBe(true)
      expect(redactDiagnosticText(key + '=hidden')).toBe(key + '=[REDACTED]')
    }
    const plain = 'keyboard=en bypass=true author=alice compass=north tokenizer=text secretariat=staff'
    expect(redactDiagnosticText(plain)).toBe(plain)
    expect(containsResidualSecret(plain)).toBe(false)
  })

  it('preserves serialized JSON around a password containing a quoted substring', () => {
    const input = JSON.stringify({ body: JSON.stringify({ password: 'leading"tail', user: 'bob' }) })
    const output = redactDiagnosticText(input)
    expect(output).toBe(JSON.stringify({ body: JSON.stringify({ password: '[REDACTED]', user: 'bob' }) }))
    expect(containsResidualSecret(output)).toBe(false)
  })

  it('keeps cross-window PEM material out of the selected log window (C1)', () => {
    const pemLines = [
      '-----BEGIN RSA PRIVATE KEY-----',
      ...Array.from({ length: 33 }, (_, index) => `MIIECROSSWINDOWKEYMATERIAL${index}`),
      '-----END RSA PRIVATE KEY-----',
    ]
    expect(pemLines).toHaveLength(35)
    const lines = [
      ...pemLines,
      ...Array.from({ length: 90 }, (_, index) => `INFO normal line ${index}`),
    ]

    const joined = selectDiagnosticLogs(lines).join('\n')

    expect(joined).not.toContain('BEGIN RSA PRIVATE KEY')
    expect(joined).not.toContain('END RSA PRIVATE KEY')
    expect(joined).not.toContain('CROSSWINDOWKEYMATERIAL')
    expect(redactDiagnosticText(joined)).not.toContain('CROSSWINDOWKEYMATERIAL')
    expect(containsResidualSecret(joined)).toBe(false)
  })

  it('redacts an orphan PEM END block including preceding base64 lines', () => {
    const redacted = redactDiagnosticText(
      [
        'MIIEvQIBADANBgkqhkiG9w0BAQEFAAFIXTURE_ORPHAN_1',
        'MIIEvQIBADANBgkqhkiG9w0BAQEFAAFIXTURE_ORPHAN_2',
        '-----END PRIVATE KEY-----',
        'normal log after end',
      ].join('\n'),
    )

    expect(redacted).toBe('[REDACTED]\nnormal log after end')
    expect(redacted).not.toContain('ORPHAN')
    expect(containsResidualSecret(redacted)).toBe(false)
  })

  it.each([
    'web-1  | ',
    'web-1  | 2026-12-28T00:00:00.000000000Z ',
  ])('redacts truncated Compose-prefixed PEM blocks with envelope %j', (prefix) => {
    const orphanKeys = [
      `MIIE${'A'.repeat(60)}`,
      `MIIE${'B'.repeat(60)}`,
    ]
    const orphanInput = [
      ...orphanKeys,
      '-----END RSA PRIVATE KEY-----',
      'normal log after end',
    ].map((line) => `${prefix}${line}`).join('\n')
    const orphanRedacted = redactDiagnosticText(orphanInput)
    for (const key of orphanKeys) expect(orphanRedacted).not.toContain(key)
    expect(orphanRedacted).toContain('normal log after end')
    expect(containsResidualSecret(orphanRedacted)).toBe(false)

    const markerlessKeys = [
      `MIIE${'C'.repeat(60)}`,
      `MIIE${'D'.repeat(60)}`,
      `MIIE${'E'.repeat(60)}`,
    ]
    const markerlessInput = [...markerlessKeys, 'server started']
      .map((line) => `${prefix}${line}`)
      .join('\n')
    const markerlessRedacted = redactDiagnosticText(markerlessInput)
    for (const key of markerlessKeys) expect(markerlessRedacted).not.toContain(key)
    expect(markerlessRedacted).toContain('server started')
    expect(markerlessRedacted).not.toContain(markerlessKeys[0]!.slice(0, 16))
    expect(containsResidualSecret(markerlessRedacted)).toBe(false)
  })

  it('redacts markerless Compose key runs and short tails across interleaved services', () => {
    const keys = [
      `MIIE${'F'.repeat(60)}`,
      `MIIE${'G'.repeat(60)}`,
      `MIIE${'H'.repeat(60)}`,
    ]
    const input = [
      `web-1 | ${keys[0]}`,
      'db-1 | SELECT 1',
      `web-1 | ${keys[1]}`,
      'db-1 | OK',
      `web-1 | ${keys[2]}`,
      'web-1 | abcd==',
    ].join('\n')

    const redacted = redactDiagnosticText(input)

    for (const key of keys) expect(redacted).not.toContain(key)
    expect(redacted).not.toContain('abcd==')
    expect(redacted).toContain('db-1 | SELECT 1')
    expect(redacted).toContain('db-1 | OK')
    expect(containsResidualSecret(redacted)).toBe(false)
  })

  it('redacts orphan PEM END lookback across interleaved services', () => {
    const keys = [
      `MIIE${'I'.repeat(60)}`,
      `MIIE${'J'.repeat(60)}`,
    ]
    const input = [
      `web-1 | ${keys[0]}`,
      'db-1 | info',
      `web-1 | ${keys[1]}`,
      'web-1 | -----END PRIVATE KEY-----',
    ].join('\n')

    const redacted = redactDiagnosticText(input)

    for (const key of keys) expect(redacted).not.toContain(key)
    expect(redacted).toContain('db-1 | info')
    expect(containsResidualSecret(redacted)).toBe(false)
  })
})

describe('selectDiagnosticLogs priority regressions', () => {
  it('preserves an ERROR line even when a 9000-char normal line follows it (M5)', () => {
    const selected = selectDiagnosticLogs(['ERROR boom', 'x'.repeat(9000)])

    expect(selected[0]).toBe('ERROR boom')
    expect(selected.join('\n').length).toBeLessThanOrEqual(DIAGNOSIS_LOG_CHAR_LIMIT)
    expect(selected[1]?.length ?? 0).toBeLessThan(9000)
  })

  it.each(['cookie ', 'authorization ', '-----BEGIN '])(
    'scans 262144 characters of repeated %s prefixes in linear time',
    (prefix) => {
      const suffix = ' Cookie: hidden'
      const line = prefix.repeat(Math.ceil(262144 / prefix.length)).slice(0, 262144 - suffix.length) + suffix
      // Warm up the JIT so a cold first run under parallel CI load does not skew timing.
      redactDiagnosticText(prefix)
      const startedAt = performance.now()
      const redacted = redactDiagnosticText(line)
      const elapsedMs = performance.now() - startedAt
      expect(redacted).toBe(line.slice(0, -6) + '[REDACTED]')
      expect(elapsedMs).toBeLessThan(250)
    },
  )

  it('redacts an 8192-char continuous line quickly (H4)', () => {
    const line = 'A'.repeat(8192)
    const startedAt = performance.now()
    const redacted = redactDiagnosticText(line)
    const elapsedMs = performance.now() - startedAt

    expect(redacted).toBe(line)
    expect(elapsedMs).toBeLessThan(50)
  })
})

describe('renderDiagnosisMarkdown (H2)', () => {
  it('keeps tool markers as plain text instead of rendering tool UI', () => {
    const html = renderDiagnosisMarkdown('[[TOOL: get_container_logs(web)]]')

    expect(html).toContain('[[TOOL: get_container_logs(web)]]')
    expect(html).not.toContain('正在执行工具')
  })

  it('removes CSS and resource attributes even on otherwise allowed tags', () => {
    const html = renderDiagnosisMarkdown(
      '<div style="background-image:url(https://evil.test/x.png)">' +
      '<p style="background:url(https://evil.test/y)" src="https://evil.test/z" srcset="x">' +
      '<strong>safe</strong></p><video poster="https://evil.test/p"></video></div>',
    )
    expect(html).toContain('<strong>safe</strong>')
    expect(html).not.toMatch(/style\s*=|src(?:set)?\s*=|poster\s*=|evil\.test|<video/i)
  })

  it('removes images and other external resource tags', () => {
    const html = renderDiagnosisMarkdown(
      '![x](https://evil.test/p.png)\n\n<iframe src="https://evil.test"></iframe>\n\n<svg><image href="https://evil.test/p.png"/></svg>',
    )

    expect(html).not.toContain('<img')
    expect(html).not.toContain('<iframe')
    expect(html).not.toContain('<svg')
    expect(html).not.toContain('https://evil.test/p.png')
  })
})

describe('summarizeContainer', () => {
  it('keeps only whitelisted fields and never leaks env, labels, commands, log options or host paths', () => {
    const summary = summarizeContainer(
      makeContainerConfig({
        env: [{ key: 'DB_PASSWORD', value: 'env-secret-value' }],
        labels: { token: 'label-secret-value' },
        cmd: ['sh', '-c', 'echo cmd-secret-value'],
        entrypoint: ['/entrypoint-secret-value'],
        logOptions: { 'max-size': '10m', secret: 'logopt-secret-value' },
        volumes: [
          { host: '/host/secret-volume-one', container: '/data', mode: 'ro' },
          { host: '/host/secret-volume-two', container: '/logs', mode: 'rw' },
        ],
        ports: Array.from({ length: 12 }, (_, index) => ({
          host: String(8000 + index),
          container: `${80 + index}/tcp`,
          hostIP: `10.0.0.${index + 1}`,
        })),
      }),
    )

    expect(Object.keys(summary).sort()).toEqual([
      'exitCode',
      'image',
      'mounts',
      'oomKilled',
      'ports',
      'restartCount',
      'state',
    ])

    const serialized = JSON.stringify(summary)
    for (const forbidden of [
      'env-secret-value',
      'label-secret-value',
      'cmd-secret-value',
      'entrypoint-secret-value',
      'logopt-secret-value',
      '/host/secret-volume-one',
      '/host/secret-volume-two',
      '10.0.0.1',
      '"env"',
      '"labels"',
      '"cmd"',
      '"entrypoint"',
      '"logOptions"',
      'hostIP',
    ]) {
      expect(serialized).not.toContain(forbidden)
    }

    expect(summary.ports).toHaveLength(10)
    expect(summary.ports[0]).toBe('8000:80/tcp')
    expect(summary.mounts).toEqual({ total: 2, readOnly: 1 })
  })

  it('omits oomKilled and restartCount when absent for older workers', () => {
    const summary = summarizeContainer(
      makeContainerConfig({ oomKilled: undefined, restartCount: undefined, exitCode: 137 }),
    )

    expect('oomKilled' in summary).toBe(false)
    expect('restartCount' in summary).toBe(false)
    expect(summary.exitCode).toBe(137)
    expect(summary.image).toBe('nginx:latest')
    expect(summary.state).toBe('running')
  })

  it('summarizes mounts as total and read-only counts only', () => {
    const summary = summarizeContainer(
      makeContainerConfig({
        volumes: [
          { host: '/var/lib/a', container: '/a', mode: 'ro' },
          { host: '/var/lib/b', container: '/b', mode: 'rw' },
          { host: '/var/lib/c', container: '/c', mode: 'rw,ro' },
          { host: '/var/lib/d', container: '/d', mode: 'ro,z' },
        ],
      }),
    )

    expect(summary.mounts).toEqual({ total: 4, readOnly: 3 })
    expect(JSON.stringify(summary)).not.toContain('/var/lib')
  })
})

describe('summarizeAlert', () => {
  it('excludes error_message and redacts title, content, nodeName and containerName', () => {
    const record: NotifyAlertRecord = {
      id: 1,
      node_id: 'node-1',
      node_name: 'prod token=node-secret',
      container_id: 'cid-1',
      container_name: 'api password=container-secret',
      event_type: 'exit_nonzero',
      title: 'Container failed password=title-secret',
      content: 'Authorization: Bearer content-secret-token',
      status: 'failed',
      error_message: 'smtp failed with password=smtp-secret',
      created_at: '2026-12-23T00:00:00Z',
    }

    const summary = summarizeAlert(record)

    expect('error_message' in summary).toBe(false)
    const serialized = JSON.stringify(summary)
    expect(serialized).not.toContain('error_message')
    expect(serialized).not.toContain('smtp-secret')
    expect(serialized).not.toContain('title-secret')
    expect(serialized).not.toContain('content-secret-token')
    expect(serialized).not.toContain('node-secret')
    expect(serialized).not.toContain('container-secret')
    expect(summary.title).toContain('[REDACTED]')
    expect(summary.content).toBe('Authorization: [REDACTED]')
    expect(summary.nodeName).toBe('prod token=[REDACTED]')
    expect(summary.containerName).toBe('api password=[REDACTED]')
  })
})

describe('selectDiagnosticLogs', () => {
  it('prioritizes Error/Warn lines with +/-2 context, deduplicates and preserves chronology', () => {
    const lines = Array.from({ length: 30 }, (_, index) => `activity line ${index}`)
    lines[10] = 'ERROR database connection failed'
    lines[11] = 'WARN retrying connection'
    lines[20] = 'ERROR request timed out'
    const expectedIndices = [8, 9, 10, 11, 12, 13, 18, 19, 20, 21, 22]
    const expected = expectedIndices.map((index) => lines[index])
    const budget =
      expected.reduce((sum, line) => sum + (line ? line.length : 0), 0) + expected.length - 1

    const selected = selectDiagnosticLogs(lines, 100, budget)

    expect(selected).toEqual(expected)
    expect(new Set(selected).size).toBe(selected.length)
  })

  it('redacts a multi-line PEM block starting just before the 100-line window', () => {
    const lines = Array.from({ length: 220 }, (_, index) => `filler line ${index}`)
    lines[105] = '-----BEGIN RSA PRIVATE KEY-----'
    for (let index = 106; index <= 130; index++) {
      lines[index] = `MIIEKEYMATERIAL${index}`
    }
    lines[131] = '-----END RSA PRIVATE KEY-----'
    lines[150] = 'ERROR after key block'

    const selected = selectDiagnosticLogs(lines)
    const joined = selected.join('\n')

    expect(joined).not.toContain('BEGIN RSA PRIVATE KEY')
    expect(joined).not.toContain('KEYMATERIAL')
    expect(joined).toContain('[REDACTED]')
    expect(joined).toContain('ERROR after key block')
  })

  it('enforces the 8000-character budget while preferring recent prioritized lines', () => {
    const filler = 'x'.repeat(200)
    const lines = Array.from({ length: 120 }, (_, index) => `line ${index} ${filler}`)
    lines[119] = `ERROR final failure ${filler}`

    const selected = selectDiagnosticLogs(lines)
    const joined = selected.join('\n')

    expect(Array.from(joined).length).toBeLessThanOrEqual(DIAGNOSIS_LOG_CHAR_LIMIT)
    expect(Array.from(joined).length).toBeGreaterThan(0)
    expect(joined).toContain('ERROR final failure')
    expect(selected.length).toBeLessThan(100)
  })
})

describe('buildDiagnosisPrompt', () => {
  const target = {
    nodeId: 'node-1',
    nodeName: '主节点🚀',
    containerId: 'cid-1',
    containerName: '容器-中文😀',
  }

  it('caps the prompt at 12000 Unicode code points while preserving instructions and target metadata', () => {
    const container = summarizeContainer(makeContainerConfig({ image: 'nginx:latest', state: 'running' }))
    const alert: SafeAlertSummary = {
      eventType: 'exit_nonzero',
      createdAt: '2026-12-23T00:00:00Z',
      nodeId: 'node-1',
      nodeName: '主节点🚀',
      containerId: 'cid-1',
      containerName: '容器-中文😀',
      title: '标题😀',
      content: '告警内容😀'.repeat(2000),
    }
    const logs = Array.from({ length: 2000 }, (_, index) => `日志行😀 ${index} 中文内容`).join('\n')

    const prompt = buildDiagnosisPrompt(
      { target, container, alert, logs, notices: ['缺失日志😀'] },
      'zh-CN',
    )

    expect(Array.from(prompt).length).toBeLessThanOrEqual(DIAGNOSIS_PROMPT_CHAR_LIMIT)
    expect(prompt).toContain('你是 Rabbit Panel 的只读故障诊断助手')
    expect(prompt).toContain('## 目标信息')
    expect(prompt).toContain('主节点🚀')
    expect(prompt).toContain('容器-中文😀')
    expect(prompt).toContain('## 缺失信息提示')
    expect(prompt).toContain('## 容器状态摘要')
    expect(prompt).toContain('## 告警摘要')
    expect(prompt).toContain('日志证据（已脱敏）')
    expect(prompt).toContain('请仅输出只读分析结论。')
  })

  it('redacts secrets in evidence while preserving structured instructions and target metadata', () => {
    const prompt = buildDiagnosisPrompt(
      {
        target: { ...target, nodeName: 'master', containerName: 'web' },
        logs: [
          'DB_PASSWORD=hunter2',
          'Authorization: Bearer secret-token',
          'api_key=secret-api-key',
          '{"args":["redis-server","--requirepass","DemoValue"]}',
        ],
      },
      'en-US',
    )

    expect(prompt).not.toContain('hunter2')
    expect(prompt).not.toContain('secret-token')
    expect(prompt).not.toContain('secret-api-key')
    expect(prompt).not.toContain('DemoValue')
    expect(prompt).toContain('{"args":["redis-server","--requirepass","[REDACTED]"]}')
    expect(prompt).toContain('## Target')
    expect(prompt).toContain('Node: master')
    expect(prompt).toContain('Container: web')
    expect(prompt).toContain('Output read-only analysis only.')
  })
})
