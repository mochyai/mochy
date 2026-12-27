import { computed } from 'vue'
import { locale } from '@/shared/i18n'

/** Active language tag for `md-editor-v3` (`zh-CN` or `en-US`). */
export const markdownLanguage = computed<'zh-CN' | 'en-US'>(() =>
  locale.value === 'zh-CN' ? 'zh-CN' : 'en-US'
)
