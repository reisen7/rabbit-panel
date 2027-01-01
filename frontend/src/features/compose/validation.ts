import { isAlias, isMap, isPair, isScalar, isSeq, parseDocument, type Document } from 'yaml'
import { isSensitiveValue } from '@/shared/sensitiveKeys'

export interface ComposeValidationIssue {
  severity: 'error' | 'warning'
  message: string
  line?: number
  column?: number
  code: 'yaml_syntax' | 'invalid_root' | 'missing_services' | 'undefined_env_var'
}

export interface ComposeValidationResult {
  valid: boolean
  errors: ComposeValidationIssue[]
  warnings: ComposeValidationIssue[]
  referencedVars: string[]
  missingVars: string[]
}

const VAR_NAME_RE = /^[A-Za-z_][A-Za-z0-9_]*$/
const VAR_NAME_START_RE = /^([A-Za-z_][A-Za-z0-9_]*)/
const SECRET_KEY_RE = /PASS|PWD|SECRET|TOKEN|KEY|AUTH|CREDENTIAL|PRIVATE|CERT|DSN|COOKIE|SESSION/i
const MASKED_VALUE = '••••••••'

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function unescapeDoubleQuoted(value: string): string {
  let result = ''
  for (let i = 0; i < value.length; i++) {
    const ch = value[i]
    if (ch !== '\\' || i + 1 >= value.length) {
      result += ch
      continue
    }
    const next = value[i + 1]
    if (next === 'n') {
      result += '\n'
      i++
    } else if (next === '"') {
      result += '"'
      i++
    } else if (next === '\\') {
      result += '\\'
      i++
    } else {
      result += ch
    }
  }
  return result
}

function findClosingQuoteAt(text: string, quoteStart: number, quote: "'" | '"'): number {
  for (let i = quoteStart + 1; i < text.length; i++) {
    const ch = text[i]
    if (
      ch === '\\' &&
      i + 1 < text.length &&
      (quote === '"' || text[i + 1] === "'" || text[i + 1] === '\\')
    ) {
      i++
      continue
    }
    if (ch === quote) return i
  }
  return -1
}

function findClosingQuote(raw: string, quote: "'" | '"'): number {
  if (raw[0] !== quote) return -1
  return findClosingQuoteAt(raw, 0, quote)
}

function hasValidQuotedSuffix(valueRaw: string, closeIdx: number): boolean {
  return /^[ \t]*(?:#[^\r\n]*)?$/.test(valueRaw.slice(closeIdx + 1))
}

function parseDotEnvValue(rawValue: string): string {
  const trimmed = rawValue.trim()
  if (trimmed.startsWith('"')) {
    const close = findClosingQuote(trimmed, '"')
    if (close > 0) return unescapeDoubleQuoted(trimmed.slice(1, close))
  } else if (trimmed.startsWith("'")) {
    const close = findClosingQuote(trimmed, "'")
    if (close > 0) return trimmed.slice(1, close)
  }
  const commentIndex = trimmed.search(/\s+#/)
  const value = commentIndex === -1 ? trimmed : trimmed.slice(0, commentIndex).trim()
  return value
}

interface DotEnvAssignment {
  prefix: string
  rawKey: string
  spacing: string
  valueRaw: string
  value: string
}

interface DotEnvSegment {
  raw: string
  eol: string
  assignment: DotEnvAssignment | null
  unclosedQuote: boolean
  malformed: boolean
}

function splitDotEnvAssignment(raw: string): DotEnvAssignment | null {
  let firstLine = raw
  const newline = raw.indexOf('\n')
  if (newline !== -1) {
    firstLine = raw.slice(0, newline)
    if (firstLine.endsWith('\r')) firstLine = firstLine.slice(0, -1)
  }
  const trimmedStart = firstLine.trimStart()
  if (!trimmedStart || trimmedStart.startsWith('#')) return null
  const leading = firstLine.slice(0, firstLine.length - trimmedStart.length)
  let rest = trimmedStart
  let exportPrefix = ''
  const exportMatch = /^export\s+/.exec(rest)
  if (exportMatch) {
    exportPrefix = exportMatch[0]
    rest = rest.slice(exportPrefix.length)
  }
  const separator = rest.indexOf('=')
  if (separator === -1) return null
  const rawKey = rest.slice(0, separator)
  const key = rawKey.trim()
  if (!key || /\s/.test(key)) return null
  const valueIndex = leading.length + exportPrefix.length + separator + 1
  const valueRaw = raw.slice(valueIndex)
  const spacingMatch = /^([ \t]*)([\s\S]*)$/.exec(valueRaw)
  const spacing = spacingMatch?.[1] ?? ''
  const normalizedValueRaw = spacingMatch?.[2] ?? valueRaw
  return {
    prefix: leading + exportPrefix,
    rawKey,
    spacing,
    valueRaw: normalizedValueRaw,
    value: parseDotEnvValue(normalizedValueRaw),
  }
}

function isMalformedDotEnvSegment(raw: string, assignment: DotEnvAssignment | null): boolean {
  const firstLine = raw.split('\n', 1)[0] ?? ''
  const trimmedStart = firstLine.trimStart()
  if (!trimmedStart || trimmedStart.startsWith('#')) return false
  if (!firstLine.includes('=')) return true
  if (!assignment) return true
  return !VAR_NAME_RE.test(assignment.rawKey.trim())
}

function scanDotEnvSegments(content: string): DotEnvSegment[] {
  const segments: DotEnvSegment[] = []
  let pos = 0
  while (pos < content.length) {
    const lineEnd = content.indexOf('\n', pos)
    let rawEnd: number
    let eol: string
    let nextPos: number
    if (lineEnd === -1) {
      rawEnd = content.length
      eol = ''
      nextPos = content.length
    } else if (lineEnd > pos && content[lineEnd - 1] === '\r') {
      rawEnd = lineEnd - 1
      eol = '\r\n'
      nextPos = lineEnd + 1
    } else {
      rawEnd = lineEnd
      eol = '\n'
      nextPos = lineEnd + 1
    }
    let raw = content.slice(pos, rawEnd)
    const initial = splitDotEnvAssignment(raw)
    const quote: '"' | "'" | null = initial?.valueRaw.startsWith('"')
      ? '"'
      : initial?.valueRaw.startsWith("'")
        ? "'"
        : null
    let closed = quote === null || findClosingQuoteAt(initial!.valueRaw, 0, quote) !== -1
    if (quote && !closed) {
      while (nextPos < content.length) {
        const nextLineEnd = content.indexOf('\n', nextPos)
        let nextRawEnd: number
        let nextEol: string
        let afterNext: number
        if (nextLineEnd === -1) {
          nextRawEnd = content.length
          nextEol = ''
          afterNext = content.length
        } else if (nextLineEnd > nextPos && content[nextLineEnd - 1] === '\r') {
          nextRawEnd = nextLineEnd - 1
          nextEol = '\r\n'
          afterNext = nextLineEnd + 1
        } else {
          nextRawEnd = nextLineEnd
          nextEol = '\n'
          afterNext = nextLineEnd + 1
        }
        raw += eol + content.slice(nextPos, nextRawEnd)
        eol = nextEol
        nextPos = afterNext
        const currentValueRaw = splitDotEnvAssignment(raw)?.valueRaw ?? ''
        if (findClosingQuoteAt(currentValueRaw, 0, quote) !== -1) {
          closed = true
          break
        }
      }
    }
    const assignment = splitDotEnvAssignment(raw)
    let malformed = isMalformedDotEnvSegment(raw, assignment)
    if (quote !== null && closed) {
      const currentValueRaw = assignment?.valueRaw ?? ''
      const closeIdx = findClosingQuoteAt(currentValueRaw, 0, quote)
      if (closeIdx === -1 || !hasValidQuotedSuffix(currentValueRaw, closeIdx)) {
        malformed = true
      }
    }
    segments.push({
      raw,
      eol,
      assignment,
      unclosedQuote: quote !== null && !closed,
      malformed,
    })
    pos = nextPos
  }
  return segments
}

export function parseDotEnv(content: string): Record<string, string> {
  const result: Record<string, string> = {}
  for (const segment of scanDotEnvSegments(content)) {
    const assignment = segment.assignment
    if (!assignment) continue
    const key = assignment.rawKey.trim()
    if (!key) continue
    result[key] = assignment.value
  }
  return result
}

function findClosingBrace(line: string, start: number): number {
  let depth = 1
  for (let i = start; i < line.length; i++) {
    if (line[i] === '{') depth++
    else if (line[i] === '}') {
      depth--
      if (depth === 0) return i
    }
  }
  return -1
}

function stripYamlInlineComment(line: string): string {
  let quote: '"' | "'" | null = null
  for (let i = 0; i < line.length; i++) {
    const ch = line[i]
    if (quote) {
      if (quote === '"' && ch === '\\') {
        i++
        continue
      }
      if (ch === quote) quote = null
      continue
    }
    if (ch === '"' || ch === "'") {
      quote = ch
      continue
    }
    if (ch === '#' && (i === 0 || /\s/.test(line[i - 1]!))) {
      return line.slice(0, i)
    }
  }
  return line
}

function classifyInterpolation(inner: string): { name: string; hasDefault: boolean; fallbackExpr?: string } | null {
  const match = VAR_NAME_START_RE.exec(inner)
  if (!match) return null
  const name = match[1]
  if (!name || !VAR_NAME_RE.test(name)) return null
  const rest = inner.slice(name.length)
  if (rest.startsWith(':-') || rest.startsWith(':+')) {
    return { name, hasDefault: true, fallbackExpr: rest.slice(2) }
  }
  if (rest.startsWith('-') || rest.startsWith('+')) {
    return { name, hasDefault: true, fallbackExpr: rest.slice(1) }
  }
  return { name, hasDefault: false }
}

function scanInterpolationText(
  text: string,
  addRequired: (name: string) => void,
  addOptional: (name: string) => void,
): void {
  let i = 0
  while (i < text.length) {
    if (text[i] !== '$') {
      i++
      continue
    }
    let runEnd = i
    while (runEnd < text.length && text[runEnd] === '$') runEnd++
    const runLength = runEnd - i
    i = runEnd
    // Every pair of dollars is an escaped literal; only an odd trailing dollar interpolates.
    if (runLength % 2 === 0 || i >= text.length) continue
    if (text[i] === '{') {
      const close = findClosingBrace(text, i + 1)
      if (close === -1) break
      const parsed = classifyInterpolation(text.slice(i + 1, close))
      i = close + 1
      if (!parsed) continue
      if (parsed.hasDefault) {
        addOptional(parsed.name)
        if (parsed.fallbackExpr) {
          scanInterpolationText(parsed.fallbackExpr, addRequired, addOptional)
        }
      } else {
        addRequired(parsed.name)
      }
    } else {
      const match = VAR_NAME_START_RE.exec(text.slice(i))
      const name = match?.[1]
      if (!name) continue
      addRequired(name)
      i += name.length
    }
  }
}

export function extractComposeEnvVars(yamlContent: string): { required: string[]; optional: string[] } {
  const required = new Set<string>()
  const optional = new Set<string>()
  const addRequired = (name: string) => {
    optional.delete(name)
    required.add(name)
  }
  const addOptional = (name: string) => {
    if (!required.has(name)) optional.add(name)
  }

  for (const rawLine of yamlContent.split(/\r?\n/)) {
    const line = stripYamlInlineComment(rawLine)
    if (!line.trim()) continue
    scanInterpolationText(line, addRequired, addOptional)
  }

  return { required: [...required], optional: [...optional] }
}

export function validateComposeYaml(yamlContent: string, envContent = ''): ComposeValidationResult {
  if (yamlContent.trim() === '') {
    return {
      valid: false,
      errors: [{ severity: 'error', code: 'invalid_root', message: 'Compose file is empty' }],
      warnings: [],
      referencedVars: [],
      missingVars: [],
    }
  }

  const errors: ComposeValidationIssue[] = []
  const warnings: ComposeValidationIssue[] = []
  const doc = parseDocument(yamlContent, { prettyErrors: true })

  if (doc.errors.length > 0) {
    for (const error of doc.errors) {
      const position = error.linePos?.[0]
      errors.push({
        severity: 'error',
        code: 'yaml_syntax',
        message: error.message,
        ...(position ? { line: position.line, column: position.col } : {}),
      })
    }
  } else {
    let root: unknown
    try {
      root = doc.toJS()
    } catch (error) {
      errors.push({
        severity: 'error',
        code: 'yaml_syntax',
        message: error instanceof Error ? error.message : 'Invalid YAML document',
      })
    }
    if (errors.length === 0) {
      if (!isPlainObject(root)) {
        errors.push({
          severity: 'error',
          code: 'invalid_root',
          message: 'Compose file root must be a mapping',
        })
      } else {
        const services = root.services
        if (!isPlainObject(services) || Object.keys(services).length === 0) {
          warnings.push({
            severity: 'warning',
            code: 'missing_services',
            message: 'Compose file does not define any services',
          })
        }
      }
    }
  }

  const { required, optional } = extractComposeEnvVars(yamlContent)
  const definedEnv = parseDotEnv(envContent)
  const missingVars: string[] = []
  for (const name of required) {
    if (!Object.prototype.hasOwnProperty.call(definedEnv, name)) {
      missingVars.push(name)
      warnings.push({
        severity: 'warning',
        code: 'undefined_env_var',
        message: `Environment variable ${name} is not defined`,
      })
    }
  }

  return {
    valid: errors.length === 0,
    errors,
    warnings,
    referencedVars: [...required, ...optional],
    missingVars,
  }
}

function splitInlineComment(rest: string): { value: string; comment: string } {
  const trimmedStart = rest.trimStart()
  if (trimmedStart.startsWith('"') || trimmedStart.startsWith("'")) {
    const quote = trimmedStart[0] as "'" | '"'
    const close = findClosingQuote(trimmedStart, quote)
    if (close > 0) {
      const tail = trimmedStart.slice(close + 1)
      return {
        value: trimmedStart.slice(0, close + 1),
        comment: tail.includes('#') ? tail : '',
      }
    }
  }
  const match = /\s+#/.exec(rest)
  if (!match) return { value: rest, comment: '' }
  return { value: rest.slice(0, match.index), comment: rest.slice(match.index) }
}

function isEmptyEnvValue(rest: string): boolean {
  const trimmed = rest.trim()
  if (!trimmed) return true
  if (trimmed.startsWith('"') || trimmed.startsWith("'")) {
    const quote = trimmed[0] as '"' | "'"
    const close = findClosingQuote(trimmed, quote)
    if (close > 0 && trimmed.slice(1, close).trim() === '') return true
  }
  return false
}

function maskDotEnvSegment(segment: DotEnvSegment): string {
  const assignment = segment.assignment
  if (!assignment) return segment.raw + segment.eol
  const key = assignment.rawKey.trim()
  const sensitive = SECRET_KEY_RE.test(key) || isSensitiveValue(assignment.value)
  if (!key || !sensitive) return segment.raw + segment.eol
  if (isEmptyEnvValue(assignment.valueRaw)) return segment.raw + segment.eol
  const { value, comment } = splitInlineComment(assignment.valueRaw)
  if (value.trim() === '') return segment.raw + segment.eol
  return `${assignment.prefix}${assignment.rawKey}=${assignment.spacing}${MASKED_VALUE}${comment}${segment.eol}`
}

export function maskDotEnvSecrets(content: string): string {
  return scanDotEnvSegments(content).map(maskDotEnvSegment).join('')
}

/**
 * Strips every value from a .env file so only defined key names ("KEY=") are
 * shared as AI context—never leaking raw credentials or configuration values.
 */
export function stripDotEnvValues(content: string): string {
  const keys = new Set<string>()
  for (const segment of scanDotEnvSegments(content)) {
    if (segment.unclosedQuote || segment.malformed) break
    const assignment = segment.assignment
    if (!assignment) continue
    const key = assignment.rawKey.trim()
    if (!VAR_NAME_RE.test(key)) continue
    keys.add(key)
  }
  return [...keys].map((key) => `${key}=`).join('\n')
}

const AI_PLACEHOLDER_ONLY_RE = /^(?:\$\{[A-Za-z_][A-Za-z0-9_]*\}|\$[A-Za-z_][A-Za-z0-9_]*|\[REDACTED\])$/
const AI_CLI_FLAG_NAMES = new Set([
  '--requirepass',
  '--password',
  '-password',
  '--passwd',
  '--pass',
  '--secret',
  '--token',
  '--api-key',
  '--apikey',
  '--auth',
  '--masterauth',
])
const AI_REDIS_CLI_BINARIES = new Set(['redis-cli', 'redis-benchmark', 'valkey-cli'])
const AI_REDIS_CLI_NAME_RE = /(?:^|[^A-Za-z0-9_])(?:redis-cli|redis-benchmark|valkey-cli)(?=$|[^A-Za-z0-9_])/i
const AI_CLI_INLINE_RE = /(?<![\w-])(--?(?:requirepass|masterauth|password|passwd|pass|secret|token|api-?key|auth)|-a(?![A-Za-z0-9_-]))(\s*=\s*|\s+)("(?:\\.|[^"\\\r\n])*"|'(?:\\.|[^'\\\r\n])*'|[^\s'"`;&|\r\n]+)/gi
const AI_URL_USERINFO_RE = /([a-zA-Z][a-zA-Z0-9+.-]*:\/\/)([^@/\s]*:[^@/\s]*)@/g

function isAiPlaceholderValue(value: string): boolean {
  const trimmed = value.trim()
  return trimmed === '' || AI_PLACEHOLDER_ONLY_RE.test(trimmed)
}

function isRedisCliBinaryToken(value: string): boolean {
  const base = value
    .trim()
    .replace(/^["']|["']$/g, '')
    .replace(/\\/g, '/')
    .split('/')
    .pop()
    ?.toLowerCase() ?? ''
  return AI_REDIS_CLI_BINARIES.has(base) || AI_REDIS_CLI_BINARIES.has(base.replace(/\.exe$/, ''))
}

function precedingSegmentHasRedisCli(text: string, index: number): boolean {
  let start = index
  while (start > 0) {
    const ch = text[start - 1]
    if (ch === '\n' || ch === '\r' || ch === ';' || ch === '|' || ch === '&' || ch === ']') break
    start--
  }
  return AI_REDIS_CLI_NAME_RE.test(text.slice(start, index))
}

const AI_ASSIGNMENT_RE =
  /(^|[\s"'`(;&|])([A-Za-z_][A-Za-z0-9_.-]*)(=)("(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[^\s"'`;|&)]+)/g

function scrubCliAssignments(text: string): string {
  return text.replace(
    AI_ASSIGNMENT_RE,
    (full, prefix: string, key: string, equals: string, rawValue: string) => {
      if (!SECRET_KEY_RE.test(key)) return full
      const quote = rawValue[0] === '"' || rawValue[0] === "'" ? rawValue[0] : ''
      const inner = quote ? rawValue.slice(1, -1) : rawValue
      if (isAiPlaceholderValue(inner)) return full
      return `${prefix}${key}${equals}${quote}[REDACTED]${quote}`
    },
  )
}

function scrubCliCommandString(text: string): string {
  let out = text.replace(AI_URL_USERINFO_RE, '$1[REDACTED]@')
  out = out.replace(
    AI_CLI_INLINE_RE,
    (full, flag: string, sep: string, rawValue: string, offset: number, source: string) => {
      if (flag.toLowerCase() === '-a' && !precedingSegmentHasRedisCli(source, offset)) {
        return full
      }
      const quote = rawValue[0] === '"' || rawValue[0] === "'" ? rawValue[0] : ''
      if (quote) {
        const inner = rawValue.slice(1, -1)
        if (isAiPlaceholderValue(inner)) return full
        return `${flag}${sep}${quote}[REDACTED]${quote}`
      }
      if (isAiPlaceholderValue(rawValue)) return full
      if (
        rawValue.startsWith('[REDACTED]') &&
        /^[)\]},]+$/.test(rawValue.slice('[REDACTED]'.length))
      ) {
        return full
      }
      const trailingMatch = /[)\]},]+$/.exec(rawValue)
      const trailing = trailingMatch?.[0] ?? ''
      const core = rawValue.slice(0, rawValue.length - trailing.length)
      if (!core) return `${flag}${sep}[REDACTED]`
      if (isAiPlaceholderValue(core)) return full
      return `${flag}${sep}[REDACTED]${trailing}`
    },
  )
  return scrubCliAssignments(out)
}

function resolveYamlNode(node: unknown, doc: Document): unknown {
  let current = node
  for (let guard = 0; isAlias(current) && guard < 32; guard++) {
    const target = current.resolve(doc)
    if (!target) return current
    current = target
  }
  return current
}

function scrubCommandNode(node: unknown, doc: Document): void {
  const resolved = resolveYamlNode(node, doc)
  if (isScalar(resolved) && typeof resolved.value === 'string') {
    resolved.value = scrubCliCommandString(resolved.value)
    return
  }
  if (!isSeq(resolved)) return
  let redactNext = false
  let isRedisCli = false
  for (const rawItem of resolved.items) {
    const item = resolveYamlNode(rawItem, doc)
    if (!isScalar(item)) {
      redactNext = false
      continue
    }
    if (redactNext) {
      if (item.value != null && !isAiPlaceholderValue(String(item.value))) {
        item.value = '[REDACTED]'
      }
      redactNext = false
      continue
    }
    if (typeof item.value !== 'string') continue
    const raw = item.value
    if (isRedisCliBinaryToken(raw)) isRedisCli = true
    const lower = raw.trim().toLowerCase()
    if (AI_CLI_FLAG_NAMES.has(lower) || (isRedisCli && lower === '-a')) {
      redactNext = true
      continue
    }
    const eqIdx = raw.indexOf('=')
    if (eqIdx > 0) {
      const flag = raw.slice(0, eqIdx).trim().toLowerCase()
      if (AI_CLI_FLAG_NAMES.has(flag) || (isRedisCli && flag === '-a')) {
        const val = raw.slice(eqIdx + 1)
        if (!isAiPlaceholderValue(val)) {
          item.value = `${raw.slice(0, eqIdx + 1)}[REDACTED]`
        }
        continue
      }
    }
    item.value = scrubCliCommandString(raw)
  }
}

function scrubEnvironmentNode(node: unknown, doc: Document, seen: Set<unknown> = new Set()): void {
  const resolved = resolveYamlNode(node, doc)
  if (isSeq(resolved)) {
    for (const rawItem of resolved.items) {
      const item = resolveYamlNode(rawItem, doc)
      if (!isScalar(item) || typeof item.value !== 'string') continue
      const eqIdx = item.value.indexOf('=')
      if (eqIdx <= 0) continue
      const key = item.value.slice(0, eqIdx).trim()
      const val = item.value.slice(eqIdx + 1)
      if (!key || isAiPlaceholderValue(val)) continue
      item.value = `${item.value.slice(0, eqIdx + 1)}[REDACTED]`
    }
    return
  }
  if (!isMap(resolved)) return
  if (seen.has(resolved)) return
  seen.add(resolved)
  for (const pair of resolved.items) {
    if (!isPair(pair)) continue
    const rawKey = isScalar(pair.key) ? String(pair.key.value ?? '').trim() : ''
    if (rawKey === '<<') {
      const mergeValue = resolveYamlNode(pair.value, doc)
      if (isSeq(mergeValue)) {
        for (const item of mergeValue.items) scrubEnvironmentNode(item, doc, seen)
      } else {
        scrubEnvironmentNode(mergeValue, doc, seen)
      }
      continue
    }
    const value = resolveYamlNode(pair.value, doc)
    if (!isScalar(value)) continue
    const val = value.value
    if (val === null || val === undefined) continue
    if (!isAiPlaceholderValue(String(val))) {
      value.value = '[REDACTED]'
    }
  }
}

function scrubHealthcheckNode(
  node: unknown,
  doc: Document,
  healthSeen: Set<unknown> = new Set(),
): void {
  const resolved = resolveYamlNode(node, doc)
  if (!isMap(resolved)) {
    scrubYamlNode(resolved, doc)
    return
  }
  if (healthSeen.has(resolved)) return
  healthSeen.add(resolved)
  for (const pair of resolved.items) {
    if (!isPair(pair)) continue
    const key = isScalar(pair.key) ? String(pair.key.value ?? '').trim().toLowerCase() : ''
    if (key === '<<') {
      const mergeValue = resolveYamlNode(pair.value, doc)
      if (isSeq(mergeValue)) {
        for (const item of mergeValue.items) scrubHealthcheckNode(item, doc, healthSeen)
      } else {
        scrubHealthcheckNode(mergeValue, doc, healthSeen)
      }
      continue
    }
    if (key === 'test') {
      scrubCommandNode(pair.value, doc)
      continue
    }
    if (SECRET_KEY_RE.test(key)) {
      const value = resolveYamlNode(pair.value, doc)
      if (isScalar(value) && value.value != null) {
        if (!isAiPlaceholderValue(String(value.value))) value.value = '[REDACTED]'
        continue
      }
    }
    scrubYamlNode(pair.value, doc)
  }
}

function scrubYamlNode(node: unknown, doc: Document, seen: Set<unknown> = new Set()): void {
  const resolved = resolveYamlNode(node, doc)
  if (isMap(resolved)) {
    if (seen.has(resolved)) return
    seen.add(resolved)
    for (const pair of resolved.items) {
      if (!isPair(pair)) continue
      const key = isScalar(pair.key) ? String(pair.key.value ?? '').trim().toLowerCase() : ''
      if (key === 'environment') {
        scrubEnvironmentNode(pair.value, doc)
        continue
      }
      if (key === 'command' || key === 'entrypoint') {
        scrubCommandNode(pair.value, doc)
        continue
      }
      if (key === 'healthcheck') {
        scrubHealthcheckNode(pair.value, doc)
        continue
      }
      const value = resolveYamlNode(pair.value, doc)
      if (SECRET_KEY_RE.test(key) && isScalar(value) && value.value != null) {
        if (!isAiPlaceholderValue(String(value.value))) {
          value.value = '[REDACTED]'
        }
        continue
      }
      scrubYamlNode(pair.value, doc, seen)
    }
    return
  }
  if (isSeq(resolved)) {
    if (seen.has(resolved)) return
    seen.add(resolved)
    for (const item of resolved.items) {
      const resolvedItem = resolveYamlNode(item, doc)
      if (isScalar(resolvedItem) && typeof resolvedItem.value === 'string') {
        resolvedItem.value = scrubCliCommandString(resolvedItem.value)
      } else {
        scrubYamlNode(resolvedItem, doc, seen)
      }
    }
    return
  }
  if (isScalar(resolved) && typeof resolved.value === 'string') {
    resolved.value = scrubCliCommandString(resolved.value)
  }
}

/**
 * Structurally sanitizes Compose YAML before sending it as optional AI context:
 * redacts all literal environment values (preserving ${VAR} references), CLI secret
 * flags (--requirepass, --password, etc.), multiline sensitive scalars, health checks
 * and anchored/aliased command arrays, and URLs.
 * Returns null when the draft cannot be parsed safely so callers never send raw YAML.
 */
export function sanitizeComposeYamlForAi(yamlContent: string): string | null {
  if (!yamlContent.trim()) return ''
  const doc = parseDocument(yamlContent, { prettyErrors: true })
  if (doc.errors.length > 0) return null
  if (!doc.contents) return ''
  try {
    scrubYamlNode(doc.contents, doc)
    return doc.toString().trim()
  } catch {
    return null
  }
}
