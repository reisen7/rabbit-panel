import { createI18n } from 'vue-i18n'
import type { Language } from '@/types'
import zhCn from './zh-CN'
import enUs from './en-US'

export const LANGUAGE_KEY = 'rabbit_panel_language'

export function resolveInitialLocale(): Language {
    if (typeof localStorage !== 'undefined') {
        const stored = localStorage.getItem(LANGUAGE_KEY)
        if (stored === 'zh-CN' || stored === 'en-US') {
            return stored
        }
    }
    if (typeof navigator !== 'undefined' && navigator.language) {
        return navigator.language.startsWith('zh') ? 'zh-CN' : 'en-US'
    }
    return 'zh-CN'
}

const initialLocale = resolveInitialLocale()
if (typeof document !== 'undefined') {
    document.documentElement.lang = initialLocale
}

const i18n = createI18n({
    legacy: false,
    locale: initialLocale,
    fallbackLocale: 'en-US',
    messages: {
        'zh-CN': zhCn,
        'en-US': enUs
    }
})

export default i18n
