// Shared by AI diagnosis redaction and container export masking so both
// features agree on what counts as a secret.

const SENSITIVE_KEY_SEGMENTS = new Set([
  'password', 'passwd', 'pwd', 'pass', 'token', 'secret', 'apikey', 'privatekey',
  'key', 'auth', 'authorization', 'cookie', 'credential', 'dsn', 'session', 'sessionid',
])

// Compact credential names that do not contain a splitter or camelCase boundary.
const COMPACT_SENSITIVE_KEYS = new Set([
  'pgpassword', 'mysqlpwd', 'rediscliauth', 'redisauth', 'dbpass', 'dbpassword',
  'rootpassword', 'adminpassword', 'clientsecret', 'accesskey', 'secretkey',
  'privatekey', 'authkey', 'apitoken', 'authtoken', 'sessionsecret',
])

const COMPACT_SENSITIVE_SUFFIXES = [
  'password', 'passwd', 'secret', 'token', 'apikey', 'privatekey',
]

/** Matches whole key segments (split on _ . - and camelCase) and compact credential names. */
export function isSensitiveKey(key: string): boolean {
  const normalized = key
    .replace(/([a-z0-9])([A-Z])/g, '$1_$2')
    .replace(/([A-Z])([A-Z][a-z])/g, '$1_$2')
    .toLowerCase()
  if (normalized.split(/[_.-]/).some((segment) => SENSITIVE_KEY_SEGMENTS.has(segment))) {
    return true
  }
  const compact = normalized.replace(/[_.-]/g, '')
  if (!compact) return false
  if (COMPACT_SENSITIVE_KEYS.has(compact)) return true
  return COMPACT_SENSITIVE_SUFFIXES.some((suffix) => compact.endsWith(suffix))
}

const DEFAULT_CLI_PLACEHOLDER = '[REDACTED]'

const CLI_SECRET_FLAG_PATTERN =
  '(?:--?(?:requirepass|masterauth|password|passwd|pass|token|secret|api-?key|auth))'

const CLI_SECRET_FLAGS = new Set([
  '--requirepass', '--masterauth', '--password', '-password', '--passwd', '--pass',
  '--token', '--secret', '--api-key', '--apikey', '--auth',
  '-requirepass', '-masterauth', '-passwd', '-pass', '-token', '-secret', '-api-key',
  '-apikey', '-auth',
])

const CLI_SECRET_LINE_RE = new RegExp(
  `(?<![\\w-])(${CLI_SECRET_FLAG_PATTERN})(\\s*=\\s*|\\s+)("(?:\\\\.|[^"\\\\])*"|'(?:\\\\.|[^'\\\\])*'|[^\\s,'"\\)\\]\\};]+)`,
  'gi',
)

function isPlaceholderValue(value: string, placeholder: string): boolean {
  return value === placeholder
}

/** Redacts secret CLI flag values embedded in an argv token list. */
export function redactCliSecretArgs(
  args: readonly string[],
  placeholder = DEFAULT_CLI_PLACEHOLDER,
): { args: string[]; maskedCount: number } {
  const result: string[] = []
  let maskedCount = 0
  let redactNext = false
  for (const raw of args) {
    const token = String(raw)
    if (redactNext) {
      redactNext = false
      if (!token || isPlaceholderValue(token, placeholder)) {
        result.push(token)
      } else {
        result.push(placeholder)
        maskedCount++
      }
      continue
    }
    const trimmed = token.trim()
    const lower = trimmed.toLowerCase()
    if (CLI_SECRET_FLAGS.has(lower)) {
      result.push(token)
      redactNext = true
      continue
    }
    const separator = trimmed.indexOf('=')
    if (separator > 0 && CLI_SECRET_FLAGS.has(trimmed.slice(0, separator).toLowerCase())) {
      const value = trimmed.slice(separator + 1)
      if (!value || isPlaceholderValue(value, placeholder)) {
        result.push(token)
      } else {
        result.push(`${trimmed.slice(0, separator + 1)}${placeholder}`)
        maskedCount++
      }
      continue
    }
    result.push(token)
  }
  return { args: result, maskedCount }
}

/** Redacts secret CLI flag values embedded in an arbitrary text line. */
export function redactCliSecretText(
  text: string,
  placeholder = DEFAULT_CLI_PLACEHOLDER,
): { text: string; maskedCount: number } {
  if (!text) return { text, maskedCount: 0 }
  let maskedCount = 0
  CLI_SECRET_LINE_RE.lastIndex = 0
  const output = text.replace(
    CLI_SECRET_LINE_RE,
    (full, flag: string, separator: string, rawValue: string) => {
      const quote =
        rawValue[0] === '"' || rawValue[0] === "'" ? rawValue[0] : ''
      const inner = quote ? rawValue.slice(1, -1) : rawValue
      const trimmed = inner.trim()
      if (!trimmed || isPlaceholderValue(trimmed, placeholder)) return full
      maskedCount++
      return `${flag}${separator}${quote}${placeholder}${quote}`
    },
  )
  return { text: output, maskedCount }
}

/** Redacts secret CLI flag values embedded in a command line or log line. */
export function redactCliSecretLine(line: string, placeholder = DEFAULT_CLI_PLACEHOLDER): string {
  return redactCliSecretText(line, placeholder).text
}

const URL_USERINFO_RE = /:\/\/[^@/\s:]*:[^@/\s]+@/
const PEM_PRIVATE_KEY_RE = /-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----/i
const JWT_RE = /eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+/
const PROVIDER_TOKEN_RE =
  /(?:sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9_]{16,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16}|xox[baprs]-[A-Za-z0-9-]{10,})/

/** Detects credentials embedded in a value regardless of the key it is stored under. */
export function isSensitiveValue(value: string): boolean {
  return (
    URL_USERINFO_RE.test(value) ||
    PEM_PRIVATE_KEY_RE.test(value) ||
    JWT_RE.test(value) ||
    PROVIDER_TOKEN_RE.test(value)
  )
}
