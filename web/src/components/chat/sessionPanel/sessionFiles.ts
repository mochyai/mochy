import { computed, onScopeDispose, ref, watch, type Ref } from 'vue'
import { t, type PlainMessageKey } from '@/shared/i18n'
import {
  fetchBranchFiles,
  type BranchFileItem,
  type BranchFileSource,
} from '@/features/chat/api/branchFilesApi'
import { injectSessionFilesHost } from '@/features/chat/composables/sessionFilesContext'
import type { Conversation } from '@/features/chat/types'
import {
  normalizePreviewKind,
  useFilePreviewStore,
  type PreviewKind,
} from '@/features/file-preview'
import { localizeApiErrorMessage } from '@/shared/api/errorMessage'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { isEphemeralConversationId } from '@/shared/utils/conversationId'

export interface SessionFileRow {
  key: string
  id: string
  fileId?: string
  ref?: string
  name: string
  path?: string
  mime: string
  size: number
  source: BranchFileSource
  sourceLabel: string
  detail: string
  deleted: boolean
  previewKind: PreviewKind
  previewable: boolean
}

const SOURCE_LABEL_KEYS: Record<string, PlainMessageKey> = {
  uploaded: 'session.panel.fileSourceUploaded',
  delivered: 'session.panel.fileSourceDelivered',
  referenced: 'session.panel.fileSourceReferenced',
}

function formatSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return ''
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

function locationLabel(item: BranchFileItem): string {
  if (item.path) {
    const clean = item.path.replace(/^\/+/, '')
    return clean.startsWith('Uploads/') ? 'Uploads' : t('session.panel.fileSpace')
  }
  return item.ref ? t('session.panel.sessionAttachment') : ''
}

export function sessionFileRows(items: readonly BranchFileItem[]): SessionFileRow[] {
  return items.map((item, index) => {
    const mime = item.mime || item.content_type || 'application/octet-stream'
    const sourceKey = SOURCE_LABEL_KEYS[item.source]
    const sourceLabel = sourceKey ? t(sourceKey) : t('session.image.fileFallback')
    const previewKind = normalizePreviewKind(undefined, item.name, mime)
    const detail = item.deleted
      ? t('session.panel.fileDeletedMeta', { source: sourceLabel })
      : [sourceLabel, locationLabel(item), formatSize(item.size)].filter(Boolean).join(' · ')
    return {
      key: item.file_id || item.ref || item.id || `${item.name}-${index}`,
      id: item.file_id || item.id,
      ...(item.file_id ? { fileId: item.file_id } : {}),
      ...(item.ref ? { ref: item.ref } : {}),
      name: item.name,
      ...(item.path ? { path: item.path } : {}),
      mime,
      size: item.size,
      source: item.source,
      sourceLabel,
      detail,
      deleted: Boolean(item.deleted),
      previewKind,
      previewable: !item.deleted && previewKind !== 'unsupported',
    }
  })
}

export function useSessionFiles(input: {
  conversationId: Ref<string | null | undefined>
  conversation: Ref<Conversation | undefined>
  messagesCount: Ref<number>
  open: Ref<boolean>
}) {
  const host = injectSessionFilesHost()
  const filePreview = useFilePreviewStore()
  const capabilities = useCapabilitiesStore()
  const rawFiles = ref<BranchFileItem[]>([])
  const loading = ref(false)
  const error = ref('')
  let controller: AbortController | null = null
  let seq = 0

  const branchId = computed(() => {
    const id = input.conversationId.value
    if (!id || isEphemeralConversationId(id)) return ''
    return host?.branchOf(id) || input.conversation.value?.sessionId || id
  })

  const cancelInFlight = () => {
    controller?.abort()
    controller = null
    seq += 1
    loading.value = false
  }

  const refresh = async () => {
    const branch = branchId.value
    cancelInFlight()
    error.value = ''
    if (!branch) {
      rawFiles.value = []
      return
    }
    const nextController = new AbortController()
    controller = nextController
    const version = seq
    loading.value = true
    try {
      const items = host
        ? await host.fetchFiles(input.conversationId.value, nextController.signal)
        : await fetchBranchFiles(branch, nextController.signal)
      if (
        version === seq &&
        !nextController.signal.aborted &&
        branchId.value === branch &&
        input.open.value
      ) {
        rawFiles.value = items
        error.value = ''
      }
    } catch (err) {
      if (
        version === seq &&
        !nextController.signal.aborted &&
        branchId.value === branch &&
        input.open.value
      ) {
        rawFiles.value = []
        error.value = localizeApiErrorMessage(err, t('session.panel.filesLoadFailed'))
      }
    } finally {
      if (version === seq) loading.value = false
    }
  }

  watch(
    [branchId, input.open],
    ([branch, open], [prevBranch]) => {
      cancelInFlight()
      if (branch !== prevBranch) {
        rawFiles.value = []
        error.value = ''
      }
      if (open && branch) void refresh()
    },
    { immediate: true }
  )

  watch(input.messagesCount, () => {
    if (input.open.value && branchId.value) void refresh()
  })

  onScopeDispose(() => cancelInFlight())

  const files = computed(() => sessionFileRows(rawFiles.value))

  function openFile(row: SessionFileRow) {
    if (row.deleted) return
    if ((row.path || row.fileId) && capabilities.cloudSpace) {
      filePreview.requestOpen({
        source: 'cloud-space',
        id: row.fileId || row.id,
        name: row.name,
        path: row.path || row.name,
        size: row.size,
        contentType: row.mime,
        previewKind: row.previewKind,
        previewable: row.previewable,
      })
      return
    }
    if (row.ref && branchId.value) {
      filePreview.requestOpen({
        source: 'attachment',
        id: row.ref,
        branchId: branchId.value,
        ref: row.ref,
        name: row.name,
        path: row.ref,
        size: row.size,
        contentType: row.mime,
        previewKind: row.previewKind,
        previewable: row.previewable,
      })
    }
  }

  return { files, loading, error, refresh, openFile }
}
