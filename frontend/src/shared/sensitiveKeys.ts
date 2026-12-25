// Shared by AI diagnosis redaction and container export masking so both
// features agree on what counts as a secret.

const SENSITIVE_KEY_SEGMENTS = new Set([
  'password', 'passwd', 'pwd', 'pass', 'token', 'secret', 'apikey', 'privatekey',
  'key', 'auth', 'authorization', 'cookie', 'credential', 'dsn', 'session', 'sessionid',
])

/** Matches whole key segments (split on _ . - and camelCase), so `keyboard` is not sensitive. */
export function isSensitiveKey(key: string): boolean {
  return key
    .replace(/([a-z0-9])([A-Z])/g, '$1_$2')
    .replace(/([A-Z])([A-Z][a-z])/g, '$1_$2')
    .toLowerCase()
    .split(/[_.-]/)
    .some((segment) => SENSITIVE_KEY_SEGMENTS.has(segment))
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
