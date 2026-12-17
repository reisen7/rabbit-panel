// @vitest-environment node
import { mkdtemp, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'
import { build } from 'vite'
import { expect, it, onTestFinished, vi } from 'vitest'

// Use the production Vite config including manualChunks. A small public entry
// lets the test import the real hashed chunk without guessing its minified exports.
async function buildTerminal(outDir: string): Promise<typeof import('@xterm/xterm')> {
  const entryId = 'virtual:terminal-test'
  const result = await build({
    mode: 'production',
    logLevel: 'error',
    publicDir: false,
    plugins: [{
      name: 'terminal-test-entry',
      resolveId: id => id === entryId ? entryId : null,
      load: id => id === entryId ? `
        export { Terminal } from '@xterm/xterm'
        export { FitAddon } from '@xterm/addon-fit'
        export { WebLinksAddon } from '@xterm/addon-web-links'
      ` : null,
    }],
    build: {
      outDir,
      rollupOptions: { input: entryId, preserveEntrySignatures: 'strict' },
    },
  })
  if (Array.isArray(result) || !('output' in result)) throw new Error('Expected a single production build')
  const entry = result.output.find(item => item.type === 'chunk' && item.isEntry)
  if (!entry || entry.type !== 'chunk') throw new Error('Missing terminal test entry')
  const vendor = result.output.find(item => item.type === 'chunk' && item.name === 'xterm')
  if (!vendor) throw new Error('Missing production xterm chunk')
  expect(entry.imports).toEqual([vendor.fileName])
  await writeFile(join(outDir, 'package.json'), '{"type":"module"}')
  return import(/* @vite-ignore */ pathToFileURL(join(outDir, entry.fileName)).href)
}

it('answers vi mode queries in the production bundle and continues rendering', async () => {
  const dir = await mkdtemp(join(tmpdir(), 'rabbit-xterm-'))
  onTestFinished(() => rm(dir, { recursive: true, force: true }))
  const { Terminal } = await buildTerminal(dir)
  const term = new Terminal({ cursorBlink: true })
  onTestFinished(() => term.dispose())
  const replies: string[] = []
  term.onData(data => replies.push(data))
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  onTestFinished(() => { vi.useRealTimers() })

  term.write('\x1b[?1049h\x1b[?12$p\x1b[?1049$p\x1b[?2004h\x1b[?20')
  term.write('04$p\x1b[4$p\x1b[?9999$p')
  term.write('\x1b[?1049l\x1b[?1049$pOK')
  await vi.runAllTimersAsync()
  expect(replies).toEqual([
    '\x1b[?12;1$y', '\x1b[?1049;1$y', '\x1b[?2004;1$y',
    '\x1b[4;2$y', '\x1b[?9999;0$y', '\x1b[?1049;2$y',
  ])
  expect(term.buffer.active.getLine(0)?.translateToString(true)).toBe('OK')
}, 30000)
