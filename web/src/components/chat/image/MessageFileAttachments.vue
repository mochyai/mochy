<script setup lang="ts">
import { computed, reactive } from 'vue'
import { t } from '@/shared/i18n'
import {
  Check,
  Code2,
  Download,
  Eye,
  File,
  FileQuestion,
  FileText,
  FolderPlus,
  Loader2,
} from '@/shared/icons'
import { normalizeApiError } from '@/shared/api/errors'
import { hostUi } from '@/shared/services/hostUi'
import { saveOnHost } from '@/shared/api/hostUiApi'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { fetchAttachmentBlob } from '@/features/chat/api/branchFilesApi'
import { injectSessionImageRefresh } from '@/features/chat/composables/imageRefreshContext'
import type { ImageAttachment } from '@/features/chat/types'
import { saveAttachmentToCloudSpace } from '@/features/cloud-space'
import { normalizePreviewKind, useFilePreviewStore } from '@/features/file-preview'
import { formatImageSize } from './useComposerAttachments'

const props = defineProps<{
  attachments: readonly ImageAttachment[]
  conversationId?: string | null
  align?: 'start' | 'end'
}>()

const capabilities = useCapabilitiesStore()
const filePreview = useFilePreviewStore()
const refreshHost = injectSessionImageRefresh()

const deletedKeys = reactive(new Set<string>())
const busyAction = reactive(new Map<string, 'download' | 'save'>())
const savedKeys = reactive(new Set<string>())
const errorByKey = reactive(new Map<string, string>())

const itemKey = (item: ImageAttachment, index: number) =>
  item.ref || item.fileId || item.s3Key || `${item.name ?? 'file'}-${index}`

const branchId = computed(
  () => refreshHost?.branchOf(props.conversationId) || props.conversationId || ''
)

const isDeleted = (item: ImageAttachment, index: number): boolean =>
  Boolean(item.deleted || deletedKeys.has(itemKey(item, index)))

const isDeletedError = (error: unknown): boolean => {
  const { status, code } = normalizeApiError(error)
  return status === 410 || code === 'attachment_deleted'
}

const iconOf = (item: ImageAttachment) => {
  const kind = normalizePreviewKind(undefined, item.name || '', item.mimeType)
  if (kind === 'markdown') return FileText
  if (kind === 'text') return Code2
  return File
}

const canPreview = (item: ImageAttachment): boolean => {
  const kind = normalizePreviewKind(undefined, item.name || '', item.mimeType)
  if (kind === 'unsupported') return false
  return Boolean(item.fileId || (item.ref && branchId.value))
}

const canDownload = (item: ImageAttachment): boolean =>
  Boolean(item.url || (item.ref && branchId.value))

const canSaveToSpace = (item: ImageAttachment): boolean =>
  Boolean(capabilities.cloudSpace && item.ref && branchId.value)

function handlePreview(item: ImageAttachment) {
  const name = item.name || t('session.image.attachmentFallback')
  const previewKind = normalizePreviewKind(undefined, name, item.mimeType)
  if (item.fileId && capabilities.cloudSpace) {
    void filePreview.open({
      source: 'cloud-space',
      id: item.fileId,
      name,
      path: name,
      size: item.size ?? 0,
      contentType: item.mimeType || 'application/octet-stream',
      previewKind,
      previewable: previewKind !== 'unsupported',
    })
    return
  }
  if (item.ref && branchId.value) {
    void filePreview.open({
      source: 'attachment',
      id: item.ref,
      branchId: branchId.value,
      ref: item.ref,
      name,
      path: item.ref,
      size: item.size ?? 0,
      contentType: item.mimeType || 'application/octet-stream',
      previewKind,
      previewable: previewKind !== 'unsupported',
    })
  }
}

async function handleDownload(item: ImageAttachment, index: number) {
  const key = itemKey(item, index)
  if (busyAction.has(key)) return
  errorByKey.delete(key)
  busyAction.set(key, 'download')
  try {
    let blob: Blob
    if (item.ref && branchId.value) {
      blob = await fetchAttachmentBlob(branchId.value, item.ref)
    } else if (item.url) {
      const response = await fetch(item.url)
      if (response.status === 410) {
        deletedKeys.add(key)
        return
      }
      if (!response.ok)
        throw new Error(t('session.image.downloadFailedHttp', { status: response.status }))
      blob = await response.blob()
    } else {
      return
    }
    const filename = item.name || 'attachment'
    if (hostUi.available) {
      await saveOnHost(filename, blob)
      return
    }
    const url = URL.createObjectURL(blob)
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = filename
    document.body.appendChild(anchor)
    anchor.click()
    anchor.remove()
    setTimeout(() => URL.revokeObjectURL(url), 0)
  } catch (error) {
    if (isDeletedError(error)) {
      deletedKeys.add(key)
    } else {
      errorByKey.set(key, normalizeApiError(error, t('session.image.downloadFailed')).message)
    }
  } finally {
    busyAction.delete(key)
  }
}

async function handleSaveToSpace(item: ImageAttachment, index: number) {
  const key = itemKey(item, index)
  if (!item.ref || !branchId.value || busyAction.has(key)) return
  errorByKey.delete(key)
  busyAction.set(key, 'save')
  try {
    const filename = (item.name || 'attachment').replace(/^\/+/, '')
    await saveAttachmentToCloudSpace({
      branch_id: branchId.value,
      ref: item.ref,
      dest_path: `Downloads/${filename}`,
    })
    savedKeys.add(key)
  } catch (error) {
    if (isDeletedError(error)) {
      deletedKeys.add(key)
    } else {
      errorByKey.set(key, normalizeApiError(error, t('session.image.saveFileFailed')).message)
    }
  } finally {
    busyAction.delete(key)
  }
}
</script>

<template>
  <ul
    v-if="attachments.length"
    data-testid="chat-file-attachments"
    class="chat-file-list"
    :class="{ 'is-end': align === 'end' }"
    :aria-label="t('session.image.fileAttachmentsAria')"
  >
    <li v-for="(item, index) in attachments" :key="itemKey(item, index)">
      <div
        v-if="isDeleted(item, index)"
        data-testid="chat-file-deleted"
        class="chat-file-card is-deleted"
        role="status"
      >
        <FileQuestion :size="16" class="shrink-0 text-ink-3" aria-hidden="true" />
        <div class="min-w-0 flex-1">
          <p class="truncate text-xs text-ink-3">{{ t('session.image.deletedBadge') }}</p>
          <p v-if="item.name" class="truncate text-meta text-ink-3">{{ item.name }}</p>
        </div>
      </div>

      <div v-else data-testid="chat-file-card" class="chat-file-card">
        <component :is="iconOf(item)" :size="18" class="shrink-0 text-ink-2" aria-hidden="true" />
        <div class="min-w-0 flex-1">
          <p
            class="truncate text-xs font-medium text-ink"
            :title="item.name || t('session.image.fileFallback')"
          >
            {{ item.name || t('session.image.fileFallback') }}
          </p>
          <p class="truncate text-meta tabular-nums text-ink-3">
            {{ item.size ? formatImageSize(item.size) : item.mimeType }}
          </p>
          <p v-if="errorByKey.get(itemKey(item, index))" class="mt-0.5 text-meta text-danger-ink">
            {{ errorByKey.get(itemKey(item, index)) }}
          </p>
        </div>
        <div class="chat-file-actions" data-share-ui="true">
          <button
            v-if="canPreview(item)"
            type="button"
            data-testid="chat-file-preview"
            class="chat-file-action-btn"
            :aria-label="
              t('session.image.previewItemAria', {
                name: item.name || t('session.image.fileFallback'),
              })
            "
            :title="t('session.image.preview')"
            @click.stop="handlePreview(item)"
          >
            <Eye :size="14" aria-hidden="true" />
          </button>
          <button
            v-if="canDownload(item)"
            type="button"
            data-testid="chat-file-download"
            class="chat-file-action-btn"
            :disabled="busyAction.get(itemKey(item, index)) === 'download'"
            :aria-label="
              t('session.image.downloadItemAria', {
                name: item.name || t('session.image.fileFallback'),
              })
            "
            :title="t('session.image.download')"
            @click.stop="handleDownload(item, index)"
          >
            <Loader2
              v-if="busyAction.get(itemKey(item, index)) === 'download'"
              :size="14"
              class="animate-spin"
              aria-hidden="true"
            />
            <Download v-else :size="14" aria-hidden="true" />
          </button>
          <button
            v-if="canSaveToSpace(item)"
            type="button"
            data-testid="chat-file-save-space"
            class="chat-file-action-btn"
            :disabled="
              busyAction.get(itemKey(item, index)) === 'save' || savedKeys.has(itemKey(item, index))
            "
            :aria-label="
              savedKeys.has(itemKey(item, index))
                ? t('session.image.savedToSpaceAria', {
                    name: item.name || t('session.image.fileFallback'),
                  })
                : t('session.image.saveToSpaceAria', {
                    name: item.name || t('session.image.fileFallback'),
                  })
            "
            :title="
              savedKeys.has(itemKey(item, index))
                ? t('session.image.savedToSpace')
                : t('session.image.saveToSpace')
            "
            @click.stop="handleSaveToSpace(item, index)"
          >
            <Loader2
              v-if="busyAction.get(itemKey(item, index)) === 'save'"
              :size="14"
              class="animate-spin"
              aria-hidden="true"
            />
            <Check
              v-else-if="savedKeys.has(itemKey(item, index))"
              :size="14"
              class="text-ok-ink"
              aria-hidden="true"
            />
            <FolderPlus v-else :size="14" aria-hidden="true" />
          </button>
        </div>
      </div>
    </li>
  </ul>
</template>

<style scoped>
.chat-file-list {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 4px;
  margin: 0;
  padding: 0;
  list-style: none;
  max-width: 100%;
}
.chat-file-list.is-end {
  align-items: flex-end;
}
.chat-file-card {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 200px;
  max-width: min(320px, 100%);
  padding: 8px 12px;
  border-radius: var(--radius-lg);
  border: 1px solid var(--edge);
  background: var(--fill-1);
}
.chat-file-card.is-deleted {
  min-width: 160px;
  color: var(--ink-3);
}
.chat-file-actions {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}
.chat-file-action-btn {
  display: grid;
  place-items: center;
  width: 28px;
  height: 28px;
  border: 0;
  border-radius: var(--radius-md);
  background: transparent;
  color: var(--ink-2);
  cursor: pointer;
  transition:
    background-color var(--motion-fade-duration) var(--motion-fade),
    color var(--motion-fade-duration) var(--motion-fade);
}
.chat-file-action-btn:hover:not(:disabled) {
  background: var(--fill-2);
  color: var(--ink);
}
.chat-file-action-btn:disabled {
  opacity: 0.5;
  cursor: default;
}
.chat-file-action-btn:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: 1px;
}
</style>
