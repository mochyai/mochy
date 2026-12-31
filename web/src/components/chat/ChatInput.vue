<script setup lang="ts">
import { ref, computed, nextTick, watch, onBeforeUnmount } from 'vue'
import { t } from '@/shared/i18n'
import { Check, ImagePlus, Play, Send, Square, X } from '@/shared/icons'
import { cn } from '@/shared/lib/utils'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { useDraftStore } from '@/features/chat/stores/draftStore'
import { useEventListener } from '@/shared/composables/useEventListener'
import { holdVisualViewport } from '@/shared/composables/useVisualViewport'
import { MAX_IMAGE_COUNT } from '@/shared/models/imageCapabilities'
import * as chatImages from '@/features/chat/utils/chatImages'
import { isSameAttachment } from '@/features/chat/utils/imageQuote'
import ChatNotice from './ChatNotice.vue'
import { useFlowEnterMotion } from './useFlowEnterMotion'
import { springDriver, writeLengths, type SpringDriver } from '@/shared/motion/springAnimate'
import ComposerImageTray from './image/ComposerImageTray.vue'
import {
  MAX_FILE_ATTACHMENTS,
  buildPickedAttachment,
  revokePreviewUrl,
  toImageAttachment,
  toSelectedImage,
  useComposerAttachments,
  type SpacePickedAttachment,
} from './image/useComposerAttachments'
import { hasSpaceOrFileDrag, readSpaceFileDrag } from '@/shared/lib/spaceFileDrag'
import { formatMarkdownQuote, mergeQuotedMarkdown } from './messageMenu/formatMarkdownQuote'
import type { ImageAttachment } from '@/features/chat/types'

const props = defineProps<{
  integrated?: boolean
  resizeImmediately?: boolean
  isStreaming?: boolean
  // A run shows as in progress, streamed here or not: Stop and double Esc reach it.
  canStop?: boolean
  sendDisabled?: boolean
  showUploadButton?: boolean
  enableDropZone?: boolean
  composerKey?: string | null
  editing?: boolean
  // The branch ended short and nothing runs: an empty composer offers to continue it.
  canContinue?: boolean
  placeholder?: string
  /** Pure-image models require prompt text even when reference images are attached. */
  requireText?: boolean
  /** Dynamic per-model attachment cap (0..4). */
  maxImages?: number
  /** Accept arbitrary file formats (documents, code, archives, audio, PDFs) in Agent mode. */
  allowAnyFile?: boolean
}>()

const emit = defineEmits<{
  (e: 'send', payload: { text: string; attachments?: ImageAttachment[] }): void
  (e: 'stop'): void
  (e: 'continue'): void
  (e: 'cancel'): void
  /** Whether the composer holds text or images, sendable to this model or not. */
  (e: 'draft', hasDraft: boolean): void
  /** Number of attached images currently in the composer. */
  (e: 'attachments-count', count: number): void
}>()

const input = ref('')
// Rows above and below the text open and close on the layout spring, like a turn.
const flow = useFlowEnterMotion({ clip: true })
const uploadLabel = computed(() =>
  props.allowAnyFile ? t('chatUi.card.uploadFileOrImage') : t('chatUi.card.uploadImage')
)

const textareaRef = ref<HTMLTextAreaElement | null>(null)
// iOS pans even a fixed app while revealing a natively focused input, before
// visualViewport reports the new geometry. Focus within the original tap with
// preventScroll and suppress WebKit's first-focus reveal snapshot.
const isIOS =
  /iPad|iPhone|iPod/.test(navigator.userAgent) ||
  (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1)
let restoreFocusVisibility: (() => void) | undefined
let focusVisibilityTimer: ReturnType<typeof setTimeout> | undefined
const restoreVisibility = () => {
  clearTimeout(focusVisibilityTimer)
  restoreFocusVisibility?.()
  restoreFocusVisibility = undefined
}
onBeforeUnmount(restoreVisibility)
let focusTap: { x: number; y: number; time: number } | null = null
const cancelFocusTap = () => {
  focusTap = null
}
const handleTouchStart = (event: TouchEvent) => {
  cancelFocusTap()
  const touch = event.touches[0]
  if (
    !isIOS ||
    event.touches.length !== 1 ||
    !touch ||
    document.activeElement === textareaRef.value
  )
    return
  focusTap = { x: touch.clientX, y: touch.clientY, time: event.timeStamp }
}
const handleTouchMove = (event: TouchEvent) => {
  const touch = event.touches[0]
  if (
    focusTap &&
    (!touch ||
      event.touches.length !== 1 ||
      Math.hypot(touch.clientX - focusTap.x, touch.clientY - focusTap.y) > 10)
  )
    cancelFocusTap()
}
const handleTouchEnd = (event: TouchEvent) => {
  const tap = focusTap
  cancelFocusTap()
  const textarea = textareaRef.value
  // Leave scrolling, long presses, and editing an already focused field native.
  if (
    !tap ||
    !textarea ||
    !event.cancelable ||
    event.touches.length !== 0 ||
    event.timeStamp - tap.time > 500 ||
    document.activeElement === textarea
  )
    return
  event.preventDefault()
  // WebKit can ignore preventScroll while opening the keyboard for the first
  // time. A transparent input is excluded from its automatic reveal snapshot.
  // Keep focus synchronous in the touch gesture so the keyboard still opens.
  restoreVisibility()
  const opacity = textarea.style.opacity
  textarea.style.opacity = '0'
  restoreFocusVisibility = () => {
    textarea.style.opacity = opacity
  }
  textarea.focus({ preventScroll: true })
  focusVisibilityTimer = setTimeout(restoreVisibility, 0)
}

const imageInputRef = ref<HTMLInputElement | null>(null)
const photoOnlyInputRef = ref<HTMLInputElement | null>(null)
const {
  selectedImages,
  selectionError,
  effectiveMaxImages,
  unsupportedFileError,
  imageLimitError,
  imageError,
  canUploadImages,
  canAddAnyAttachment,
  abortUploads,
  uploadImage,
  uploadUrlImages,
  addImageFiles,
  addSpaceAttachments,
  addReferenceImage,
  moveImage,
  removeImage,
} = useComposerAttachments({
  maxImages: () => props.maxImages,
  allowAnyFile: () => Boolean(props.allowAnyFile),
})
const isDragOver = ref(false)
// 输入法组合态:由 compositionstart/end 维护,作为 keyCode 229 / isComposing 之外的兜底
const isComposing = ref(false)

// Draft persistence
const chatStore = useChatStore()
const drafts = useDraftStore()
const pendingRestoredImages = computed(
  () =>
    (props.composerKey ? chatStore.composerRestores[props.composerKey] : undefined)?.reduce(
      (count, item) => count + (item.attachments?.length ?? 0),
      0
    ) ?? 0
)

const saveDraft = (key?: string | null) => {
  const id = key ?? props.composerKey
  if (!id) return
  chatStore.setDraft(id, input.value)
  if (selectedImages.value.length) chatStore.composerImageDrafts.set(id, selectedImages.value)
  else chatStore.composerImageDrafts.delete(id)
  if (chatStore.inboxComposerDrafts[id]) {
    chatStore.saveInboxComposerDraft(
      id,
      input.value,
      selectedImages.value.map((image) => toImageAttachment(image, image.previewUrl))
    )
  }
}

onBeforeUnmount(() => saveDraft())

const hasText = computed(() => input.value.trim().length > 0)
// Holding anything keeps Send in the action slot and counts as a draft; whether this
// model accepts it (a pure-image model needs a prompt) only enables Send.
const hasContent = computed(() => hasText.value || selectedImages.value.length > 0)
const canSend = computed(
  () =>
    (props.requireText ? hasText.value : hasContent.value) &&
    !props.sendDisabled &&
    !unsupportedFileError.value &&
    !imageLimitError.value &&
    !selectedImages.value.some((image) => image.uploading || image.uploadError)
)

// The height follows each new line on the layout spring, bending (not restarting)
// when the next line arrives while it moves.
const reduceMotion = window.matchMedia?.('(prefers-reduced-motion: reduce)')
let heightDriver: SpringDriver | undefined
onBeforeUnmount(() => heightDriver?.stop())

// What the last full measurement saw: the text and its natural content height
// (scrollHeight at height auto).
let measuredText: string | undefined
let measuredScrollHeight = -1

/** Whether `next` is `prev` with text inserted just before the caret. */
function insertedAtCaret(prev: string, next: string, caret: number) {
  const added = next.length - prev.length
  const at = caret - added
  return (
    added >= 0 &&
    at >= 0 &&
    next.slice(0, at) === prev.slice(0, at) &&
    next.slice(caret) === prev.slice(at)
  )
}
const adjustHeight = () => {
  const textarea = textareaRef.value
  if (!textarea) return

  // Typing only inserts, and an insertion never takes lines away. At any height,
  // including one the spring is passing through, scrollHeight is the larger of the
  // content and the box, so it still equals the last natural height only when the
  // content kept that height: the spring's target is already right and it keeps
  // running untouched. One read instead of laying out at height auto. Anything else
  // (deleting, replacing a selection) measures again.
  const text = textarea.value
  const inserted =
    measuredText !== undefined && insertedAtCaret(measuredText, text, textarea.selectionEnd)
  if (inserted && !props.resizeImmediately && textarea.scrollHeight === measuredScrollHeight) {
    measuredText = text
    return
  }

  const moving = heightDriver?.running ? heightDriver.state().at.height : undefined
  const currentHeight = moving ?? textarea.getBoundingClientRect().height
  // Measure natural content height without painting the temporary auto height.
  textarea.style.height = 'auto'
  const borderHeight = textarea.offsetHeight - textarea.clientHeight
  measuredText = text
  measuredScrollHeight = textarea.scrollHeight
  const targetHeight = Math.min(measuredScrollHeight + borderHeight, 160)
  // Map transitions capture destination geometry while this composer is hidden.
  // Settle restored/prefilled drafts before that capture instead of running a
  // second height animation underneath the bubble morph and dock slide.
  if (props.resizeImmediately || reduceMotion?.matches) {
    heightDriver?.stop()
    textarea.style.height = `${targetHeight}px`
    return
  }
  textarea.style.height = `${currentHeight}px`
  heightDriver ??= springDriver(writeLengths(textarea), {
    motion: 'layout',
    from: { height: currentHeight },
  })
  heightDriver.to({ height: targetHeight }, { height: currentHeight })
}

const handleInput = () => {
  adjustHeight()
}

// The picker always settles with change or cancel; the composer stays under its menu until then.
let releaseViewport: (() => void) | undefined
const settleImagePicker = () => {
  releaseViewport?.()
  releaseViewport = undefined
}

const openImagePicker = () => {
  if (!canAddAnyAttachment() || !imageInputRef.value) return
  releaseViewport = holdVisualViewport()
  imageInputRef.value.click()
}

const openPhotoOnlyPicker = () => {
  if (!canUploadImages()) {
    if (effectiveMaxImages.value > 0) {
      selectionError.value = t('session.image.maxImages', { max: effectiveMaxImages.value })
    }
    return
  }
  if (!photoOnlyInputRef.value) return
  releaseViewport = holdVisualViewport()
  photoOnlyInputRef.value.click()
}

onBeforeUnmount(() => {
  abortUploads()
  if (props.editing) selectedImages.value.forEach(revokePreviewUrl)
  settleImagePicker()
})

const handleImageSelect = async (event: Event) => {
  settleImagePicker()
  const inputEl = event.target as HTMLInputElement
  const files = Array.from(inputEl.files || [])
  await addImageFiles(files)

  inputEl.value = ''
}

const handlePaste = (event: ClipboardEvent) => {
  const rawFiles = Array.from(event.clipboardData?.files || [])
  const files = props.allowAnyFile ? rawFiles : rawFiles.filter(chatImages.pastedAsImage)
  if (files.length === 0) return
  // Let the textarea paste accompanying text at the current selection as usual.
  if (!event.clipboardData?.getData('text/plain')) event.preventDefault()
  void addImageFiles(files)
}

const handleDragOver = (event: DragEvent) => {
  if (props.enableDropZone === false) return
  if (!hasSpaceOrFileDrag(event)) return
  event.preventDefault()
  if (!canAddAnyAttachment()) {
    isDragOver.value = false
    return
  }
  isDragOver.value = true
}

const handleDragLeave = (event: DragEvent) => {
  if (props.enableDropZone === false) return
  if (!event.currentTarget) return
  const currentTarget = event.currentTarget as HTMLElement
  const relatedTarget = event.relatedTarget as Node | null
  if (!relatedTarget || !currentTarget.contains(relatedTarget)) {
    isDragOver.value = false
  }
}

const handleDrop = async (event: DragEvent) => {
  if (props.enableDropZone === false) return
  if (!hasSpaceOrFileDrag(event)) return
  event.preventDefault()
  isDragOver.value = false
  const parsed = readSpaceFileDrag(event)
  if (parsed) {
    addSpaceAttachments([
      buildPickedAttachment({
        fileId: parsed.fileId,
        name: parsed.name,
        contentType: parsed.contentType,
        size: parsed.size,
        spacePath: parsed.path,
      }),
    ])
    return
  }
  const files = Array.from(event.dataTransfer?.files || [])
  await addImageFiles(files)
}

const handleSend = () => {
  if (!canSend.value) return
  emit('send', {
    text: input.value,
    // A stored, quoted, or space-referenced image keeps its preview as the display URL (it has no bytes);
    // a session reload uses the server's signed URL instead.
    attachments: selectedImages.value.map((image) =>
      toImageAttachment(
        image,
        image.s3Key || image.quotedRef || image.fileId ? image.previewUrl : undefined
      )
    ),
  })
  input.value = ''
  selectionError.value = ''
  // Only revoke ObjectURLs for images NOT sent with s3Key (those need previewUrl for display)
  selectedImages.value.forEach((img) => {
    if (!img.s3Key && !img.quotedRef && !img.fileId) revokePreviewUrl(img)
  })
  selectedImages.value = []
  if (props.composerKey) {
    chatStore.clearDraft(props.composerKey)
    chatStore.composerImageDrafts.delete(props.composerKey)
    chatStore.clearInboxComposerDraft(props.composerKey)
  }
  restoreQueuedInput()
  nextTick(() => {
    adjustHeight()
  })
}

let lastEscapeAt: number | null = null

watch([() => props.canStop, () => props.composerKey], () => {
  lastEscapeAt = null
})

const handleStop = () => {
  lastEscapeAt = null
  emit('stop')
}

const handleCompositionStart = () => {
  isComposing.value = true
}

const handleCompositionEnd = () => {
  isComposing.value = false
}

const handleKeydown = (e: KeyboardEvent) => {
  if (props.editing && e.key === 'Escape' && !e.isComposing && !isComposing.value) {
    e.preventDefault()
    emit('cancel')
    return
  }
  if (props.editing && !e.metaKey && !e.ctrlKey) return
  if (e.key !== 'Enter' || e.shiftKey) return

  // 输入法组合态的回车只用于确认候选词,不发送。
  // 走到这里 e.key 必为 'Enter'(key==='Process' 的确认态已被开头的 early-return 挡掉),
  // 故 Enter 分支内的兜底只能靠 keyCode 229(legacy)与手动维护的组合标志。
  if (e.isComposing || e.keyCode === 229 || isComposing.value) return

  e.preventDefault()
  handleSend()
}

const handleStopKeydown = (e: KeyboardEvent) => {
  if (
    !props.canStop ||
    e.key !== 'Escape' ||
    e.defaultPrevented ||
    e.isComposing ||
    e.keyCode === 229 ||
    isComposing.value ||
    e.ctrlKey ||
    e.altKey ||
    e.metaKey ||
    e.shiftKey
  ) {
    lastEscapeAt = null
    return
  }
  if (e.repeat) return
  const now = performance.now()
  if (lastEscapeAt !== null && now - lastEscapeAt <= 500) {
    e.preventDefault()
    handleStop()
  } else {
    lastEscapeAt = now
  }
}

useEventListener(window, 'keydown', handleStopKeydown)

function setText(text: string, attachments?: ImageAttachment[]) {
  if (attachments) {
    abortUploads()
    const [kept, refusal] = chatImages.admitChatAttachments(
      attachments,
      Boolean(props.allowAnyFile)
    )
    selectionError.value = refusal
    selectedImages.value.forEach(revokePreviewUrl)
    selectedImages.value = kept.map((image, i) => toSelectedImage(image, `fork-${i}`))
    uploadUrlImages()
  }
  input.value = text
  saveDraft()
  void nextTick(adjustHeight)
}

// Withdrawn or unsent turns come back ahead of whatever is typed now. Always reserve
// up to MAX_IMAGE_COUNT (never the current model's lower cap) so switching to a
// text-only / maxImages=0 model never drops withdrawn attachments.
let restoredImageSeq = 0
function restoreQueuedInput() {
  if (!props.composerKey) return
  const currentImages = selectedImages.value.filter((item) => item.kind !== 'file').length
  const currentFiles = selectedImages.value.length - currentImages
  const imageRoom = Math.max(MAX_IMAGE_COUNT - currentImages, 0)
  const fileRoom = props.allowAnyFile ? Math.max(MAX_FILE_ATTACHMENTS - currentFiles, 0) : 0
  const restores = chatStore.takeComposerRestores(props.composerKey, imageRoom, fileRoom)
  if (!restores.length) return
  const texts = restores.map((item) => item.text.trim()).filter(Boolean)
  if (input.value.trim()) texts.push(input.value)
  input.value = texts.join('\n')
  const [images, refusal] = chatImages.admitChatAttachments(
    restores.flatMap((r) => r.attachments ?? []),
    Boolean(props.allowAnyFile)
  )
  if (refusal) selectionError.value = refusal
  selectedImages.value.push(
    ...images.map((image) => toSelectedImage(image, `restored-${restoredImageSeq++}`))
  )
  uploadUrlImages()
  saveDraft()
  void nextTick(adjustHeight)
}

watch(
  () => props.composerKey,
  (newId, oldId) => {
    // A draft becoming the branch its first message opened is the same composer going on:
    // what it holds, uploads in flight included, is kept under the branch's key alone.
    if (oldId && newId && drafts.adopted[oldId] === newId) return saveDraft()
    if (oldId) saveDraft(oldId)
    abortUploads()
    selectionError.value = ''
    const recovered = newId ? chatStore.inboxComposerDrafts[newId] : undefined
    const images = newId ? chatStore.composerImageDrafts.get(newId) : undefined
    input.value = recovered?.text ?? (newId && chatStore.drafts[newId]) ?? ''
    if (!oldId) selectedImages.value.forEach(revokePreviewUrl)
    if (images) {
      selectedImages.value = images
    } else {
      const [kept, refusal] = chatImages.admitChatAttachments(
        recovered?.attachments ?? [],
        Boolean(props.allowAnyFile)
      )
      if (refusal) selectionError.value = refusal
      selectedImages.value = kept.map((image) =>
        toSelectedImage(image, `restored-${restoredImageSeq++}`)
      )
      if (refusal) saveDraft()
    }
    uploadUrlImages()
    restoreQueuedInput()
    void nextTick(adjustHeight)
  },
  { immediate: true }
)

watch([input, selectedImages], () => saveDraft(), { deep: true })
watch(
  () => (props.composerKey ? chatStore.drafts[props.composerKey] : undefined),
  (draftText) => {
    if (draftText !== undefined && draftText !== input.value) {
      input.value = draftText
      void nextTick(adjustHeight)
    }
  }
)
// Report after restoration, including switches between two conversations with drafts.
watch([hasContent, () => props.composerKey], ([hasDraft]) => emit('draft', hasDraft), {
  immediate: true,
})
watch(
  () => selectedImages.value.length,
  (count) => emit('attachments-count', count),
  { immediate: true }
)

watch(
  () => props.composerKey && chatStore.inboxComposerDrafts[props.composerKey]?.attachments,
  (attachments) => {
    if (!attachments) return
    for (const image of selectedImages.value) {
      const recovered = attachments.find((item) => isSameAttachment(image, item))
      if (recovered?.url && recovered.url !== image.previewUrl) image.previewUrl = recovered.url
    }
  },
  { deep: true }
)

watch(
  () => (props.composerKey ? chatStore.composerRestores[props.composerKey] : undefined),
  restoreQueuedInput
)

function insertQuote(rawText: string, options?: { code?: boolean }) {
  const block = formatMarkdownQuote(rawText, options)
  if (!block) return
  const textarea = textareaRef.value
  const currentCaret = textarea ? textarea.selectionEnd : input.value.length
  const merged = mergeQuotedMarkdown(input.value, block, currentCaret)
  input.value = merged.value
  saveDraft()
  textarea?.focus({ preventScroll: true })
  textarea?.setSelectionRange(merged.caret, merged.caret)
  void nextTick(() => {
    adjustHeight()
    if (textarea) {
      textarea.setSelectionRange(merged.caret, merged.caret)
      if (merged.caret >= input.value.length) textarea.scrollTop = textarea.scrollHeight
    }
  })
}

defineExpose({
  setText,
  insertQuote,
  openImagePicker,
  openPhotoOnlyPicker,
  addImageFiles,
  addSpaceAttachments: (items: SpacePickedAttachment[]) => addSpaceAttachments(items),
  addReferenceImage,
  selectedImages,
  focus: () => {
    const textarea = textareaRef.value
    textarea?.focus({ preventScroll: true })
    textarea?.setSelectionRange(input.value.length, input.value.length)
  },
})
</script>

<template>
  <div
    class="px-4 pt-1 pb-[max(2px,env(safe-area-inset-bottom))] rounded-lg transition-colors"
    :class="[
      { 'chat-input-integrated workspace-raised': integrated, 'chat-input-editor': editing },
      isDragOver ? 'bg-accent-fill-1' : '',
    ]"
    @dragover="handleDragOver"
    @dragleave="handleDragLeave"
    @drop="handleDrop"
  >
    <input
      ref="imageInputRef"
      type="file"
      :accept="allowAnyFile ? undefined : chatImages.CHAT_IMAGE_TYPES.join(',')"
      multiple
      class="hidden"
      @change="handleImageSelect"
      @cancel="settleImagePicker"
    />
    <input
      ref="photoOnlyInputRef"
      type="file"
      :accept="chatImages.CHAT_IMAGE_TYPES.join(',')"
      multiple
      class="hidden"
      @change="handleImageSelect"
      @cancel="settleImagePicker"
    />

    <Transition
      :css="false"
      @before-enter="flow.beforeEnter"
      @enter="flow.enter"
      @enter-cancelled="flow.cancel"
      @leave="flow.leave"
    >
      <div v-if="pendingRestoredImages" class="flow-root">
        <p class="mb-2 text-xs text-ink-2" role="status">
          {{ t('chatUi.input.restoredImagesHint', { count: pendingRestoredImages }) }}
        </p>
      </div>
    </Transition>

    <Transition
      :css="false"
      @before-enter="flow.beforeEnter"
      @enter="flow.enter"
      @enter-cancelled="flow.cancel"
      @leave="flow.leave"
    >
      <div v-if="imageError" class="flow-root">
        <ChatNotice :message="imageError" class="mb-2" />
      </div>
    </Transition>

    <Transition
      :css="false"
      @before-enter="flow.beforeEnter"
      @enter="flow.enter"
      @enter-cancelled="flow.cancel"
      @leave="flow.leave"
    >
      <div v-if="selectedImages.length > 0" class="flow-root">
        <ComposerImageTray
          :images="selectedImages"
          :editing="editing"
          class="mb-2"
          @remove="removeImage"
          @move="moveImage"
          @retry="uploadImage"
        />
      </div>
    </Transition>

    <div class="chat-input-content relative flex items-end gap-2 group">
      <button
        v-if="showUploadButton !== false"
        type="button"
        :disabled="!canAddAnyAttachment()"
        :class="
          cn(
            'p-2 rounded-full transition-all duration-200 flex items-center justify-center shrink-0',
            !canAddAnyAttachment()
              ? 'bg-transparent text-ink-2 cursor-not-allowed opacity-50'
              : 'bg-fill-1 text-ink-2 hover:bg-fill-2'
          )
        "
        :title="uploadLabel"
        :aria-label="uploadLabel"
        @click="openImagePicker"
      >
        <ImagePlus class="w-4 h-4" aria-hidden="true" />
      </button>

      <!-- enterkeyhint=send:iOS 第三方输入法据此把回车键显示为"发送",长按才给"换行"
           (以文本插入,key 不是 Enter,不会触发发送);缺省时轻点与长按都是同一个 Enter -->
      <textarea
        ref="textareaRef"
        v-model="input"
        :aria-label="editing ? t('chatUi.input.ariaEdit') : t('chatUi.input.ariaMessage')"
        :rows="editing ? 4 : 1"
        :enterkeyhint="editing ? 'enter' : 'send'"
        class="flex-1 rounded-md px-3 py-2 text-sm text-ink placeholder:text-ink-3 resize-none max-h-40 min-h-[36px] leading-relaxed scrollbar-hide"
        :class="!integrated ? 'surface-input' : ''"
        :placeholder="placeholder || t('chatUi.input.placeholder')"
        @touchstart="handleTouchStart"
        @touchmove="handleTouchMove"
        @touchcancel="cancelFocusTap"
        @touchend="handleTouchEnd"
        @input="handleInput"
        @paste="handlePaste"
        @keydown="handleKeydown"
        @compositionstart="handleCompositionStart"
        @compositionend="handleCompositionEnd"
      ></textarea>

      <div v-if="integrated && !editing" class="chat-input-toolbar">
        <slot name="toolbar" />
      </div>
      <div class="chat-input-actions flex items-end gap-2 shrink-0">
        <button
          v-if="editing"
          type="button"
          class="chat-input-button text-ink-2 hover:bg-fill-1"
          :aria-label="t('chatUi.input.cancelEdit')"
          :title="t('chatUi.input.cancelEdit')"
          @click="emit('cancel')"
        >
          <X class="w-4 h-4" />
        </button>
        <button
          v-if="canStop && !hasContent"
          type="button"
          class="chat-input-button bg-destructive text-destructive-foreground hover:bg-destructive/90"
          :aria-label="t('chatUi.input.stop')"
          :title="t('chatUi.input.stopTitle')"
          @click="handleStop"
        >
          <Square class="chat-input-stop-icon w-4 h-4" />
        </button>
        <button
          v-else-if="canContinue && !hasContent"
          type="button"
          class="chat-input-button bg-ok text-on-ok hover:bg-ok-hover"
          data-testid="continue-run"
          :aria-label="t('chatUi.input.continue')"
          :title="t('chatUi.input.continueTitle')"
          @click="emit('continue')"
        >
          <Play class="chat-input-play-icon w-4 h-4" />
        </button>
        <!-- mousedown.prevent:点按钮不让输入框失焦,iOS 键盘留着,和键盘上的"发送"一致;
             收键盘会让视口变化、整页重排,正是发送那一下卡顿的来源。iOS 的失焦发生在
             点按合成的 mousedown 上,取消 pointerdown 拦不住 -->
        <button
          v-else
          type="button"
          :aria-label="editing ? t('chatUi.input.confirmEdit') : t('chatUi.input.send')"
          :disabled="!canSend"
          :class="
            cn(
              'chat-input-send chat-input-button',
              canSend
                ? 'bg-accent-color text-on-accent hover:bg-accent-hover'
                : 'bg-fill-1 text-ink-3 cursor-not-allowed'
            )
          "
          :title="
            editing
              ? t('chatUi.input.confirmEditTitle')
              : isStreaming
                ? t('chatUi.input.queueSendTitle')
                : t('chatUi.input.send')
          "
          @mousedown.prevent
          @click="handleSend"
        >
          <Check v-if="editing" class="w-4 h-4" />
          <Send v-else class="chat-input-send-icon w-4 h-4" />
        </button>
      </div>
    </div>
    <Transition
      :css="false"
      @before-enter="flow.beforeEnter"
      @enter="flow.enter"
      @enter-cancelled="flow.cancel"
      @leave="flow.leave"
    >
      <div v-if="isDragOver && props.enableDropZone !== false" class="flow-root">
        <div
          class="mt-2 rounded-md border border-dashed border-accent-color/40 bg-accent-fill-1 px-2 py-1 text-center text-xs text-accent-ink"
        >
          {{
            allowAnyFile ? t('chatUi.card.dropToUploadFile') : t('chatUi.card.dropToUploadImage')
          }}
        </div>
      </div>
    </Transition>
  </div>
</template>

<style scoped>
.chat-input-content textarea {
  transition:
    border-color 180ms ease,
    box-shadow 180ms ease,
    background-color 180ms ease;
}
.chat-input-integrated {
  position: relative;
  margin: 4px 16px max(8px, env(safe-area-inset-bottom));
  padding: 10px 12px;
  border-radius: 16px;
  transition: box-shadow 180ms ease;
}
.chat-input-editor {
  margin: 0;
}
.chat-input-integrated .chat-input-content {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  gap: 8px;
}
.chat-input-integrated textarea {
  grid-column: 1 / -1;
  grid-row: 1;
  width: 100%;
  min-height: 30px;
  padding: 2px 2px;
  border-radius: 6px;
  background: transparent;
  outline: none;
}
.chat-input-toolbar {
  display: flex;
  align-items: center;
  min-width: 0;
  gap: 6px;
}
.chat-input-button {
  display: flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  width: 32px;
  height: 32px;
  border-radius: 9999px;
  transition:
    background-color 120ms ease,
    color 120ms ease,
    transform 120ms ease;
}
.chat-input-button:not(:disabled):active {
  transform: scale(0.98);
}
.chat-input-integrated .chat-input-actions {
  grid-column: 2;
  grid-row: 2;
  align-self: center;
  margin: -2px -2px -2px 0;
}
.chat-input-integrated .chat-input-button {
  width: 38px;
  height: 38px;
}
/* Paper-plane circumcenter and centroid sit top-right of its square viewBox; nudging
   down-left puts all three tips equidistant from the circular button rim. */
.chat-input-integrated .chat-input-send-icon {
  width: 19px;
  height: 19px;
  transform: translate(-0.75px, 0.75px);
}
.chat-input-integrated .chat-input-stop-icon,
.chat-input-integrated .chat-input-play-icon {
  width: 17px;
  height: 17px;
}
.chat-input-integrated .chat-input-play-icon {
  transform: translateX(0.75px);
}
.chat-input-integrated .chat-input-content > button {
  grid-column: 1;
  grid-row: 2;
  justify-self: start;
}
@media (max-width: 480px) {
  .chat-input-integrated {
    margin-inline: 12px;
    padding-inline: 12px;
  }
}

.scrollbar-hide::-webkit-scrollbar {
  display: none;
}
.scrollbar-hide {
  -ms-overflow-style: none;
  scrollbar-width: none;
}

@media (prefers-reduced-motion: reduce) {
  .chat-input-content textarea,
  .chat-input-integrated {
    transition: none;
  }
}
</style>
