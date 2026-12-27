import { computed, onUnmounted, ref, type Ref } from 'vue'
import { t } from '@/shared/i18n'
import type { ChatHeaderNoticeItem, HeaderNotice } from './ChatHeaderNotice.vue'

/**
 * Single top capsule under the chat title bar, prioritized:
 * transient feedback > outage/stop-hold > persistent notice.
 */
export function useChatHeaderBanner(options: {
  isOffline: Ref<boolean>
  stopHeldUp: Ref<boolean>
  showSharePreview: Ref<boolean>
  headerNotice: Ref<HeaderNotice | null | undefined>
}) {
  const transientNotice = ref<ChatHeaderNoticeItem | null>(null)
  let transientNoticeTimer: ReturnType<typeof setTimeout> | undefined

  function clearNotice() {
    clearTimeout(transientNoticeTimer)
    transientNoticeTimer = undefined
    transientNotice.value = null
  }

  function showNotice(notice: ChatHeaderNoticeItem, durationMs = 2000) {
    clearTimeout(transientNoticeTimer)
    transientNotice.value = notice
    transientNoticeTimer = setTimeout(() => {
      transientNotice.value = null
    }, durationMs)
  }

  const showCopyResult = (result: 'copied' | 'failed') =>
    showNotice(
      {
        key: result,
        kind: result === 'copied' ? 'success' : 'error',
        message: result === 'copied' ? t('session.banner.copied') : t('session.banner.copyFailed'),
        testId: 'message-copy-result',
      },
      1500
    )

  onUnmounted(() => clearTimeout(transientNoticeTimer))

  const headerBannerNotice = computed<ChatHeaderNoticeItem | null>(() => {
    if (transientNotice.value) return transientNotice.value
    if (options.isOffline.value || options.stopHeldUp.value) {
      return {
        key: 'connection',
        kind: 'connection',
        message: options.stopHeldUp.value
          ? t('session.banner.waitingReconnectStop')
          : t('session.banner.offline'),
      }
    }
    if (options.headerNotice.value && !options.showSharePreview.value) {
      return options.headerNotice.value
    }
    return null
  })

  return { headerBannerNotice, showNotice, clearNotice, showCopyResult }
}
