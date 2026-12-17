// @vitest-environment node
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'
import { build } from 'vite'
import { expect, it, onTestFinished, vi } from 'vitest'
import config from '../../vite.config'

// A direct import bypasses Vite's ES2015 lowering and minification, hiding the DECRQM failure.
async function buildTerminal(outDir: string): Promise<typeof import('@xterm/xterm')> {
  await build({
    configFile: false,
    logLevel: 'error',
    publicDir: false,
    build: {
      ...config.build,
      outDir,
      rollupOptions: {
        ...config.build?.rollupOptions,
        input: '@xterm/xterm',
        preserveEntrySignatures: 'strict',
        output: { format: 'es', entryFileNames: 'terminal.mjs' },
      },
    },
  })
  return import(/* @vite-ignore */ pathToFileURL(join(outDir, 'terminal.mjs')).href)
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
}, 15000)
