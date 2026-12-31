import { computed, ref, watch, type ComputedRef, type Ref } from 'vue'
import { t } from '@/shared/i18n'
import type { Message } from '@/features/chat/types'
import type { ChatVirtualRow } from '@/features/chat/utils/todoChapters'
import { useShareImageExport } from './useShareImageExport'

export type ShareExportTheme = 'light' | 'dark'

export const shareRowTimestamp = (row: ChatVirtualRow): number =>
  row.kind === 'message' ? row.msg.timestamp : row.labelSource.timestamp

export interface UseSharePreviewOptions {
  showSharePreview: Ref<boolean>
  area: Ref<HTMLElement | null>
  rows: ComputedRef<ChatVirtualRow[]>
  conversationId: () => string | null | undefined
  isStreaming: () => boolean | undefined
  isDark: Ref<boolean>
}

export function useSharePreview(options: UseSharePreviewOptions) {
  const { showSharePreview, area, rows, isDark } = options
  const shareSelectedIds = ref<Set<string>>(new Set())
  const shareExportTheme = ref<ShareExportTheme>('light')
  const shareExportThemeClass = computed(() => `chat-share-theme-${shareExportTheme.value}`)
  // The retries on the way (retrying, recovered, a switch) are left out unless asked
  // for; how a reply stopped is its outcome and always shows.
  const shareShowRetries = ref(false)
  const hasShareRetries = computed(() =>
    rows.value.some(
      (row) => row.kind === 'message' && row.msg.trouble && row.msg.trouble.state !== 'stopped'
    )
  )
  const selectedShareRows = computed(() =>
    rows.value.filter((row) => shareSelectedIds.value.has(row.id))
  )
  const shareCropDummyMessage = computed<Message>(() => ({
    id: `share-crop-dummy-${options.conversationId() ?? 'chat'}`,
    conversationId: options.conversationId() ?? 'share-export',
    role: 'user',
    content: 'Share calibration message',
    timestamp: selectedShareRows.value[0]
      ? shareRowTimestamp(selectedShareRows.value[0])
      : Date.now(),
    status: 'sent',
  }))
  const hasShareMessages = computed(() => rows.value.length > 0)
  const selectedShareCount = computed(() => selectedShareRows.value.length)
  const allShareSelected = computed(
    () => hasShareMessages.value && selectedShareCount.value === rows.value.length
  )
  const {
    state: shareExportState,
    errorMessage: shareErrorMessage,
    exporting: isShareExporting,
    canExport: canExportShareImage,
    reset: resetShareStatus,
    download: handleShareDownload,
    copy: handleShareCopy,
  } = useShareImageExport({
    area,
    selectedCount: () => selectedShareCount.value,
  })
  const shareStatusText = computed(() => {
    if (shareExportState.value === 'rendering') return t('chat.share.statusRendering')
    if (shareExportState.value === 'copied') return t('chat.share.statusCopied')
    if (shareExportState.value === 'downloaded') return t('chat.share.statusDownloaded')
    if (shareExportState.value === 'shared') return t('chat.share.statusShared')
    if (shareExportState.value === 'error') return shareErrorMessage.value
    if (!hasShareMessages.value) return t('chat.share.statusEmpty')

    const params = { selected: selectedShareCount.value, total: rows.value.length }
    return options.isStreaming()
      ? t('chat.share.selectedSummaryStreaming', params)
      : t('chat.share.selectedSummary', params)
  })

  const setShareExportTheme = (theme: ShareExportTheme) => {
    shareExportTheme.value = theme
    resetShareStatus()
  }

  const setAllShareMessagesSelected = (selected: boolean) => {
    shareSelectedIds.value = selected ? new Set(rows.value.map((row) => row.id)) : new Set()
    resetShareStatus()
  }

  const toggleShareRetries = () => {
    shareShowRetries.value = !shareShowRetries.value
    resetShareStatus()
  }

  const toggleShareMessage = (rowId: string) => {
    const next = new Set(shareSelectedIds.value)
    if (!next.delete(rowId)) next.add(rowId)
    shareSelectedIds.value = next
    resetShareStatus()
  }

  // From a message's menu: the preview opens with that message alone chosen.
  const openSharePreview = (rowIds: string[]) => {
    shareExportTheme.value = isDark.value ? 'dark' : 'light'
    shareShowRetries.value = false
    shareSelectedIds.value = new Set(rowIds)
    resetShareStatus()
    showSharePreview.value = true
  }

  const toggleSharePreview = () => {
    if (showSharePreview.value) {
      showSharePreview.value = false
      resetShareStatus()
      return
    }
    if (!hasShareMessages.value) return
    openSharePreview(rows.value.map((row) => row.id))
  }

  watch(
    () => rows.value.map((row) => row.id),
    (rowIds, previousRowIds) => {
      if (!showSharePreview.value) return

      const availableIds = new Set(rowIds)
      const previousIds = new Set(previousRowIds)
      const nextSelectedIds = new Set<string>()
      for (const id of shareSelectedIds.value) {
        if (availableIds.has(id)) nextSelectedIds.add(id)
      }
      for (const id of rowIds) {
        // Only newly arrived rows are selected automatically. A refresh or
        // streaming update must preserve rows the user explicitly excluded.
        if (!previousIds.has(id)) nextSelectedIds.add(id)
      }
      shareSelectedIds.value = nextSelectedIds
      resetShareStatus()
    },
    { deep: false }
  )

  return {
    shareSelectedIds,
    shareExportState,
    isShareExporting,
    canExportShareImage,
    handleShareDownload,
    handleShareCopy,
    shareExportTheme,
    shareExportThemeClass,
    shareShowRetries,
    hasShareRetries,
    selectedShareRows,
    shareCropDummyMessage,
    hasShareMessages,
    selectedShareCount,
    allShareSelected,
    shareStatusText,
    setShareExportTheme,
    setAllShareMessagesSelected,
    toggleShareRetries,
    toggleShareMessage,
    toggleSharePreview,
    openSharePreview,
  }
}
