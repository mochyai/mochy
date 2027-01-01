<script setup lang="ts">
import { onBeforeUnmount, useId, watchEffect } from 'vue'
import { t } from '@/shared/i18n'
import { FileQuestion, Loader2, Quote } from '@/shared/icons'
import type { ImageAttachment } from '@/features/chat/types'
import { isIndirectModelAttachment } from '@/features/chat/utils/chatImages'
import { filePreviewIcon, fileTypeLabel } from '@/features/file-preview'
import { injectMenuTargetRegistry } from '../messageMenu/menuTargetActions'
import { envStatusLabel } from './deliverableEnvHelpers'
import { deliverableItemKey, useFileDeliverableActions } from './useFileDeliverableActions'
import { formatImageSize } from './useComposerAttachments'

const props = defineProps<{
  attachments: readonly ImageAttachment[]
  conversationId?: string | null
  messageId?: string | number
  align?: 'start' | 'end'
  showQuoteBadge?: boolean
}>()

const uid = useId()
const menuTargets = injectMenuTargetRegistry()
const actions = useFileDeliverableActions({
  conversationId: () => props.conversationId,
})
const { busyAction, errorByKey } = actions

const targetIdOf = (index: number) => `file-${uid}-${index}`
const itemKey = (item: ImageAttachment, index: number) =>
  deliverableItemKey(item, index, props.messageId)
const isDeleted = (item: ImageAttachment, index: number) =>
  actions.isDeleted(item, itemKey(item, index))
const isEnvInactive = (item: ImageAttachment): boolean =>
  Boolean(item.envPath && item.envStatus !== 'online')
const deletedLabelOf = (item: ImageAttachment): string =>
  item.missing ? t('deliverable.missingBadge') : t('session.image.deletedBadge')
const iconOf = (item: ImageAttachment) => filePreviewIcon(item.name || '', item.mimeType)
const titleOf = (item: ImageAttachment) =>
  item.displayName || item.name || t('session.image.fileFallback')

const metaLabelOf = (item: ImageAttachment, index: number): string => {
  const key = itemKey(item, index)
  const kind = fileTypeLabel(item.name || '', item.mimeType)
  const size = item.size !== undefined && item.size >= 0 ? formatImageSize(item.size) : ''
  if (item.envPath) {
    if (isEnvInactive(item)) {
      const parts = [kind, envStatusLabel(item.envStatus), item.envName || ''].filter(Boolean)
      return parts.join(' · ')
    }
    const parts = [kind, size, item.envName || t('env.workspaceDefaultName')].filter(Boolean)
    return parts.join(' · ')
  }
  const isSpace = Boolean(
    item.spaceEntryId || actions.effectiveFileId(item, key) || actions.effectiveSpacePath(item, key)
  )
  const parts = [kind, size, isSpace ? t('files.title') : ''].filter(Boolean)
  return parts.length ? parts.join(' · ') : item.mimeType || ''
}

const canOpenCard = (item: ImageAttachment, index: number): boolean =>
  actions.canOpen(item, itemKey(item, index))

const cardActionLabel = (item: ImageAttachment, index: number): string =>
  actions.canPreview(item, itemKey(item, index))
    ? t('session.image.previewItemAria', { name: item.name || t('session.image.fileFallback') })
    : t('session.image.downloadItemAria', { name: item.name || t('session.image.fileFallback') })

function handleCardActivate(item: ImageAttachment, index: number) {
  actions.activate(item, itemKey(item, index))
}

const registeredIds = new Set<string>()
const clearRegistered = () => {
  if (!menuTargets) return
  for (const id of registeredIds) menuTargets.unregister(id)
  registeredIds.clear()
}
watchEffect(() => {
  clearRegistered()
  if (!menuTargets) return
  props.attachments.forEach((item, index) => {
    const id = targetIdOf(index)
    const key = itemKey(item, index)
    registeredIds.add(id)
    menuTargets.register(
      id,
      actions.menuHandlerOf(
        () => item,
        () => key
      )
    )
  })
})
onBeforeUnmount(clearRegistered)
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
        class="chat-file-card file-card-surface is-deleted"
        role="status"
      >
        <span class="chat-file-icon" aria-hidden="true">
          <FileQuestion :size="20" />
        </span>
        <div class="min-w-0 flex-1">
          <p class="truncate text-sm leading-5 text-ink-3">{{ deletedLabelOf(item) }}</p>
          <p v-if="item.name" class="mt-0.5 truncate text-xs text-ink-3">{{ item.name }}</p>
        </div>
      </div>

      <div
        v-else
        data-testid="chat-file-card"
        :data-menu-target-id="targetIdOf(index)"
        :data-env-status="item.envPath ? item.envStatus : undefined"
        class="chat-file-card file-card-surface"
        :class="{
          'is-clickable': canOpenCard(item, index),
          'is-muted': isEnvInactive(item),
        }"
        @click="canOpenCard(item, index) && handleCardActivate(item, index)"
      >
        <span
          v-if="showQuoteBadge && isIndirectModelAttachment(item)"
          data-testid="chat-file-quote"
          class="chat-file-quote"
          role="img"
          :aria-label="t('session.image.quote')"
        >
          <Quote :size="12" aria-hidden="true" />
        </span>
        <button
          v-if="canOpenCard(item, index)"
          type="button"
          data-testid="chat-file-preview"
          data-message-press
          class="chat-file-main"
          :title="cardActionLabel(item, index)"
          :aria-label="cardActionLabel(item, index)"
          @click.stop="handleCardActivate(item, index)"
        >
          <span class="chat-file-icon" aria-hidden="true">
            <Loader2 v-if="busyAction.has(itemKey(item, index))" :size="20" class="animate-spin" />
            <component :is="iconOf(item)" v-else :size="20" />
          </span>
          <span class="min-w-0 flex-1 text-left">
            <span class="block truncate text-sm leading-5 font-medium text-ink">
              {{ titleOf(item) }}
            </span>
            <span class="mt-0.5 block truncate text-xs tabular-nums text-ink-3">
              {{ metaLabelOf(item, index) }}
            </span>
          </span>
        </button>
        <div v-else class="chat-file-main is-static">
          <span class="chat-file-icon" aria-hidden="true">
            <component :is="iconOf(item)" :size="20" />
          </span>
          <div class="min-w-0 flex-1">
            <p
              class="truncate text-sm leading-5 font-medium"
              :class="isEnvInactive(item) ? 'text-ink-3' : 'text-ink'"
              :title="item.name || t('session.image.fileFallback')"
            >
              {{ titleOf(item) }}
            </p>
            <p class="mt-0.5 truncate text-xs tabular-nums text-ink-3">
              {{ metaLabelOf(item, index) }}
            </p>
          </div>
        </div>
      </div>
      <p
        v-if="errorByKey.get(itemKey(item, index))"
        class="chat-file-error mt-0.5 px-1 text-meta text-danger-ink"
      >
        {{ errorByKey.get(itemKey(item, index)) }}
      </p>
    </li>
  </ul>
</template>

<style scoped>
.chat-file-list {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 8px;
  margin: 0;
  padding: 0;
  list-style: none;
  max-width: 100%;
}
.chat-file-list.is-end {
  align-items: flex-end;
}
.chat-file-list > li {
  max-width: 100%;
}
.chat-file-card {
  position: relative;
  display: flex;
  align-items: center;
  gap: 12px;
  /* Keep % out of max-width under .images-container (width: fit-content): Blink
     treats any max-width containing % as none during intrinsic max-content sizing,
     expanding the message-menu surface to the unwrapped filename width. */
  min-width: min(204px, 80cqw);
  max-width: 268px;
  padding: 10px 16px 10px 10px;
  border-radius: var(--radius-lg);
  border: 0;
  transition:
    background-color var(--motion-fade-duration) var(--motion-fade),
    box-shadow var(--motion-fade-duration) var(--motion-fade);
}
.chat-file-error {
  max-width: 268px;
}
.chat-file-card.is-clickable {
  cursor: pointer;
}
.chat-file-card.is-clickable:hover {
  --file-card-bg: var(--file-card-hover);
  box-shadow: var(--elev-0);
}
.chat-file-card.is-deleted,
.chat-file-card.is-muted {
  color: var(--ink-3);
}
.chat-file-quote {
  position: absolute;
  top: 4px;
  left: 4px;
  z-index: 1;
  display: grid;
  place-items: center;
  min-width: 16px;
  height: 16px;
  padding: 0 2px;
  border-radius: var(--radius-sm);
  background: var(--accent-color);
  color: var(--on-accent);
  pointer-events: none;
}
.chat-file-icon {
  display: grid;
  place-items: center;
  width: 40px;
  height: 40px;
  flex-shrink: 0;
  border-radius: var(--radius-md);
  background-color: color-mix(in oklch, var(--accent-fill-1) 72%, transparent);
  color: var(--accent-ink);
  transition: background-color var(--motion-fade-duration) var(--motion-fade);
}
.chat-file-card.is-clickable:hover .chat-file-icon {
  background-color: var(--accent-fill-1);
}
.chat-file-card.is-deleted .chat-file-icon,
.chat-file-card.is-muted .chat-file-icon {
  background-color: var(--fill-1);
  color: var(--ink-3);
}
.chat-file-main {
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
  flex: 1;
  padding: 0;
  border: 0;
  border-radius: var(--radius-md);
  background: transparent;
  cursor: pointer;
}
.chat-file-main.is-static {
  cursor: default;
}
.chat-file-main:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: 2px;
}
@media (prefers-reduced-motion: reduce) {
  .chat-file-card,
  .chat-file-icon {
    transition: none;
  }
}
</style>
