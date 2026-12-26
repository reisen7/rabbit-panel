import { beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import CommandPalette from '@/layouts/components/CommandPalette.vue'
import {
  filterCommands,
  isCommandPaletteShortcut,
  type CommandItem,
} from '@/layouts/components/commandPalette'
import i18n from '@/locales'

enableAutoUnmount(afterEach)

beforeEach(() => {
  i18n.global.locale.value = 'zh-CN'
})

function keyEvent(overrides: Partial<Record<'key' | 'ctrlKey' | 'metaKey' | 'altKey' | 'shiftKey' | 'isComposing', boolean | string>>) {
  return {
    key: 'k',
    ctrlKey: false,
    metaKey: false,
    altKey: false,
    shiftKey: false,
    isComposing: false,
    ...overrides,
  } as Pick<KeyboardEvent, 'key' | 'ctrlKey' | 'metaKey' | 'altKey' | 'shiftKey' | 'isComposing'>
}

function makeItem(overrides: Partial<CommandItem> & Pick<CommandItem, 'id' | 'title'>): CommandItem {
  return {
    group: 'pages',
    run: vi.fn(),
    ...overrides,
  }
}

function getInput(): HTMLInputElement {
  const input = document.body.querySelector('[data-slot="command-palette-input"]')
  if (!(input instanceof HTMLInputElement)) throw new Error('command palette input not rendered')
  return input
}

function visibleIds(): string[] {
  return Array.from(document.body.querySelectorAll('[data-command-id]')).map(
    (element) => element.getAttribute('data-command-id') ?? '',
  )
}

function activeId(): string | null {
  return document.body.querySelector('[data-active="true"]')?.getAttribute('data-command-id') ?? null
}

async function typeQuery(value: string) {
  const input = getInput()
  input.value = value
  input.dispatchEvent(new Event('input', { bubbles: true }))
  await nextTick()
}

async function pressKey(key: string) {
  getInput().dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }))
  await nextTick()
}

async function mountPalette(items: CommandItem[]) {
  const wrapper = mount(CommandPalette, {
    attachTo: document.body,
    props: { open: true, items },
  })
  await vi.waitFor(() => {
    expect(document.body.querySelector('[data-slot="command-palette-input"]')).not.toBeNull()
  })
  return wrapper
}

describe('isCommandPaletteShortcut', () => {
  it('matches Ctrl+K', () => {
    expect(isCommandPaletteShortcut(keyEvent({ key: 'k', ctrlKey: true }))).toBe(true)
  })

  it('matches Cmd+K and uppercase key', () => {
    expect(isCommandPaletteShortcut(keyEvent({ key: 'k', metaKey: true }))).toBe(true)
    expect(isCommandPaletteShortcut(keyEvent({ key: 'K', ctrlKey: true }))).toBe(true)
  })

  it('rejects shifted, alt, composing, and unmodified key presses', () => {
    expect(isCommandPaletteShortcut(keyEvent({ ctrlKey: true, shiftKey: true }))).toBe(false)
    expect(isCommandPaletteShortcut(keyEvent({ ctrlKey: true, altKey: true }))).toBe(false)
    expect(isCommandPaletteShortcut(keyEvent({ metaKey: true, isComposing: true }))).toBe(false)
    expect(isCommandPaletteShortcut(keyEvent({ ctrlKey: false }))).toBe(false)
    expect(isCommandPaletteShortcut(keyEvent({ ctrlKey: true, key: 'j' }))).toBe(false)
  })
})

describe('filterCommands', () => {
  const items: CommandItem[] = [
    makeItem({ id: 'logs-viewer', title: 'Logs Viewer' }),
    makeItem({ id: 'container-logs', title: 'Container Logs' }),
    makeItem({ id: 'docker-logs', title: 'Docker Logs' }),
    makeItem({
      id: 'nginx',
      title: 'Nginx Proxy',
      subtitle: 'reverse proxy',
      keywords: ['docker', 'web'],
    }),
  ]

  it('matches all space-separated tokens across title, subtitle, and keywords', () => {
    expect(filterCommands(items, 'nginx docker').map((item) => item.id)).toEqual(['nginx'])
    expect(filterCommands(items, 'nginx proxy').map((item) => item.id)).toEqual(['nginx'])
    expect(filterCommands(items, 'reverse web').map((item) => item.id)).toEqual(['nginx'])
    expect(filterCommands(items, 'nginx missing')).toEqual([])
  })

  it('ranks exact and prefix title matches above substring matches', () => {
    const ranked = filterCommands(
      [
        makeItem({ id: 'substring', title: 'Container Logs' }),
        makeItem({ id: 'prefix', title: 'Logs Viewer' }),
        makeItem({ id: 'exact', title: 'Logs' }),
      ],
      'logs',
    )
    expect(ranked.map((item) => item.id)).toEqual(['exact', 'prefix', 'substring'])
  })

  it('caps noisy resource groups when the query is empty and during search', () => {
    const noisy: CommandItem[] = [
      ...Array.from({ length: 25 }, (_, index) =>
        makeItem({ id: `container-${index}`, group: 'containers', title: `container-${index}` }),
      ),
      ...Array.from({ length: 10 }, (_, index) =>
        makeItem({ id: `compose-${index}`, group: 'compose', title: `project-${index}` }),
      ),
      makeItem({ id: 'page-1', group: 'pages', title: 'Dashboard' }),
      makeItem({ id: 'page-2', group: 'pages', title: 'Images' }),
    ]

    const empty = filterCommands(noisy, '')
    expect(empty.filter((item) => item.group === 'containers')).toHaveLength(6)
    expect(empty.filter((item) => item.group === 'compose')).toHaveLength(6)
    expect(empty.filter((item) => item.group === 'pages')).toHaveLength(2)

    const customCap = filterCommands(noisy, '', 3)
    expect(customCap.filter((item) => item.group === 'containers')).toHaveLength(3)
    expect(customCap.filter((item) => item.group === 'compose')).toHaveLength(3)

    const searched = filterCommands(noisy, 'container')
    expect(searched.filter((item) => item.group === 'containers')).toHaveLength(20)
  })

  it('matches keywords case-insensitively', () => {
    const keywordItem = makeItem({
      id: 'theme',
      title: 'Toggle Mode',
      keywords: ['Theme', 'Dark'],
    })
    expect(filterCommands([keywordItem], 'THEME').map((item) => item.id)).toEqual(['theme'])
    expect(filterCommands([keywordItem], 'dark mode').map((item) => item.id)).toEqual(['theme'])
  })
})

describe('CommandPalette component', () => {
  it('filters items as the user types and renders grouped sections', async () => {
    await mountPalette([
      makeItem({ id: 'dashboard', group: 'pages', title: 'Dashboard' }),
      makeItem({ id: 'beta', group: 'containers', title: 'Beta Container', subtitle: 'nginx' }),
      makeItem({ id: 'gamma', group: 'actions', title: 'Toggle theme' }),
    ])

    expect(visibleIds()).toEqual(['dashboard', 'beta', 'gamma'])
    expect(document.body.querySelector('[data-group="pages"]')?.textContent).toContain('页面')

    await typeQuery('beta')
    expect(visibleIds()).toEqual(['beta'])

    await typeQuery('')
    expect(visibleIds()).toEqual(['dashboard', 'beta', 'gamma'])
  })

  it('navigates with ArrowDown/ArrowUp and runs the active item on Enter', async () => {
    const firstRun = vi.fn()
    const secondRun = vi.fn()
    const wrapper = await mountPalette([
      makeItem({ id: 'first', title: 'First', run: firstRun }),
      makeItem({ id: 'second', title: 'Second', run: secondRun }),
    ])

    expect(activeId()).toBe('first')

    await pressKey('ArrowDown')
    expect(activeId()).toBe('second')

    await pressKey('Enter')
    expect(secondRun).toHaveBeenCalledTimes(1)
    expect(firstRun).not.toHaveBeenCalled()
    expect(wrapper.emitted('update:open')?.at(-1)).toEqual([false])

    await pressKey('ArrowUp')
    expect(activeId()).toBe('first')

    await pressKey('ArrowUp')
    expect(activeId()).toBe('second')
  })

  it('skips disabled items during keyboard navigation and execution', async () => {
    const disabledRun = vi.fn()
    const secondRun = vi.fn()
    const thirdRun = vi.fn()
    const wrapper = await mountPalette([
      makeItem({ id: 'disabled', title: 'Disabled', disabled: true, run: disabledRun }),
      makeItem({ id: 'second', title: 'Second', run: secondRun }),
      makeItem({ id: 'third', title: 'Third', run: thirdRun }),
    ])

    expect(activeId()).toBe('second')

    await pressKey('ArrowDown')
    expect(activeId()).toBe('third')

    await pressKey('ArrowDown')
    expect(activeId()).toBe('second')

    await pressKey('ArrowUp')
    expect(activeId()).toBe('third')

    await pressKey('Enter')
    expect(thirdRun).toHaveBeenCalledTimes(1)
    expect(secondRun).not.toHaveBeenCalled()
    expect(disabledRun).not.toHaveBeenCalled()
    expect(wrapper.emitted('update:open')?.at(-1)).toEqual([false])
  })

  it('shows the empty state when no items match', async () => {
    await mountPalette([
      makeItem({ id: 'dashboard', title: 'Dashboard' }),
      makeItem({ id: 'containers', title: 'Containers' }),
    ])

    await typeQuery('no-such-command')

    expect(visibleIds()).toEqual([])
    const empty = document.body.querySelector('[data-slot="command-palette-empty"]')
    expect(empty?.textContent?.trim()).toBe(i18n.global.t('commandPalette.empty'))
  })
})
