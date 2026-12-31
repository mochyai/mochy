<script setup lang="ts">
import { computed, onBeforeUnmount, useId, watchEffect } from 'vue'
import { t } from '@/shared/i18n'
import { useImageSources } from './useImageSources'
import { FileQuestion, Image, Quote } from '@/shared/icons'
import type { MessageImageItem } from '@/shared/models/imageCapabilities'
import type { ImageAttachment } from '@/features/chat/types'
import { isChatImageAttachment } from '@/features/chat/utils/chatImages'
import { attachmentSrc } from '@/features/chat/utils/imageQuote'
import {
  injectImageReference,
  quotableAttachmentRef,
} from '@/features/chat/composables/useImageReference'
import { injectMenuTargetRegistry } from '../messageMenu/menuTargetActions'
import ChatImages from './ChatImages.vue'
import MessageFileAttachments from './MessageFileAttachments.vue'
import { injectImageLightbox } from './imageLightboxContext'

// A user's attachments as sent: images keep their ordered picture/quote strip layout;
// non-image files render as clean preview/download/save cards.
const props = defineProps<{
  attachments: readonly ImageAttachment[]
  conversationId?: string | null
}>()

const uid = useId()
const lightbox = injectImageLightbox()
const imageRefHost = injectImageReference()
const menuTargets = injectMenuTargetRegistry()
const targetIdOf = (index: number) => `user-img-${uid}-${index}`

const imageAttachments = computed(() => props.attachments.filter(isChatImageAttachment))
const fileAttachments = computed(() =>
  props.attachments.filter((item) => !isChatImageAttachment(item))
)

// A quote stands for the stored image it quotes: until the message is read back with its
// own reference (just sent, or delivered from the queue), it is named by that one.
const originals = computed<MessageImageItem[]>(() =>
  imageAttachments.value.map((attachment, index) => ({
    src: attachment.deleted ? '' : attachmentSrc(attachment),
    s3Key: attachment.s3Key,
    fileId: attachment.fileId,
    mimeType: attachment.mimeType,
    name: attachment.name,
    size: attachment.size,
    ref: attachment.ref || attachment.quotedRef,
    alt: attachment.name || t('session.image.nthAttached', { index: index + 1 }),
    deleted: attachment.deleted,
  }))
)

const quoted = computed(() => imageAttachments.value.map((attachment) => !!attachment.quotedRef))
const layout = computed(() => {
  if (!imageAttachments.value.length) return 'none'
  if (quoted.value.every(Boolean)) return 'quotes'
  return quoted.value.some(Boolean) ? 'band' : 'uploads'
})
const numbered = computed(() => originals.value.length >= 2)
const { items, unavailable, deleted, onLoad, onError, revision } = useImageSources(
  () => props.conversationId,
  () => (layout.value === 'uploads' || layout.value === 'none' ? [] : originals.value)
)

const allQuotesDeleted = computed(
  () => layout.value === 'quotes' && items.value.length > 0 && items.value.every(deleted)
)

function open(index: number) {
  const target = items.value[index]
  if (target && deleted(target)) return
  lightbox?.open({
    items: () => items.value,
    index,
    source: 'user',
    conversationId: props.conversationId,
  })
}

const registeredMenuIds = new Set<string>()
const clearMenuTargets = () => {
  if (!menuTargets) return
  for (const id of registeredMenuIds) menuTargets.unregister(id)
  registeredMenuIds.clear()
}
watchEffect(() => {
  clearMenuTargets()
  if (!menuTargets || (layout.value !== 'quotes' && layout.value !== 'band')) return
  items.value.forEach((item, index) => {
    const id = targetIdOf(index)
    registeredMenuIds.add(id)
    menuTargets.register(id, {
      kind: 'image',
      canQuote: () => !deleted(item) && Boolean(imageRefHost && quotableAttachmentRef(item)),
      quote: () => {
        imageRefHost?.insertReference(item)
      },
    })
  })
})
onBeforeUnmount(clearMenuTargets)
</script>

<template>
  <div class="sent-attachments">
    <ChatImages
      v-if="layout === 'uploads'"
      :items="originals"
      source="user"
      numbered
      :conversation-id="conversationId"
    />

    <div
      v-else-if="layout === 'quotes'"
      data-testid="sent-quote-strip"
      class="sent-quote-strip"
      @click="open(0)"
    >
      <button
        v-for="(item, index) in items"
        :key="index"
        type="button"
        data-message-press
        data-testid="sent-quote-thumb"
        :data-menu-target-id="targetIdOf(index)"
        class="sent-quote-thumb"
        :disabled="deleted(item)"
        :aria-label="
          deleted(item)
            ? t('session.image.deletedText')
            : t('session.image.viewQuotedNth', { index: index + 1 })
        "
        @click.stop="open(index)"
      >
        <FileQuestion v-if="deleted(item)" :size="14" class="text-ink-3" aria-hidden="true" />
        <img
          v-else-if="!unavailable(item)"
          :key="revision(item)"
          :src="item.src"
          :alt="item.alt"
          class="sent-cell-img"
          @load="onLoad(item)"
          @error="onError(item)"
        />
        <Image v-else :size="14" class="text-ink-3" aria-hidden="true" />
        <span v-if="numbered" class="sent-order media-theme-dark tabular-nums" aria-hidden="true">
          {{ index + 1 }}
        </span>
      </button>
      <button
        type="button"
        data-message-press
        class="sent-quote-meta"
        :disabled="allQuotesDeleted"
        @click.stop="open(0)"
      >
        <span class="sent-quote-title">
          <Quote :size="14" class="sent-quote-mark" aria-hidden="true" />
          {{
            allQuotesDeleted
              ? t('session.image.deletedBadge')
              : items.length > 1
                ? t('session.image.quoteMultiLabel', { count: items.length })
                : t('session.image.quoteSingleLabel')
          }}
        </span>
        <span v-if="!allQuotesDeleted" class="sent-quote-sub">{{
          t('session.image.clickViewOriginal')
        }}</span>
      </button>
    </div>

    <ol
      v-else-if="layout === 'band'"
      data-testid="sent-ordered-band"
      class="sent-ordered-band"
      :aria-label="t('session.image.sentImagesAria')"
    >
      <li v-for="(item, index) in items" :key="index">
        <button
          type="button"
          data-message-press
          data-testid="sent-band-cell"
          :data-menu-target-id="targetIdOf(index)"
          class="sent-band-cell"
          :class="{ 'is-quote': quoted[index] }"
          :disabled="deleted(item)"
          :aria-label="
            deleted(item)
              ? t('session.image.deletedText')
              : quoted[index]
                ? t('session.image.viewNthQuoted', { index: index + 1 })
                : t('session.image.viewNth', { index: index + 1 })
          "
          @click.stop="open(index)"
        >
          <span v-if="deleted(item)" class="sent-deleted-label" data-testid="sent-band-deleted">
            <FileQuestion :size="16" class="text-ink-3" aria-hidden="true" />
            <span>{{ t('session.image.deletedShort') }}</span>
          </span>
          <img
            v-else-if="!unavailable(item)"
            :key="revision(item)"
            :src="item.src"
            :alt="item.alt"
            class="sent-cell-img"
            @load="onLoad(item)"
            @error="onError(item)"
          />
          <Image v-else :size="20" class="text-ink-3" aria-hidden="true" />
          <span
            v-if="quoted[index]"
            data-testid="sent-band-quote"
            class="sent-band-quote"
            role="img"
            :aria-label="t('session.image.quote')"
          >
            <Quote :size="12" aria-hidden="true" />
          </span>
          <span class="sent-order media-theme-dark tabular-nums" aria-hidden="true">
            {{ index + 1 }}
          </span>
        </button>
      </li>
    </ol>

    <MessageFileAttachments
      v-if="fileAttachments.length"
      :attachments="fileAttachments"
      :conversation-id="conversationId"
      align="end"
      show-quote-badge
    />
  </div>
</template>

<style scoped>
.sent-attachments {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 4px;
  max-width: 100%;
}
.sent-deleted-label {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 2px;
  color: var(--ink-3);
  font-size: var(--text-meta);
  line-height: 1;
}
.sent-cell-img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}
.sent-order {
  position: absolute;
  bottom: 4px;
  left: 4px;
  display: grid;
  place-items: center;
  min-width: 16px;
  height: 16px;
  padding: 0 4px;
  border-radius: var(--radius-sm);
  background: var(--color-media-scrim);
  color: var(--ink);
  font-size: var(--text-label-sm);
  line-height: 1;
  font-weight: 600;
  pointer-events: none;
}
:is(.sent-quote-thumb, .sent-band-cell, .sent-quote-meta):focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: 2px;
}

/* Quoted pictures alone: small thumbs and what they are, on one quiet strip. */
.sent-quote-strip {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  max-width: 100%;
  padding: 4px 12px 4px 4px;
  border-radius: var(--radius-lg);
  border: 1px solid var(--edge);
  background: var(--fill-1);
  cursor: zoom-in;
  transition:
    background-color var(--motion-fade-duration) var(--motion-fade),
    border-color var(--motion-fade-duration) var(--motion-fade);
}
.sent-quote-strip:hover {
  background: var(--fill-2);
  border-color: color-mix(in oklab, var(--accent-color) 36%, var(--edge));
}
.sent-quote-thumb {
  position: relative;
  display: grid;
  place-items: center;
  flex-shrink: 0;
  width: 34px;
  height: 34px;
  padding: 0;
  overflow: hidden;
  border-radius: var(--radius-md);
  border: 1px solid var(--line-strong);
  background: var(--fill-1);
  cursor: zoom-in;
}
.sent-quote-thumb .sent-order {
  bottom: 0;
  left: 0;
  min-width: 12px;
  height: 12px;
  padding: 0 2px;
  border-radius: 0 var(--radius-sm) 0 0;
}
.sent-quote-meta {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  min-width: 0;
  padding: 0;
  border: 0;
  background: transparent;
  text-align: left;
  cursor: zoom-in;
}
.sent-quote-title {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  color: var(--ink-soft);
  font-size: var(--text-xs);
  line-height: var(--text-xs--line-height);
  font-weight: 500;
  white-space: nowrap;
}
.sent-quote-mark {
  color: var(--accent-ink);
}
.sent-quote-sub {
  color: var(--ink-3);
  font-size: var(--text-meta);
  line-height: var(--text-meta--line-height);
  white-space: nowrap;
}

/* New and quoted pictures together: one row in the order sent, scrolling sideways when
   the column is narrower. */
.sent-ordered-band {
  display: flex;
  gap: 4px;
  max-width: 100%;
  margin: 0;
  padding: 4px;
  overflow-x: auto;
  overscroll-behavior-x: contain;
  list-style: none;
  border-radius: var(--radius-lg);
  border: 1px solid var(--edge);
  background: var(--fill-1);
  scrollbar-width: none;
}
.sent-ordered-band::-webkit-scrollbar {
  display: none;
}
.sent-band-cell {
  position: relative;
  display: grid;
  place-items: center;
  flex-shrink: 0;
  width: 68px;
  height: 68px;
  padding: 0;
  overflow: hidden;
  border-radius: var(--radius-md);
  border: 1px solid var(--line-strong);
  background: var(--fill-1);
  cursor: zoom-in;
}
.sent-band-cell.is-quote {
  border-color: color-mix(in oklab, var(--accent-color) 52%, var(--line-strong));
}
.sent-band-quote {
  position: absolute;
  top: 4px;
  left: 4px;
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
@media (prefers-reduced-motion: reduce) {
  .sent-quote-strip {
    transition: none;
  }
}
</style>
