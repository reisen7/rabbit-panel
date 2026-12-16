import type { RunStatus } from './types'

export const frequencies = ['daily', 'weekly', 'hourly', 'interval', 'custom'] as const
type Frequency = typeof frequencies[number]

export interface Pattern {
  frequency: Frequency
  time: string
  day: number
  minutes: number
  custom: string
}

export function parsePattern(cron = '0 3 * * *'): Pattern {
  const pattern: Pattern = { frequency: 'custom', time: '03:00', day: 1, minutes: 15, custom: cron }
  const interval = /^\*\/(5|10|15|20|30) \* \* \* \*$/.exec(cron)
  if (interval) return { ...pattern, frequency: 'interval', minutes: Number(interval[1]) }
  const match = /^(\d{1,2}) (\d{1,2}|\*) \* \* ([0-6]|\*)$/.exec(cron)
  if (!match) return pattern
  const [, minute = '', hour = '', day] = match
  if (hour === '*' && day !== '*') return pattern
  pattern.time = (hour === '*' ? '00' : hour.padStart(2, '0')) + ':' + minute.padStart(2, '0')
  pattern.frequency = hour === '*' ? 'hourly' : day === '*' ? 'daily' : 'weekly'
  if (day !== '*') pattern.day = Number(day)
  return pattern
}

export function expression(pattern: Pattern): string {
  if (pattern.frequency === 'custom') return pattern.custom.trim()
  if (pattern.frequency === 'interval') return '*/' + pattern.minutes + ' * * * *'
  if (!/^(?:[01]\d|2[0-3]):[0-5]\d$/.test(pattern.time)) return ''
  const [hour, minute] = pattern.time.split(':').map(Number)
  return [minute, pattern.frequency === 'hourly' ? '*' : hour, '*', '*',
    pattern.frequency === 'weekly' ? pattern.day : '*'].join(' ')
}

export function formatTime(seconds: number, timezone: string, locale: string) {
  if (!seconds) return '—'
  try {
    return new Intl.DateTimeFormat(locale, {
      timeZone: timezone, year: 'numeric', month: '2-digit', day: '2-digit',
      hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23',
    }).format(seconds * 1000)
  } catch {
    return new Date(seconds * 1000).toISOString()
  }
}

export function statusColor(status: RunStatus | '') {
  switch (status) {
    case 'success': return 'text-emerald-600 dark:text-emerald-400'
    case 'running': return 'text-blue-600 dark:text-blue-400'
    case 'failed': case 'interrupted': return 'text-destructive'
    default: return 'text-muted-foreground'
  }
}
