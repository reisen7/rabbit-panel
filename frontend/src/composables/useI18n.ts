import { computed } from 'vue'
import type { Language } from '@/types'
import i18n, { LANGUAGE_KEY, resolveInitialLocale } from '@/locales'

let isInitialized = false

function applyLanguage(lang: Language): void {
  i18n.global.locale.value = lang
  if (typeof localStorage !== 'undefined') {
    localStorage.setItem(LANGUAGE_KEY, lang)
  }
  if (typeof document !== 'undefined') {
    document.documentElement.lang = lang
  }
}

/**
 * 统一 i18n composable：直接驱动 vue-i18n 全局 locale，
 * 确保使用 @/composables/useI18n 与直接使用 vue-i18n 的组件共享同一语言状态，
 * 且不在每个组件实例重复注册全局 watch。
 */
export function useI18n() {
  const language = computed<Language>({
    get: () => (i18n.global.locale.value === 'en-US' ? 'en-US' : 'zh-CN'),
    set: (lang: Language) => applyLanguage(lang),
  })

  const messages = computed(() => i18n.global.getLocaleMessage(language.value))

  function initLanguage(): void {
    if (isInitialized) return
    isInitialized = true
    applyLanguage(resolveInitialLocale())
  }

  function setLanguage(lang: Language): void {
    isInitialized = true
    applyLanguage(lang)
  }

  function toggleLanguage(): void {
    setLanguage(language.value === 'zh-CN' ? 'en-US' : 'zh-CN')
  }

  function t(key: string, params?: Record<string, unknown>): string {
    return params ? i18n.global.t(key, params) : i18n.global.t(key)
  }

  return {
    language,
    messages,
    t,
    setLanguage,
    toggleLanguage,
    initLanguage,
  }
}
