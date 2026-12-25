import { describe, it, expect, beforeEach } from 'vitest'
import i18n, { LANGUAGE_KEY } from '@/locales'
import { useI18n } from '@/composables/useI18n'
import zhCN from '@/locales/zh-CN'
import enUS from '@/locales/en-US'

function messageKeys(messages: Record<string, unknown>): string[] {
  return Object.entries(messages).flatMap(([key, value]) =>
    value && typeof value === 'object'
      ? messageKeys(value as Record<string, unknown>).map(child => `${key}.${child}`)
      : [key],
  ).sort()
}

describe('Unified i18n composable (F1)', () => {
  beforeEach(() => {
    localStorage.clear()
    i18n.global.locale.value = 'zh-CN'
  })

  it('defines the same message keys in Chinese and English', () => {
    expect(messageKeys(zhCN)).toEqual(messageKeys(enUS))
  })

  it('defines A1/A2 log and diagnosis keys with matching interpolation placeholders', () => {
    const keys = [
      'container.logFilterAll',
      'container.logFilterError',
      'container.logFilterWarnPlus',
      'container.logLevelCounts',
      'container.filteredLineCount',
      'container.logTimestamps',
      'container.exportLogs',
      'container.exportLogsFailed',
      'container.logsFullscreen',
      'container.logsRestore',
      'container.historyLoading',
      'container.historyLoadFailed',
      'agent.busy',
      'agent.diagnose',
      'agent.diagnosisTitle',
      'agent.diagnosisPreparing',
      'agent.diagnosisReadOnly',
      'agent.diagnosisBusy',
      'agent.diagnosisNoLogs',
      'agent.diagnosisLogsUnavailable',
      'agent.diagnosisInspectUnavailable',
      'agent.diagnosisStatusFailed',
      'agent.diagnosisFailed',
      'agent.diagnosisRedactionFailed',
      'agent.diagnosisCancelled',
      'agent.diagnosisTarget',
      'agent.diagnosisLogLines',
    ]
    const lookup = (messages: Record<string, unknown>, key: string): string => {
      const value = key.split('.').reduce<unknown>((current, segment) => {
        if (current && typeof current === 'object') {
          return (current as Record<string, unknown>)[segment]
        }
        return undefined
      }, messages)
      expect(typeof value).toBe('string')
      return value as string
    }
    const placeholders = (message: string) => [...message.matchAll(/\{(\w+)\}/g)].map((match) => match[1]).sort()

    for (const key of keys) {
      const zh = lookup(zhCN as unknown as Record<string, unknown>, key)
      const en = lookup(enUS as unknown as Record<string, unknown>, key)
      expect(placeholders(zh), key).toEqual(placeholders(en))
    }
    expect(placeholders(lookup(zhCN as unknown as Record<string, unknown>, 'container.logFilterAll'))).toEqual(['count'])
    expect(placeholders(lookup(enUS as unknown as Record<string, unknown>, 'container.logLevelCounts'))).toEqual(['error', 'warn'])
    expect(placeholders(lookup(zhCN as unknown as Record<string, unknown>, 'container.filteredLineCount'))).toEqual(['shown', 'total'])
    expect(placeholders(lookup(enUS as unknown as Record<string, unknown>, 'agent.diagnosisTarget'))).toEqual(['target'])
    expect(placeholders(lookup(zhCN as unknown as Record<string, unknown>, 'agent.busy'))).toEqual([])
    expect(placeholders(lookup(enUS as unknown as Record<string, unknown>, 'agent.busy'))).toEqual([])
    expect(placeholders(lookup(zhCN as unknown as Record<string, unknown>, 'agent.diagnosisLogLines'))).toEqual(['count'])
    expect(placeholders(lookup(enUS as unknown as Record<string, unknown>, 'agent.diagnosisLogLines'))).toEqual(['count'])
  })

  it('keeps container.exportConfig and container.batch keys and placeholders symmetric across locales', () => {
    const lookupSubtree = (messages: Record<string, unknown>, prefix: string): Record<string, string> => {
      const entries = messageKeys(messages).filter(key => key.startsWith(prefix))
      const result: Record<string, string> = {}
      for (const key of entries) {
        const value = key.split('.').reduce<unknown>((current, segment) => {
          if (current && typeof current === 'object') {
            return (current as Record<string, unknown>)[segment]
          }
          return undefined
        }, messages)
        expect(typeof value, key).toBe('string')
        result[key] = value as string
      }
      return result
    }
    const placeholders = (message: string) => [...message.matchAll(/\{(\w+)\}/g)].map(match => match[1]).sort()

    for (const prefix of ['container.exportConfig.', 'container.batch.']) {
      const zh = lookupSubtree(zhCN as unknown as Record<string, unknown>, prefix)
      const en = lookupSubtree(enUS as unknown as Record<string, unknown>, prefix)
      expect(Object.keys(zh).sort(), prefix).toEqual(Object.keys(en).sort())
      for (const key of Object.keys(zh).sort()) {
        expect(placeholders(zh[key]!), key).toEqual(placeholders(en[key]!))
      }
    }

    const zh = lookupSubtree(zhCN as unknown as Record<string, unknown>, 'container.exportConfig.')
    const en = lookupSubtree(enUS as unknown as Record<string, unknown>, 'container.exportConfig.')
    const zhBatch = lookupSubtree(zhCN as unknown as Record<string, unknown>, 'container.batch.')
    const enBatch = lookupSubtree(enUS as unknown as Record<string, unknown>, 'container.batch.')
    expect(Object.keys(zh)).toHaveLength(34)
    expect(Object.keys(zhBatch)).toHaveLength(35)
    expect(placeholders(zh['container.exportConfig.masked']!)).toEqual(['count'])
    expect(placeholders(en['container.exportConfig.saved']!)).toEqual(['name', 'node'])
    expect(placeholders(zh['container.exportConfig.maskedSaveConfirm']!)).toEqual(['count'])
    expect(placeholders(zhBatch['container.batch.progress']!)).toEqual(['done', 'total'])
    expect(placeholders(enBatch['container.batch.summaryPartial']!)).toEqual(['failed', 'skipped', 'succeeded', 'total'])
    expect(placeholders(zhBatch['container.batch.summarySuccess']!)).toEqual(['action', 'count'])
  })

  it('syncs vue-i18n global locale when setLanguage or toggleLanguage is called', () => {
    const { language, setLanguage, toggleLanguage, t } = useI18n()

    expect(language.value).toBe('zh-CN')
    expect(i18n.global.locale.value).toBe('zh-CN')
    const zhText = t('common.confirm')

    setLanguage('en-US')
    expect(language.value).toBe('en-US')
    expect(i18n.global.locale.value).toBe('en-US')
    expect(localStorage.getItem(LANGUAGE_KEY)).toBe('en-US')
    expect(document.documentElement.lang).toBe('en-US')
    expect(i18n.global.t('common.confirm')).toBe(t('common.confirm'))
    expect(t('common.confirm')).not.toBe(zhText)

    toggleLanguage()
    expect(language.value).toBe('zh-CN')
    expect(i18n.global.locale.value).toBe('zh-CN')
    expect(localStorage.getItem(LANGUAGE_KEY)).toBe('zh-CN')
  })
})
