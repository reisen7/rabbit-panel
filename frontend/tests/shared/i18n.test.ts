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
