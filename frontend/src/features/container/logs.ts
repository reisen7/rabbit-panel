import { classifyHttpStatusLevel, stripAnsi } from '@/utils/logHighlight'

export type LogLevel = 'error' | 'warn' | 'other'

export type LogFilter = 'all' | 'error' | 'warnPlus'

export interface LogEntry {
  raw: string
  plain: string
  level: LogLevel
}

const DOCKER_TIMESTAMP_PREFIX_RE = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?(?:Z|[+-]\d{2}:\d{2}) /

const ERROR_WORD_RE = /\b(?:ERROR|FATAL|PANIC|CRITICAL|ERR)\b/i
const WARN_WORD_RE = /\b(?:WARN|WARNING)\b/i
const JSON_ERROR_LEVEL_RE = /(?:^|[\s{,])["']?level["']?\s*:\s*["'](?:error|fatal|panic|critical)["']/i
const JSON_WARN_LEVEL_RE = /(?:^|[\s{,])["']?level["']?\s*:\s*["'](?:warn|warning)["']/i

const WINDOWS_RESERVED_NAME_RE = /^(?:con|prn|aux|nul|com[1-9]|lpt[1-9])$/i
const WINDOWS_ILLEGAL_CHARS_RE = /[\x00-\x1f\x7f<>:"/\\|?*]+/g

/** Removes only a leading Docker RFC3339Nano timestamp plus its single trailing space. */
export function stripDockerTimestamp(line: string): string {
  return line.replace(DOCKER_TIMESTAMP_PREFIX_RE, '')
}

export function classifyLogLevel(plain: string): LogLevel {
  if (ERROR_WORD_RE.test(plain) || JSON_ERROR_LEVEL_RE.test(plain)) return 'error'
  const httpLevel = classifyHttpStatusLevel(plain)
  if (httpLevel === 'error') return 'error'
  if (httpLevel === 'warn') return 'warn'
  if (WARN_WORD_RE.test(plain) || JSON_WARN_LEVEL_RE.test(plain)) return 'warn'
  return 'other'
}

export function makeLogEntry(raw: string): LogEntry {
  const plain = stripAnsi(raw)
  return { raw, plain, level: classifyLogLevel(plain) }
}

export function filterLogEntries(
  entries: readonly LogEntry[],
  filter: LogFilter,
  query: string,
): LogEntry[] {
  const needle = query.toLowerCase()
  return entries.filter((entry) => {
    if (filter === 'error' && entry.level !== 'error') return false
    if (filter === 'warnPlus' && entry.level === 'other') return false
    if (needle && !entry.plain.toLowerCase().includes(needle)) return false
    return true
  })
}

export function countLogLevels(entries: readonly LogEntry[]): { error: number; warn: number } {
  let error = 0
  let warn = 0
  for (const entry of entries) {
    if (entry.level === 'error') error++
    else if (entry.level === 'warn') warn++
  }
  return { error, warn }
}

export function buildLogFilename(name: string, now: Date): string {
  let sanitized = name.replace(/^\/+/, '').replace(WINDOWS_ILLEGAL_CHARS_RE, '_')
  sanitized = Array.from(sanitized).slice(0, 80).join('')
  sanitized = sanitized.replace(/[ .]+$/, '')
  const baseStem = sanitized.split('.')[0] ?? ''
  if (WINDOWS_RESERVED_NAME_RE.test(sanitized) || WINDOWS_RESERVED_NAME_RE.test(baseStem)) {
    sanitized = `_${sanitized}`
  }
  if (!sanitized) sanitized = 'container'

  const pad = (value: number) => String(value).padStart(2, '0')
  const stamp = `${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}`
    + `_${pad(now.getHours())}${pad(now.getMinutes())}${pad(now.getSeconds())}`
  return `${sanitized}_${stamp}.log`
}

export function buildLogText(entries: readonly LogEntry[]): string {
  return entries.map((entry) => entry.plain).join('\n')
}
