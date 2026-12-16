import { describe, expect, it } from 'vitest'
import { expression, formatTime, parsePattern } from '@/features/schedule/timing'

describe('schedule editor', () => {
  it.each(['0 0 * * *', '5 9 * * 0', '0 3 * * 1', '*/15 * * * *', '30 * * * *', '0 7 * * 1-5', '15 6 1 * *'])(
    'round-trips %s without changing the schedule',
    (cron) => expect(expression(parsePattern(cron))).toBe(cron),
  )
  it('rejects blank time and keeps custom expressions editable', () => {
    expect(expression({ ...parsePattern(), time: '' })).toBe('')
    expect(parsePattern('0 8,20 * * *').frequency).toBe('custom')
  })
  it('uses the chosen time zone, not the local browser clock', () => {
    expect(formatTime(Date.parse('2026-12-16T19:00:00Z') / 1000, 'Asia/Shanghai', 'en-US')).toContain('03:00:00')
    expect(formatTime(0, 'UTC', 'zh-CN')).toBe('—')
  })
})
