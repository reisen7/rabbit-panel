import { isMap, isPair, isScalar, isSeq, parseDocument } from 'yaml'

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

function findClosingQuote(raw: string, quote: "'" | '"'): number {
  for (let i = 1; i < raw.length; i++) {
    const ch = raw[i]
    if (quote === '"' && ch === '\\') {
      i++
      continue
    }
    if (ch === quote) return i
  }
  return -1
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

export function parseDotEnv(content: string): Record<string, string> {
  const result: Record<string, string> = {}
  for (const rawLine of content.split(/\r?\n/)) {
    let line = rawLine.trimStart()
    if (!line || line.startsWith('#')) continue
    if (/^export\s+/.test(line)) line = line.replace(/^export\s+/, '')
    const separator = line.indexOf('=')
    if (separator === -1) continue
    const key = line.slice(0, separator).trim()
    if (!key || /\s/.test(key)) continue
    result[key] = parseDotEnvValue(line.slice(separator + 1))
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

function maskDotEnvLine(line: string): string {
  if (line.trimStart().startsWith('#')) return line
  const match = /^(\s*(?:export\s+)?)([^=]*)(=)(\s*)([\s\S]*)$/.exec(line)
  if (!match) return line
  const prefix = match[1] ?? ''
  const rawKey = match[2] ?? ''
  const equals = match[3] ?? ''
  const spacing = match[4] ?? ''
  const rest = match[5] ?? ''
  const key = rawKey.trim()
  if (!key || !SECRET_KEY_RE.test(key)) return line
  if (isEmptyEnvValue(rest)) return line
  const { value, comment } = splitInlineComment(rest)
  if (value.trim() === '') return line
  return `${prefix}${rawKey}${equals}${spacing}${MASKED_VALUE}${comment}`
}

export function maskDotEnvSecrets(content: string): string {
  const parts = content.split(/(\r?\n)/)
  return parts.map((part, index) => (index % 2 === 0 ? maskDotEnvLine(part) : part)).join('')
}

/**
 * Strips every value from a .env file so only defined key names ("KEY=") are
 * shared as AI context—never leaking raw credentials or configuration values.
 */
export function stripDotEnvValues(content: string): string {
  const keys = Object.keys(parseDotEnv(content))
  return keys.map((key) => `${key}=`).join('\n')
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
const AI_CLI_INLINE_RE = /(--?(?:requirepass|password|passwd|pass|secret|token|api-?key|auth|masterauth))(\s*=\s*|\s+)("(?:\\.|[^"\r\n])*"|'(?:\\.|[^'\r\n])*'|[^\s,'"\)\]]+)/gi
const AI_URL_USERINFO_RE = /([a-zA-Z][a-zA-Z0-9+.-]*:\/\/)([^@/\s]*:[^@/\s]*)@/g

function isAiPlaceholderValue(value: string): boolean {
  const trimmed = value.trim()
  return trimmed === '' || AI_PLACEHOLDER_ONLY_RE.test(trimmed)
}

function scrubCliCommandString(text: string): string {
  let out = text.replace(AI_URL_USERINFO_RE, '$1[REDACTED]@')
  out = out.replace(AI_CLI_INLINE_RE, (full, flag: string, sep: string, val: string) => {
    const clean = val.replace(/^["']|["']$/g, '')
    if (isAiPlaceholderValue(clean)) return full
    return `${flag}${sep}[REDACTED]`
  })
  return out
}

function scrubCommandNode(node: unknown): void {
  if (isScalar(node) && typeof node.value === 'string') {
    node.value = scrubCliCommandString(node.value)
    return
  }
  if (!isSeq(node)) return
  let redactNext = false
  for (const item of node.items) {
    if (!isScalar(item) || typeof item.value !== 'string') {
      redactNext = false
      continue
    }
    const raw = item.value
    if (redactNext) {
      if (!isAiPlaceholderValue(raw)) item.value = '[REDACTED]'
      redactNext = false
      continue
    }
    const lower = raw.trim().toLowerCase()
    if (AI_CLI_FLAG_NAMES.has(lower)) {
      redactNext = true
      continue
    }
    const eqIdx = raw.indexOf('=')
    if (eqIdx > 0 && AI_CLI_FLAG_NAMES.has(raw.slice(0, eqIdx).trim().toLowerCase())) {
      const val = raw.slice(eqIdx + 1)
      if (!isAiPlaceholderValue(val)) {
        item.value = `${raw.slice(0, eqIdx + 1)}[REDACTED]`
      }
      continue
    }
    item.value = scrubCliCommandString(raw)
  }
}

function scrubEnvironmentNode(node: unknown): void {
  if (isSeq(node)) {
    for (const item of node.items) {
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
  if (isMap(node)) {
    for (const pair of node.items) {
      if (!isPair(pair) || !isScalar(pair.value)) continue
      const val = pair.value.value
      if (val === null || val === undefined) continue
      const str = String(val)
      if (!isAiPlaceholderValue(str)) {
        pair.value.value = '[REDACTED]'
      }
    }
  }
}

function scrubYamlNode(node: unknown): void {
  if (isMap(node)) {
    for (const pair of node.items) {
      if (!isPair(pair)) continue
      const key = isScalar(pair.key) ? String(pair.key.value ?? '').trim().toLowerCase() : ''
      if (key === 'environment') {
        scrubEnvironmentNode(pair.value)
        continue
      }
      if (key === 'command' || key === 'entrypoint') {
        scrubCommandNode(pair.value)
        continue
      }
      if (SECRET_KEY_RE.test(key) && isScalar(pair.value) && pair.value.value != null) {
        if (!isAiPlaceholderValue(String(pair.value.value))) {
          pair.value.value = '[REDACTED]'
        }
        continue
      }
      scrubYamlNode(pair.value)
    }
    return
  }
  if (isSeq(node)) {
    for (const item of node.items) {
      scrubYamlNode(item)
    }
    return
  }
  if (isScalar(node) && typeof node.value === 'string') {
    node.value = scrubCliCommandString(node.value)
  }
}

/**
 * Structurally sanitizes Compose YAML before sending it as optional AI context:
 * redacts all literal environment values (preserving ${VAR} references), CLI secret
 * flags (--requirepass, --password, etc.), multiline sensitive scalars, and URLs.
 */
export function sanitizeComposeYamlForAi(yamlContent: string): string {
  if (!yamlContent.trim()) return ''
  const doc = parseDocument(yamlContent, { prettyErrors: true })
  if (doc.errors.length === 0 && doc.contents) {
    scrubYamlNode(doc.contents)
    return doc.toString().trim()
  }
  // Fallback line scrubbing if the user's draft currently has YAML syntax errors.
  return yamlContent
    .split(/\r?\n/)
    .map((line) => {
      const envItem = /^(\s*-\s*["']?[A-Za-z_][A-Za-z0-9_]*=)(.+?)(["']?\s*)$/.exec(line)
      if (envItem && !isAiPlaceholderValue(envItem[2] ?? '')) {
        return `${envItem[1]}[REDACTED]${envItem[3]}`
      }
      const keyVal = /^(\s*["']?[A-Za-z0-9_.-]*(?:PASS|PWD|SECRET|TOKEN|KEY|AUTH|CREDENTIAL|PRIVATE|CERT|DSN|COOKIE|SESSION)[A-Za-z0-9_.-]*["']?\s*:\s*)(.+)$/.exec(line)
      if (keyVal && !isAiPlaceholderValue(keyVal[2] ?? '')) {
        return `${keyVal[1]}[REDACTED]`
      }
      return scrubCliCommandString(line)
    })
    .join('\n')
    .trim()
}
