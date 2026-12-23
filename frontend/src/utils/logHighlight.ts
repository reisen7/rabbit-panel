/**
 * Safe, dependency-free log colorizer.
 *
 * Rendering is a three-step pipeline:
 * 1. Tokenize the raw line into plain-text tokens (ANSI SGR state machine or
 *    semantic plain-text matching).
 * 2. Split each token's text for case-insensitive search highlighting and
 *    HTML-escape every fragment.
 * 3. Wrap tokens in style spans and concatenate.
 *
 * Search highlighting never touches generated HTML, so searching for words
 * like `span` or `class` cannot corrupt the markup.
 */

export interface LogRenderOptions {
  colorize?: boolean
  searchQuery?: string
}

interface LogToken {
  text: string
  className?: string
  style?: string
}

interface AnsiState {
  fg: string | null
  bg: string | null
  bold: boolean
  dim: boolean
  italic: boolean
  underline: boolean
}

interface SemanticMatch {
  start: number
  end: number
  className: string
  priority: number
}

const HIGHLIGHT_CLASS = 'rounded-xs bg-amber-400/35 px-0.5 text-amber-100'

const CLASS_TIMESTAMP = 'text-sky-400/75'
const CLASS_LEVEL_ERROR = 'text-red-400 font-semibold'
const CLASS_LEVEL_WARN = 'text-amber-400 font-semibold'
const CLASS_LEVEL_INFO = 'text-emerald-400'
const CLASS_LEVEL_DEBUG = 'text-violet-400/90'
const CLASS_HTTP_METHOD = 'text-sky-400 font-medium'
const CLASS_STATUS_1XX = 'text-zinc-400'
const CLASS_STATUS_2XX = 'text-emerald-400'
const CLASS_STATUS_3XX = 'text-sky-400'
const CLASS_STATUS_4XX = 'text-amber-400'
const CLASS_STATUS_5XX = 'text-red-400'
const CLASS_JSON_KEY = 'text-cyan-300/80'
const CLASS_ERROR_KEYWORD = 'text-red-400/90'

// Readable palette tuned for the dark `bg-zinc-950` log panel.
const ANSI_FG_16 = [
  '#71717a', '#f87171', '#4ade80', '#fbbf24', '#60a5fa', '#c084fc', '#22d3ee', '#e4e4e7',
  '#a1a1aa', '#fca5a5', '#86efac', '#fde68a', '#93c5fd', '#d8b4fe', '#67e8f9', '#fafafa',
]

const ANSI_BG_16 = [
  '#18181b', '#7f1d1d', '#14532d', '#78350f', '#1e3a8a', '#581c87', '#164e63', '#3f3f46',
  '#3f3f46', '#991b1b', '#166534', '#92400e', '#1d4ed8', '#7e22ce', '#0e7490', '#71717a',
]

const ANSI_ESCAPE_RE = new RegExp(
  [
    '\\x1b\\[[0-9;-]*m', // Tolerate malformed SGR params such as negative numbers
    '\\x1b\\[[0-?]*[ -/]*[@-~]', // CSI (SGR, erase-line, cursor movement, ...)
    '\\x1b\\][^\\x07\\x1b]*(?:\\x07|\\x1b\\\\)', // OSC (window title, hyperlinks, ...)
    '\\x1b[\\x40-\\x5f]', // Two-byte ESC sequences
    '\\x9b[0-?]*[ -/]*[@-~]', // 8-bit CSI
    '\\x1b', // Stray ESC
  ].join('|'),
  'g',
)

const SGR_FULL_RE = /^\x1b\[[0-9;-]*m$/
const SGR_TEST_RE = /\x1b\[[0-9;-]*m/
const SGR_GLOBAL_RE = /\x1b\[([0-9;-]*)m/g

const TIMESTAMP_RE = new RegExp(
  [
    '\\b\\d{4}-\\d{2}-\\d{2}[T ]\\d{2}:\\d{2}:\\d{2}(?:[.,]\\d{1,9})?(?:Z|[+-]\\d{2}:?\\d{2})?\\b',
    '\\b\\d{4}\\/\\d{2}\\/\\d{2}[ T]\\d{2}:\\d{2}:\\d{2}(?:[.,]\\d{1,9})?\\b',
    '\\[\\d{2}\\/[A-Za-z]{3}\\/\\d{4}:\\d{2}:\\d{2}:\\d{2}(?: [+-]\\d{4})?\\]',
    '\\b\\d{2}\\/[A-Za-z]{3}\\/\\d{4}:\\d{2}:\\d{2}:\\d{2}(?: [+-]\\d{4})?\\b',
  ].join('|'),
  'g',
)
const JSON_KEY_RE = /"(?:[^"\\\n]|\\.){1,64}"(?=\s*:)/g
const LEVEL_RE = /\b(?:FATAL|PANIC|CRITICAL|ERROR|WARN(?:ING)?|INFO|NOTICE|SUCCESS|DEBUG|TRACE|ERR|Started|Running)\b/gi
const HTTP_METHOD_RE = /\b(?:GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\b/g
const ERROR_KEYWORD_RE = /\b(?:Exception|Traceback|Timeout|Failed|Refused|Denied|panic)\b/gi

const STATUS_PATTERNS: RegExp[] = [
  /HTTP\/\d(?:\.\d)?["']?\s+(\d{3})\b/g,
  /\|\s*(\d{3})\s*\|/g,
  /"(?:status|status_code|statusCode)"\s*:\s*(\d{3})\b/gi,
  /\b(?:status|status_code|statusCode)\s*[=:]\s*(\d{3})\b/gi,
]

const HTML_ESCAPES: Record<string, string> = {
  '&': '&amp;',
  '<': '&lt;',
  '>': '&gt;',
  '"': '&quot;',
  "'": '&#39;',
}

function escapeHtml(text: string): string {
  return text.replace(/[&<>"']/g, (ch) => HTML_ESCAPES[ch] ?? ch)
}

function escapeRegex(text: string): string {
  return text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

export function stripAnsi(text: string): string {
  return text.replace(ANSI_ESCAPE_RE, '')
}

export function hasAnsiSgr(text: string): boolean {
  return SGR_TEST_RE.test(text)
}

export interface HttpStatusMatch {
  code: number
  start: number
  end: number
}

/**
 * Finds HTTP status codes only in explicit HTTP/JSON/table contexts so ports,
 * durations and byte sizes are never mistaken for status codes.
 */
export function findHttpStatusCodes(line: string): HttpStatusMatch[] {
  const matches: HttpStatusMatch[] = []
  for (const regex of STATUS_PATTERNS) {
    regex.lastIndex = 0
    let match: RegExpExecArray | null
    while ((match = regex.exec(line)) !== null) {
      const code = match[1]
      if (!code) continue
      const status = Number(code)
      if (status < 100 || status > 599) continue
      const start = match.index + match[0].lastIndexOf(code)
      matches.push({ code: status, start, end: start + code.length })
    }
  }
  return matches.sort((a, b) => a.start - b.start)
}

export function classifyHttpStatusLevel(line: string): 'error' | 'warn' | null {
  let warn = false
  for (const { code } of findHttpStatusCodes(line)) {
    if (code >= 500 && code <= 599) return 'error'
    if (code >= 400 && code <= 499) warn = true
  }
  return warn ? 'warn' : null
}

function stripNonSgrControls(text: string): string {
  return text.replace(ANSI_ESCAPE_RE, (sequence) => (SGR_FULL_RE.test(sequence) ? sequence : ''))
}

function clampByte(value: number): number {
  return Math.max(0, Math.min(255, Math.trunc(value)))
}

function parseSgrByte(raw: string | undefined): number | null {
  if (raw === undefined || raw === '') return null
  if (!/^-?\d+$/.test(raw)) return null
  const value = Number(raw)
  if (!Number.isFinite(value)) return null
  return clampByte(value)
}

function rgbToHex(r: number, g: number, b: number): string {
  return `#${[r, g, b].map((value) => value.toString(16).padStart(2, '0')).join('')}`
}

function ansi256ToHex(index: number, isBackground: boolean): string {
  if (index < 16) {
    return isBackground ? ANSI_BG_16[index]! : ANSI_FG_16[index]!
  }
  if (index < 232) {
    const offset = index - 16
    const levels = [0, 95, 135, 175, 215, 255]
    const r = Math.floor(offset / 36)
    const g = Math.floor((offset % 36) / 6)
    const b = offset % 6
    return rgbToHex(levels[r]!, levels[g]!, levels[b]!)
  }
  const gray = 8 + (index - 232) * 10
  return rgbToHex(gray, gray, gray)
}

function createAnsiState(): AnsiState {
  return { fg: null, bg: null, bold: false, dim: false, italic: false, underline: false }
}

function resetAnsiState(state: AnsiState): void {
  state.fg = null
  state.bg = null
  state.bold = false
  state.dim = false
  state.italic = false
  state.underline = false
}

function applySgr(state: AnsiState, paramsString: string): void {
  const rawParams = paramsString === '' ? ['0'] : paramsString.split(';')

  for (let i = 0; i < rawParams.length; i++) {
    const raw = rawParams[i] === '' ? '0' : rawParams[i]!
    const code = Number(raw)
    if (!Number.isInteger(code)) continue

    switch (code) {
      case 0:
        resetAnsiState(state)
        break
      case 1:
        state.bold = true
        break
      case 2:
        state.dim = true
        break
      case 3:
        state.italic = true
        break
      case 4:
        state.underline = true
        break
      case 22:
        state.bold = false
        state.dim = false
        break
      case 23:
        state.italic = false
        break
      case 24:
        state.underline = false
        break
      case 39:
        state.fg = null
        break
      case 49:
        state.bg = null
        break
      case 38:
      case 48: {
        const isBackground = code === 48
        const mode = Number(rawParams[i + 1])
        if (mode === 5) {
          const index = parseSgrByte(rawParams[i + 2])
          if (index !== null) {
            const hex = ansi256ToHex(index, isBackground)
            if (isBackground) state.bg = hex
            else state.fg = hex
          }
          i += 2
        } else if (mode === 2) {
          const r = parseSgrByte(rawParams[i + 2])
          const g = parseSgrByte(rawParams[i + 3])
          const b = parseSgrByte(rawParams[i + 4])
          if (r !== null && g !== null && b !== null) {
            const hex = rgbToHex(r, g, b)
            if (isBackground) state.bg = hex
            else state.fg = hex
          }
          i += 4
        }
        break
      }
      default:
        if (code >= 30 && code <= 37) state.fg = ANSI_FG_16[code - 30]!
        else if (code >= 90 && code <= 97) state.fg = ANSI_FG_16[code - 90 + 8]!
        else if (code >= 40 && code <= 47) state.bg = ANSI_BG_16[code - 40]!
        else if (code >= 100 && code <= 107) state.bg = ANSI_BG_16[code - 100 + 8]!
        break
    }
  }
}

function buildAnsiStyle(state: AnsiState): string {
  const parts: string[] = []
  if (state.fg) parts.push(`color:${state.fg}`)
  if (state.bg) parts.push(`background-color:${state.bg}`)
  if (state.bold) parts.push('font-weight:600')
  if (state.dim) parts.push('opacity:0.7')
  if (state.italic) parts.push('font-style:italic')
  if (state.underline) parts.push('text-decoration:underline')
  return parts.join(';')
}

function pushAnsiToken(tokens: LogToken[], text: string, state: AnsiState): void {
  if (!text) return
  const style = buildAnsiStyle(state) || undefined
  const last = tokens[tokens.length - 1]
  if (last && last.style === style && !last.className) {
    last.text += text
    return
  }
  tokens.push({ text, style })
}

function tokenizeAnsi(line: string): LogToken[] {
  const tokens: LogToken[] = []
  const state = createAnsiState()
  let lastIndex = 0
  let match: RegExpExecArray | null
  SGR_GLOBAL_RE.lastIndex = 0

  while ((match = SGR_GLOBAL_RE.exec(line)) !== null) {
    if (match.index > lastIndex) {
      pushAnsiToken(tokens, line.slice(lastIndex, match.index), state)
    }
    applySgr(state, match[1] ?? '')
    lastIndex = match.index + match[0].length
  }

  if (lastIndex < line.length) {
    pushAnsiToken(tokens, line.slice(lastIndex), state)
  }
  return tokens
}

function statusClassName(status: number): string {
  if (status >= 200 && status < 300) return CLASS_STATUS_2XX
  if (status >= 300 && status < 400) return CLASS_STATUS_3XX
  if (status >= 400 && status < 500) return CLASS_STATUS_4XX
  if (status >= 500 && status < 600) return CLASS_STATUS_5XX
  return CLASS_STATUS_1XX
}

function collectRegexMatches(
  regex: RegExp,
  line: string,
  className: string,
  priority: number,
  matches: SemanticMatch[],
): void {
  regex.lastIndex = 0
  let match: RegExpExecArray | null
  while ((match = regex.exec(line)) !== null) {
    const text = match[0]
    if (text.length === 0) {
      regex.lastIndex++
      continue
    }
    matches.push({ start: match.index, end: match.index + text.length, className, priority })
  }
}

function collectStatusMatches(line: string, matches: SemanticMatch[]): void {
  for (const status of findHttpStatusCodes(line)) {
    matches.push({
      start: status.start,
      end: status.end,
      className: statusClassName(status.code),
      priority: 90,
    })
  }
}

function selectNonOverlappingMatches(matches: SemanticMatch[]): SemanticMatch[] {
  matches.sort(
    (a, b) =>
      a.start - b.start ||
      b.priority - a.priority ||
      b.end - b.start - (a.end - a.start),
  )
  const selected: SemanticMatch[] = []
  let lastEnd = -1
  for (const match of matches) {
    if (match.start >= lastEnd) {
      selected.push(match)
      lastEnd = match.end
    }
  }
  return selected
}

function tokenizePlain(line: string): LogToken[] {
  const matches: SemanticMatch[] = []
  collectRegexMatches(TIMESTAMP_RE, line, CLASS_TIMESTAMP, 100, matches)
  collectStatusMatches(line, matches)
  collectRegexMatches(HTTP_METHOD_RE, line, CLASS_HTTP_METHOD, 80, matches)
  collectRegexMatches(JSON_KEY_RE, line, CLASS_JSON_KEY, 70, matches)
  collectRegexMatches(LEVEL_RE, line, CLASS_LEVEL_ERROR, 60, matches)
  collectRegexMatches(ERROR_KEYWORD_RE, line, CLASS_ERROR_KEYWORD, 50, matches)

  // Assign level colors after matching so the regex stays a single pass.
  for (const match of matches) {
    if (match.priority !== 60) continue
    const word = line.slice(match.start, match.end).toUpperCase()
    if (word === 'FATAL' || word === 'PANIC' || word === 'CRITICAL' || word === 'ERROR' || word === 'ERR') {
      match.className = CLASS_LEVEL_ERROR
    } else if (word === 'WARN' || word === 'WARNING') {
      match.className = CLASS_LEVEL_WARN
    } else if (word === 'DEBUG' || word === 'TRACE') {
      match.className = CLASS_LEVEL_DEBUG
    } else {
      match.className = CLASS_LEVEL_INFO
    }
  }

  const selected = selectNonOverlappingMatches(matches)
  const tokens: LogToken[] = []
  let position = 0
  for (const match of selected) {
    if (match.start > position) {
      tokens.push({ text: line.slice(position, match.start) })
    }
    tokens.push({ text: line.slice(match.start, match.end), className: match.className })
    position = match.end
  }
  if (position < line.length) {
    tokens.push({ text: line.slice(position) })
  }
  return tokens
}

function tokenizeLine(rawLine: string, colorize: boolean): LogToken[] {
  if (!colorize) {
    return [{ text: stripAnsi(rawLine) }]
  }
  if (hasAnsiSgr(rawLine)) {
    return tokenizeAnsi(stripNonSgrControls(rawLine))
  }
  return tokenizePlain(stripNonSgrControls(rawLine))
}

interface TextRange {
  start: number
  end: number
}

function findSearchRanges(plainText: string, searchQuery: string): TextRange[] {
  if (!searchQuery) return []
  const ranges: TextRange[] = []
  const queryRegex = new RegExp(escapeRegex(searchQuery), 'gi')
  let match: RegExpExecArray | null
  while ((match = queryRegex.exec(plainText)) !== null) {
    if (match[0].length === 0) {
      queryRegex.lastIndex++
      continue
    }
    ranges.push({ start: match.index, end: match.index + match[0].length })
  }
  return ranges
}

function renderTokenText(text: string, tokenStart: number, ranges: TextRange[]): string {
  if (ranges.length === 0) return escapeHtml(text)
  const tokenEnd = tokenStart + text.length
  let result = ''
  let cursor = tokenStart
  for (const range of ranges) {
    if (range.end <= cursor) continue
    if (range.start >= tokenEnd) break
    const hitStart = Math.max(range.start, cursor)
    const hitEnd = Math.min(range.end, tokenEnd)
    if (hitStart > cursor) {
      result += escapeHtml(text.slice(cursor - tokenStart, hitStart - tokenStart))
    }
    result += `<mark class="${HIGHLIGHT_CLASS}">${escapeHtml(text.slice(hitStart - tokenStart, hitEnd - tokenStart))}</mark>`
    cursor = hitEnd
  }
  if (cursor < tokenEnd) {
    result += escapeHtml(text.slice(cursor - tokenStart))
  }
  return result
}

export function renderLogLine(rawLine: string, options: LogRenderOptions = {}): string {
  const colorize = options.colorize !== false
  const searchQuery = options.searchQuery ?? ''
  const tokens = tokenizeLine(rawLine, colorize)
  const ranges = searchQuery ? findSearchRanges(tokens.map((token) => token.text).join(''), searchQuery) : []

  let html = ''
  let offset = 0
  for (const token of tokens) {
    const inner = renderTokenText(token.text, offset, ranges)
    offset += token.text.length
    if (token.className || token.style) {
      const attrs: string[] = []
      if (token.className) attrs.push(`class="${token.className}"`)
      if (token.style) attrs.push(`style="${token.style}"`)
      html += `<span ${attrs.join(' ')}>${inner}</span>`
    } else {
      html += inner
    }
  }
  return html
}

export function renderLogBlock(rawText: string, options: LogRenderOptions = {}): string {
  return rawText
    .split('\n')
    .map((line) => renderLogLine(line, options))
    .join('\n')
}
