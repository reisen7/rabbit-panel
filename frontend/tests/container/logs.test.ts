import { describe, expect, it } from 'vitest'
import {
  buildLogFilename,
  buildLogText,
  classifyLogLevel,
  countLogLevels,
  filterLogEntries,
  makeLogEntry,
  stripDockerTimestamp,
} from '@/features/container/logs'

describe('stripDockerTimestamp', () => {
  it('removes a leading RFC3339Nano UTC timestamp and its single trailing space', () => {
    expect(stripDockerTimestamp('2026-12-23T10:15:30.123456789Z hello world')).toBe('hello world')
    expect(stripDockerTimestamp('2026-12-23T10:15:30Z hello')).toBe('hello')
  })

  it('removes a leading timestamp with a numeric offset', () => {
    expect(stripDockerTimestamp('2026-12-23T10:15:30.5+08:00 服务启动')).toBe('服务启动')
  })

  it('preserves lines without a leading Docker timestamp and later application timestamps', () => {
    expect(stripDockerTimestamp('2026-12-23 10:15:30 INFO ready')).toBe('2026-12-23 10:15:30 INFO ready')
    expect(stripDockerTimestamp('plain line')).toBe('plain line')
    expect(stripDockerTimestamp('2026-12-23T10:15:30Z 2026-12-23 10:15:30 INFO ready')).toBe(
      '2026-12-23 10:15:30 INFO ready',
    )
  })

  it('leaves a timestamp without a separating space untouched', () => {
    expect(stripDockerTimestamp('2026-12-23T10:15:30Z')).toBe('2026-12-23T10:15:30Z')
    expect(stripDockerTimestamp('2026-12-23T10:15:30Zhello')).toBe('2026-12-23T10:15:30Zhello')
  })
})

describe('classifyLogLevel', () => {
  it('classifies word-boundary level keywords case-insensitively', () => {
    expect(classifyLogLevel('ERROR boom')).toBe('error')
    expect(classifyLogLevel('fatal crash')).toBe('error')
    expect(classifyLogLevel('Panic recovered')).toBe('error')
    expect(classifyLogLevel('CRITICAL failure')).toBe('error')
    expect(classifyLogLevel('[app] err happened')).toBe('error')
    expect(classifyLogLevel('WARN slow request')).toBe('warn')
    expect(classifyLogLevel('warning: retry')).toBe('warn')
  })

  it('ignores words that merely contain level keywords', () => {
    expect(classifyLogLevel('TERROR TARGET errors warned')).toBe('other')
    expect(classifyLogLevel('information retrieval')).toBe('other')
  })

  it('classifies JSON level fields', () => {
    expect(classifyLogLevel('{"level":"error","message":"boom"}')).toBe('error')
    expect(classifyLogLevel('{"level": "fatal"}')).toBe('error')
    expect(classifyLogLevel('{"level":"warn"}')).toBe('warn')
    expect(classifyLogLevel('{"level":"WARNING"}')).toBe('warn')
    expect(classifyLogLevel('{"level":"info"}')).toBe('other')
  })

  it('classifies JSON status fields and HTTP status contexts', () => {
    expect(classifyLogLevel('{"status":503}')).toBe('error')
    expect(classifyLogLevel('{"status_code": 500}')).toBe('error')
    expect(classifyLogLevel('{"statusCode":404}')).toBe('warn')
    expect(classifyLogLevel('{"status":"ok","statusCode":204}')).toBe('other')
    expect(classifyLogLevel('HTTP/1.1" 502 Bad Gateway')).toBe('error')
    expect(classifyLogLevel('HTTP/1.1" 404 Not Found')).toBe('warn')
    expect(classifyLogLevel('| 500 | Internal Server Error |')).toBe('error')
    expect(classifyLogLevel('status=418 teapot')).toBe('warn')
  })

  it('lets error win over warn on the same line', () => {
    expect(classifyLogLevel('WARN then ERROR happened')).toBe('error')
    expect(classifyLogLevel('{"level":"warn"} status=503')).toBe('error')
    expect(classifyLogLevel('warning slow but HTTP/1.1" 500')).toBe('error')
  })

  it('does not misclassify ports, durations, byte counts or plain numbers', () => {
    expect(classifyLogLevel('listening on port 8080')).toBe('other')
    expect(classifyLogLevel('request took 500ms')).toBe('other')
    expect(classifyLogLevel('uploaded 4040 bytes')).toBe('other')
    expect(classifyLogLevel('size=500 status 503 retries=4')).toBe('other')
    expect(classifyLogLevel('version 1.2.3 build 502')).toBe('other')
  })
})

describe('makeLogEntry and ANSI handling', () => {
  it('strips ANSI for plain text while keeping raw and classifying from plain text', () => {
    const entry = makeLogEntry('\x1b[31mERROR\x1b[0m boom')
    expect(entry.raw).toBe('\x1b[31mERROR\x1b[0m boom')
    expect(entry.plain).toBe('ERROR boom')
    expect(entry.level).toBe('error')
  })
})

describe('filterLogEntries and countLogLevels', () => {
  const entries = [
    makeLogEntry('ERROR database down'),
    makeLogEntry('WARN slow query'),
    makeLogEntry('INFO ready'),
    makeLogEntry('{"level":"fatal"} crash'),
  ]

  it('filters by level', () => {
    expect(filterLogEntries(entries, 'all', '').length).toBe(4)
    expect(filterLogEntries(entries, 'error', '').map((entry) => entry.plain)).toEqual([
      'ERROR database down',
      '{"level":"fatal"} crash',
    ])
    expect(filterLogEntries(entries, 'warnPlus', '').map((entry) => entry.plain)).toEqual([
      'ERROR database down',
      'WARN slow query',
      '{"level":"fatal"} crash',
    ])
  })

  it('combines level filter with case-insensitive search', () => {
    expect(filterLogEntries(entries, 'warnPlus', 'SLOW').map((entry) => entry.plain)).toEqual([
      'WARN slow query',
    ])
    expect(filterLogEntries(entries, 'error', 'slow')).toEqual([])
    expect(filterLogEntries(entries, 'all', 'database').map((entry) => entry.plain)).toEqual([
      'ERROR database down',
    ])
  })

  it('counts error and warn entries, with error precedence', () => {
    expect(countLogLevels(entries)).toEqual({ error: 2, warn: 1 })
  })
})

describe('buildLogFilename', () => {
  const now = new Date(2026, 11, 23, 15, 30, 45)

  it('builds name_timestamp.log', () => {
    expect(buildLogFilename('web-api', now)).toBe('web-api_20261223_153045.log')
  })

  it('strips leading slashes and replaces illegal and control characters', () => {
    expect(buildLogFilename('/app/web', now)).toBe('app_web_20261223_153045.log')
    expect(buildLogFilename('my<>:"/\\|?*app', now)).toBe('my_app_20261223_153045.log')
    expect(buildLogFilename('bad\x00\x1fname', now)).toBe('bad_name_20261223_153045.log')
  })

  it('guards Windows reserved device names', () => {
    for (const name of ['CON', 'prn', 'Aux', 'nul', 'COM1', 'com9', 'LPT1', 'lpt9']) {
      const filename = buildLogFilename(name, now)
      expect(filename.startsWith(`_${name}`)).toBe(true)
      expect(filename.endsWith('_20261223_153045.log')).toBe(true)
    }
    expect(buildLogFilename('console', now)).toBe('console_20261223_153045.log')
  })

  it('guards Windows reserved device names before the first dot (L3)', () => {
    expect(buildLogFilename('CON.txt', now)).toBe('_CON.txt_20261223_153045.log')
    expect(buildLogFilename('nul.log', now)).toBe('_nul.log_20261223_153045.log')
    expect(buildLogFilename('COM1.foo', now)).toBe('_COM1.foo_20261223_153045.log')
  })

  it('strips trailing spaces and dots', () => {
    expect(buildLogFilename('app... ', now)).toBe('app_20261223_153045.log')
  })

  it('caps the container name at 80 Unicode code points', () => {
    const ascii = buildLogFilename('a'.repeat(100), now)
    expect(ascii).toBe(`${'a'.repeat(80)}_20261223_153045.log`)
    const unicode = buildLogFilename('喵'.repeat(100), now)
    expect(unicode).toBe(`${'喵'.repeat(80)}_20261223_153045.log`)
  })

  it('falls back to container when the sanitized name is empty', () => {
    expect(buildLogFilename('', now)).toBe('container_20261223_153045.log')
    expect(buildLogFilename('   ', now)).toBe('container_20261223_153045.log')
    expect(buildLogFilename('///', now)).toBe('container_20261223_153045.log')
    expect(buildLogFilename('...', now)).toBe('container_20261223_153045.log')
  })
})

describe('buildLogText', () => {
  it('joins stripped plain lines with newlines without redaction', () => {
    const entries = [
      makeLogEntry('\x1b[31mERROR\x1b[0m token=secret'),
      makeLogEntry('{"level":"warn","msg":"keep me"}'),
    ]
    expect(buildLogText(entries)).toBe('ERROR token=secret\n{"level":"warn","msg":"keep me"}')
  })
})
