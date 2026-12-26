export type CommandGroup = 'pages' | 'containers' | 'compose' | 'nodes' | 'actions'

export interface CommandItem {
  id: string
  group: CommandGroup
  title: string
  subtitle?: string
  keywords?: string[]
  badge?: string
  disabled?: boolean
  run: () => void
}

const DEFAULT_EMPTY_PER_GROUP = 6
const SEARCH_PER_GROUP = 20
const CAPPED_GROUPS: ReadonlySet<CommandGroup> = new Set(['containers', 'compose'])

function searchableText(item: CommandItem): string {
  return [item.title, item.subtitle ?? '', ...(item.keywords ?? [])]
    .join(' ')
    .toLowerCase()
}

function rankItem(item: CommandItem, normalizedQuery: string, tokens: string[]): number | null {
  const haystack = searchableText(item)
  if (!tokens.every((token) => haystack.includes(token))) return null

  const title = item.title.toLowerCase()
  if (title === normalizedQuery) return 0
  if (title.startsWith(normalizedQuery)) return 1
  if (title.includes(normalizedQuery)) return 2
  if (tokens.every((token) => title.includes(token))) return 3
  if (tokens.some((token) => title.includes(token))) return 4
  return 5
}

export function filterCommands(
  items: CommandItem[],
  query: string,
  maxPerGroup = DEFAULT_EMPTY_PER_GROUP,
): CommandItem[] {
  const normalizedQuery = query.trim().toLowerCase()
  const tokens = normalizedQuery.split(/\s+/).filter(Boolean)
  const isSearching = tokens.length > 0
  const groupLimit = isSearching ? Math.max(maxPerGroup, SEARCH_PER_GROUP) : maxPerGroup

  const ranked = items
    .map((item, index) => ({ item, index, rank: rankItem(item, normalizedQuery, tokens) }))
    .filter((entry): entry is { item: CommandItem; index: number; rank: number } => entry.rank !== null)
    .sort((a, b) => a.rank - b.rank || a.index - b.index)
    .map((entry) => entry.item)

  const counts: Partial<Record<CommandGroup, number>> = {}
  const result: CommandItem[] = []
  for (const item of ranked) {
    if (CAPPED_GROUPS.has(item.group)) {
      const count = counts[item.group] ?? 0
      if (count >= groupLimit) continue
      counts[item.group] = count + 1
    }
    result.push(item)
  }
  return result
}

export function isCommandPaletteShortcut(
  event: Pick<KeyboardEvent, 'key' | 'ctrlKey' | 'metaKey' | 'altKey' | 'shiftKey' | 'isComposing'>,
): boolean {
  return (
    (event.ctrlKey || event.metaKey) &&
    !event.altKey &&
    !event.shiftKey &&
    !event.isComposing &&
    event.key.toLowerCase() === 'k'
  )
}
