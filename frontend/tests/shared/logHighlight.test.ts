import { describe, it, expect } from 'vitest'
import {
  classifyHttpStatusLevel,
  findHttpStatusCodes,
  hasAnsiSgr,
  renderLogBlock,
  renderLogLine,
  stripAnsi,
} from '@/utils/logHighlight'

function parseHtml(html: string): HTMLElement {
  const container = document.createElement('div')
  container.innerHTML = html
  return container
}

describe('stripAnsi and hasAnsiSgr', () => {
  it('strips SGR color sequences and returns plain text', () => {
    expect(stripAnsi('\x1b[31mERROR\x1b[0m failed')).toBe('ERROR failed')
    expect(stripAnsi('\x1b[1;32mok\x1b[39m')).toBe('ok')
  })

  it('strips non-SGR CSI and OSC control sequences', () => {
    expect(stripAnsi('\x1b[2Kline\x1b[1A')).toBe('line')
    expect(stripAnsi('\x1b]0;window title\x07text')).toBe('text')
    expect(stripAnsi('\x1b]8;;https://example.com\x1b\\link\x1b]8;;\x1b\\')).toBe('link')
  })

  it('leaves plain text untouched', () => {
    expect(stripAnsi('plain log line')).toBe('plain log line')
  })

  it('detects SGR sequences but not other control codes', () => {
    expect(hasAnsiSgr('\x1b[31mred\x1b[0m')).toBe(true)
    expect(hasAnsiSgr('\x1b[m')).toBe(true)
    expect(hasAnsiSgr('\x1b[2K')).toBe(false)
    expect(hasAnsiSgr('plain text')).toBe(false)
  })
})

describe('ANSI SGR rendering', () => {
  it('renders standard and bright 16-color foregrounds with a dark-friendly palette', () => {
    expect(renderLogLine('\x1b[31mred\x1b[0m')).toBe('<span style="color:#f87171">red</span>')
    expect(renderLogLine('\x1b[32mgreen\x1b[0m')).toBe('<span style="color:#4ade80">green</span>')
    expect(renderLogLine('\x1b[91mbright red\x1b[0m')).toBe('<span style="color:#fca5a5">bright red</span>')
    expect(renderLogLine('\x1b[97mwhite\x1b[0m')).toBe('<span style="color:#fafafa">white</span>')
  })

  it('renders background colors and resets them with 49', () => {
    expect(renderLogLine('\x1b[44mblue bg\x1b[49m')).toBe('<span style="background-color:#1e3a8a">blue bg</span>')
    expect(renderLogLine('\x1b[101mbright bg\x1b[0m')).toBe('<span style="background-color:#991b1b">bright bg</span>')
  })

  it('applies bold, dim, italic and underline and cancels attributes', () => {
    expect(renderLogLine('\x1b[1;31mtext\x1b[0m')).toBe(
      '<span style="color:#f87171;font-weight:600">text</span>',
    )
    expect(renderLogLine('\x1b[2;3;4;32mtext\x1b[0m')).toBe(
      '<span style="color:#4ade80;opacity:0.7;font-style:italic;text-decoration:underline">text</span>',
    )
    expect(renderLogLine('\x1b[1;3;4mtext\x1b[22mplain\x1b[23mplain2\x1b[24mplain3')).toBe(
      '<span style="font-weight:600;font-style:italic;text-decoration:underline">text</span>'
      + '<span style="font-style:italic;text-decoration:underline">plain</span>'
      + '<span style="text-decoration:underline">plain2</span>'
      + 'plain3',
    )
  })

  it('resets all styles on 0 and default foreground on 39', () => {
    expect(renderLogLine('\x1b[31mred\x1b[0mplain')).toBe(
      '<span style="color:#f87171">red</span>plain',
    )
    expect(renderLogLine('\x1b[31mred\x1b[39mplain')).toBe(
      '<span style="color:#f87171">red</span>plain',
    )
  })

  it('renders 256-color foreground and background', () => {
    expect(renderLogLine('\x1b[38;5;196mred\x1b[0m')).toBe('<span style="color:#ff0000">red</span>')
    expect(renderLogLine('\x1b[48;5;21mblue\x1b[0m')).toBe('<span style="background-color:#0000ff">blue</span>')
    expect(renderLogLine('\x1b[38;5;244mgray\x1b[0m')).toBe('<span style="color:#808080">gray</span>')
  })

  it('renders 24-bit truecolor foreground and background', () => {
    expect(renderLogLine('\x1b[38;2;12;34;56mtext\x1b[0m')).toBe(
      '<span style="color:#0c2238">text</span>',
    )
    expect(renderLogLine('\x1b[48;2;255;0;128mtext\x1b[0m')).toBe(
      '<span style="background-color:#ff0080">text</span>',
    )
  })

  it('clamps out-of-range color parameters to 0-255', () => {
    expect(renderLogLine('\x1b[38;2;999;-5;12mtext\x1b[0m')).toBe(
      '<span style="color:#ff000c">text</span>',
    )
    expect(renderLogLine('\x1b[38;5;999mtext\x1b[0m')).toBe(
      '<span style="color:#eeeeee">text</span>',
    )
  })

  it('ignores malformed extended color sequences without breaking the text', () => {
    expect(renderLogLine('\x1b[38;5;mtext\x1b[0m')).toBe('text')
    expect(renderLogLine('\x1b[38;2;1;2mtext\x1b[0m')).toBe('text')
  })

  it('strips non-SGR control codes while preserving SGR colors', () => {
    const html = renderLogLine('\x1b[2K\x1b[32mready\x1b[0m')
    expect(html).toBe('<span style="color:#4ade80">ready</span>')
    expect(html).not.toContain('\x1b')
    expect(html).not.toContain('2K')
  })

  it('merges adjacent text with the same ANSI style', () => {
    expect(renderLogLine('\x1b[31mred\x1b[31m still red\x1b[0m')).toBe(
      '<span style="color:#f87171">red still red</span>',
    )
  })
})

describe('plain-text semantic coloring', () => {
  it('colors ISO, common and CLF timestamps', () => {
    expect(renderLogLine('2026-12-23T13:12:40.123Z INFO ready')).toContain(
      '<span class="text-sky-400/75">2026-12-23T13:12:40.123Z</span>',
    )
    expect(renderLogLine('2026-12-23 13:12:40 WARN slow')).toContain(
      '<span class="text-sky-400/75">2026-12-23 13:12:40</span>',
    )
    expect(renderLogLine('2026/12/23 13:12:40 DEBUG trace')).toContain(
      '<span class="text-sky-400/75">2026/12/23 13:12:40</span>',
    )
    expect(renderLogLine('[23/Dec/2026:13:12:40 +0800] GET /')).toContain(
      '<span class="text-sky-400/75">[23/Dec/2026:13:12:40 +0800]</span>',
    )
  })

  it.each([
    ['FATAL', 'text-red-400 font-semibold'],
    ['PANIC', 'text-red-400 font-semibold'],
    ['CRITICAL', 'text-red-400 font-semibold'],
    ['ERROR', 'text-red-400 font-semibold'],
    ['ERR', 'text-red-400 font-semibold'],
    ['WARN', 'text-amber-400 font-semibold'],
    ['WARNING', 'text-amber-400 font-semibold'],
    ['INFO', 'text-emerald-400'],
    ['NOTICE', 'text-emerald-400'],
    ['SUCCESS', 'text-emerald-400'],
    ['Started', 'text-emerald-400'],
    ['Running', 'text-emerald-400'],
    ['DEBUG', 'text-violet-400/90'],
    ['TRACE', 'text-violet-400/90'],
  ])('colors log level %s', (level, expectedClass) => {
    expect(renderLogLine(`[app] ${level} message`)).toContain(
      `<span class="${expectedClass}">${level}</span>`,
    )
  })

  it('colors JSON level values and JSON keys', () => {
    expect(renderLogLine('{"level":"error","message":"boom"}')).toContain(
      '<span class="text-cyan-300/80">&quot;level&quot;</span>',
    )
    expect(renderLogLine('{"level":"error","message":"boom"}')).toContain(
      '<span class="text-red-400 font-semibold">error</span>',
    )
    expect(renderLogLine('{"level":"info","message":"ok"}')).toContain(
      '<span class="text-emerald-400">info</span>',
    )
  })

  it('colors standalone HTTP methods', () => {
    for (const method of ['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS']) {
      expect(renderLogLine(`${method} /api/health`)).toContain(
        `<span class="text-sky-400 font-medium">${method}</span>`,
      )
    }
  })

  it('colors HTTP status codes only in explicit contexts', () => {
    expect(renderLogLine('HTTP/1.1" 200 OK')).toContain(
      '<span class="text-emerald-400">200</span>',
    )
    expect(renderLogLine('HTTP/1.1" 301 Moved')).toContain(
      '<span class="text-sky-400">301</span>',
    )
    expect(renderLogLine('| 404 | Not Found')).toContain(
      '<span class="text-amber-400">404</span>',
    )
    expect(renderLogLine('"status":500')).toContain(
      '<span class="text-red-400">500</span>',
    )
    expect(renderLogLine('status=502 upstream')).toContain(
      '<span class="text-red-400">502</span>',
    )
  })

  it('does not color ordinary numbers or words containing level/method names', () => {
    expect(renderLogLine('port 8080 version 123')).toBe('port 8080 version 123')
    expect(renderLogLine('TARGET ERRORS')).toBe('TARGET ERRORS')
    expect(renderLogLine('information retrieval')).toBe('information retrieval')
  })

  it('adds subtle accents for explicit error keywords', () => {
    expect(renderLogLine('java.lang.Exception: boom')).toContain(
      '<span class="text-red-400/90">Exception</span>',
    )
  })
})

describe('colorize: false', () => {
  it('outputs clean plain text without ANSI garbage or color spans', () => {
    const html = renderLogLine('\x1b[2K\x1b[31mERROR\x1b[0m failed', { colorize: false })
    expect(html).toBe('ERROR failed')
    expect(html).not.toContain('<span')
    expect(html).not.toContain('\x1b')
  })

  it('still applies search highlighting to plain text', () => {
    const html = renderLogLine('\x1b[31mERROR\x1b[0m', { colorize: false, searchQuery: 'err' })
    expect(html).toBe(
      '<mark class="rounded-xs bg-amber-400/35 px-0.5 text-amber-100">ERR</mark>OR',
    )
  })
})

describe('XSS safety', () => {
  it('escapes raw HTML tags in plain logs', () => {
    const html = renderLogLine('<img src=x onerror=alert(1)>')
    expect(html).toBe('&lt;img src=x onerror=alert(1)&gt;')
    expect(html).not.toContain('<img')
    expect(parseHtml(html).querySelector('img')).toBeNull()
  })

  it('escapes script tags and attribute breakouts', () => {
    const html = renderLogLine('"><script>alert(1)</script>')
    expect(html).toBe('&quot;&gt;&lt;script&gt;alert(1)&lt;/script&gt;')
    expect(html).not.toContain('<script')
    expect(parseHtml(html).querySelector('script')).toBeNull()
  })

  it('escapes HTML inside ANSI colored tokens', () => {
    const html = renderLogLine('\x1b[31m<img src=x onerror=alert(1)>\x1b[0m')
    expect(html).toBe('<span style="color:#f87171">&lt;img src=x onerror=alert(1)&gt;</span>')
    expect(html).not.toContain('<img')
    expect(parseHtml(html).querySelector('img')).toBeNull()
  })

  it('escapes HTML in search queries and matched text', () => {
    const html = renderLogLine('<script>alert(1)</script>', { searchQuery: '<script>' })
    expect(html).toBe(
      '<mark class="rounded-xs bg-amber-400/35 px-0.5 text-amber-100">&lt;script&gt;</mark>alert(1)&lt;/script&gt;',
    )
    expect(html).not.toContain('<script')
    expect(parseHtml(html).querySelector('script')).toBeNull()
  })
})

describe('search highlighting', () => {
  const line = 'ERROR span class text-red "quoted"'

  it('highlights only text content and keeps generated spans intact', () => {
    const html = renderLogLine(line, { searchQuery: 'span' })
    expect(html).toContain('<span class="text-red-400 font-semibold">ERROR</span>')
    expect(html).toContain(
      '<mark class="rounded-xs bg-amber-400/35 px-0.5 text-amber-100">span</mark>',
    )
    const root = parseHtml(html)
    expect(root.querySelectorAll('span')).toHaveLength(1)
    expect(root.querySelectorAll('mark')).toHaveLength(1)
    expect(root.querySelector('mark')?.textContent).toBe('span')
    expect(root.textContent).toBe(line)
  })

  it('does not highlight words that only appear in class attributes', () => {
    const html = renderLogLine(line, { searchQuery: 'class' })
    expect(html).toContain('<span class="text-red-400 font-semibold">ERROR</span>')
    const root = parseHtml(html)
    expect(root.querySelectorAll('mark')).toHaveLength(1)
    expect(root.querySelector('mark')?.textContent).toBe('class')
    expect(root.querySelector('span')?.getAttribute('class')).toBe('text-red-400 font-semibold')
  })

  it('does not corrupt class names when searching for text-red', () => {
    const html = renderLogLine(line, { searchQuery: 'text-red' })
    expect(html).toContain('<span class="text-red-400 font-semibold">ERROR</span>')
    const root = parseHtml(html)
    expect(root.querySelector('span')?.getAttribute('class')).toBe('text-red-400 font-semibold')
    expect(root.querySelector('mark')?.textContent).toBe('text-red')
  })

  it('highlights level text inside its colored span', () => {
    const html = renderLogLine(line, { searchQuery: 'ERROR' })
    expect(html).toBe(
      '<span class="text-red-400 font-semibold">'
      + '<mark class="rounded-xs bg-amber-400/35 px-0.5 text-amber-100">ERROR</mark>'
      + '</span> span class text-red &quot;quoted&quot;',
    )
  })

  it('highlights quotes without breaking HTML attributes', () => {
    const html = renderLogLine(line, { searchQuery: '"' })
    expect(html.startsWith('<span class="text-red-400 font-semibold">ERROR</span> ')).toBe(true)
    const root = parseHtml(html)
    expect(root.querySelectorAll('span')).toHaveLength(1)
    expect(root.querySelectorAll('mark')).toHaveLength(2)
    expect(root.textContent).toBe(line)
  })

  it('highlights text inside ANSI styled spans without touching style attributes', () => {
    const html = renderLogLine('\x1b[31mcolor\x1b[0m', { searchQuery: 'color' })
    expect(html).toBe(
      '<span style="color:#f87171">'
      + '<mark class="rounded-xs bg-amber-400/35 px-0.5 text-amber-100">color</mark>'
      + '</span>',
    )
    expect(parseHtml(html).querySelector('span')?.getAttribute('style')).toBe('color:#f87171')
  })

  it('matches case-insensitively across multiple occurrences', () => {
    const html = renderLogLine('Error error ERROR', { searchQuery: 'error' })
    expect(parseHtml(html).querySelectorAll('mark')).toHaveLength(3)
  })

  it('highlights matches spanning multiple semantic or ANSI tokens cleanly', () => {
    const plainHtml = renderLogLine('GET /api/users HTTP/1.1" 200', { searchQuery: 'GET /api' })
    const plainRoot = parseHtml(plainHtml)
    expect(plainRoot.textContent).toBe('GET /api/users HTTP/1.1" 200')
    expect(Array.from(plainRoot.querySelectorAll('mark')).map((m) => m.textContent).join('')).toBe('GET /api')

    const ansiHtml = renderLogLine('\x1b[31mERR\x1b[0mOR occurred', { searchQuery: 'ERROR' })
    const ansiRoot = parseHtml(ansiHtml)
    expect(ansiRoot.textContent).toBe('ERROR occurred')
    expect(Array.from(ansiRoot.querySelectorAll('mark')).map((m) => m.textContent).join('')).toBe('ERROR')
  })
})

describe('shared HTTP status code context matcher', () => {
  it('recognizes status codes only in explicit HTTP, JSON, table and key-value contexts', () => {
    expect(findHttpStatusCodes('GET / HTTP/1.1" 503 Service Unavailable').map((match) => match.code)).toEqual([503])
    expect(findHttpStatusCodes('| 404 | Not Found').map((match) => match.code)).toEqual([404])
    expect(findHttpStatusCodes('{"statusCode": 502}').map((match) => match.code)).toEqual([502])
    expect(findHttpStatusCodes('status=418 teapot').map((match) => match.code)).toEqual([418])
    expect(findHttpStatusCodes('port 8080 timeout 500ms 4040 bytes size=500 status 503')).toEqual([])
  })

  it('classifies 4xx as warn, 5xx as error, and leaves other codes unclassified', () => {
    expect(classifyHttpStatusLevel('HTTP/1.1" 503 Service Unavailable')).toBe('error')
    expect(classifyHttpStatusLevel('| 404 | Not Found')).toBe('warn')
    expect(classifyHttpStatusLevel('HTTP/1.1" 204 No Content')).toBeNull()
    expect(classifyHttpStatusLevel('port 8080 timeout 500ms')).toBeNull()
  })

  it('keeps highlighting, escaping and cross-ANSI search intact through the shared matcher', () => {
    const html = renderLogLine('HTTP/1.1" 500 <script>alert(1)</script>', { searchQuery: '500' })
    expect(html).toContain('<span class="text-red-400">')
    expect(html).toContain('<mark class="rounded-xs bg-amber-400/35 px-0.5 text-amber-100">500</mark>')
    expect(html).not.toContain('<script')
    expect(parseHtml(html).querySelector('script')).toBeNull()

    const ansiHtml = renderLogLine('\x1b[31mERR\x1b[0mOR occurred', { searchQuery: 'ERROR' })
    expect(Array.from(parseHtml(ansiHtml).querySelectorAll('mark')).map((mark) => mark.textContent).join('')).toBe('ERROR')
  })
})

describe('renderLogBlock', () => {
  it('renders each line independently and joins with newlines', () => {
    const block = [
      '\x1b[31mERROR\x1b[0m first',
      '2026-12-23 13:12:40 WARN second',
      '',
      'plain third',
    ].join('\n')
    const lines = renderLogBlock(block).split('\n')
    expect(lines).toHaveLength(4)
    expect(lines[0]).toBe('<span style="color:#f87171">ERROR</span> first')
    expect(lines[1]).toContain('<span class="text-sky-400/75">2026-12-23 13:12:40</span>')
    expect(lines[1]).toContain('<span class="text-amber-400 font-semibold">WARN</span>')
    expect(lines[2]).toBe('')
    expect(lines[3]).toBe('plain third')
  })

  it('applies search highlighting to every line', () => {
    const html = renderLogBlock('alpha\nbeta alpha', { searchQuery: 'alpha' })
    expect(parseHtml(html).querySelectorAll('mark')).toHaveLength(2)
  })

  it('returns an empty string for empty input', () => {
    expect(renderLogBlock('')).toBe('')
  })
})
