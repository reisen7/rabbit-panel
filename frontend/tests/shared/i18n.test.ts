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
