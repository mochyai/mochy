<script setup lang="ts">
import { computed, nextTick, onScopeDispose, ref, watch } from 'vue'
import { storeToRefs } from 'pinia'
import { Check, X } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { useMediaQuery } from '@/shared/composables/useMediaQuery'
import { useHistoryLayer } from '@/shared/composables/useHistoryLayer'
import { viewportHeight, viewportOffsetTop } from '@/shared/composables/useVisualViewport'
import { useWorkspaceReveal } from '../composables/useWorkspaceReveal'

export type InspectorVariant = 'files' | 'env'
export type InspectorHistoryKey = 'workspace-files' | 'workspace-env'

const props = withDefaults(
  defineProps<{
    open: boolean
    title: string
    subtitle?: string
    filePath?: string
    contentKey?: string
    variant?: InspectorVariant
    historyKey?: InspectorHistoryKey
    revealTarget?: HTMLElement | null
    inspectorWidth?: number
    minWidth?: number
    maxWidth?: number
    isOverlay?: boolean
    mobile?: boolean
    scrollable?: boolean
    ariaLabel?: string
  }>(),
  {
    subtitle: '',
    filePath: '',
    contentKey: '',
    variant: 'files',
    historyKey: undefined,
    revealTarget: null,
    inspectorWidth: 420,
    minWidth: 320,
    maxWidth: 640,
    isOverlay: false,
    mobile: undefined,
    scrollable: true,
    ariaLabel: undefined,
  }
)

const { t } = useI18n()
const resolvedAriaLabel = computed(() => props.ariaLabel || t('preview.ariaLabel'))

const emit = defineEmits<{
  close: []
  closed: []
  copyPath: [path: string]
  grow: []
  shrink: []
}>()

const preferenceStore = usePreferenceStore()
const { fileInspectorStyle } = storeToRefs(preferenceStore)
const mediaMobile = useMediaQuery('(max-width: 767.98px)')
const isMobile = computed(() => (props.mobile !== undefined ? props.mobile : mediaMobile.value))

const slotRef = ref<HTMLElement | null>(null)
const internalMounted = ref(props.open)
const internalClosing = ref(false)
const swapping = ref(false)
const copiedPath = ref(false)
const retained = ref({
  title: props.title,
  subtitle: props.subtitle,
  filePath: props.filePath,
})

watch(
  () => [props.open, props.title, props.subtitle, props.filePath] as const,
  ([open, title, subtitle, filePath]) => {
    if (open) {
      retained.value = { title, subtitle, filePath }
    }
  },
  { immediate: true }
)

const displayTitle = computed(() =>
  internalClosing.value ? retained.value.title || props.title : props.title
)
const displaySubtitle = computed(() =>
  internalClosing.value ? retained.value.subtitle : props.subtitle
)
const displayFilePath = computed(() =>
  internalClosing.value ? retained.value.filePath : props.filePath
)

let swapTimer: ReturnType<typeof setTimeout> | undefined
let copyTimer: ReturnType<typeof setTimeout> | undefined

const prefersReducedMotion = () =>
  typeof window !== 'undefined' &&
  typeof window.matchMedia === 'function' &&
  window.matchMedia('(prefers-reduced-motion: reduce)').matches

const resolveRevealRoot = (): HTMLElement | null => {
  if (props.revealTarget) return props.revealTarget
  const el = slotRef.value
  if (!el) return null
  return el.closest<HTMLElement>('.detail-plate') ?? el.parentElement
}

const handleHidden = () => {
  if (!internalClosing.value) return
  internalClosing.value = false
  internalMounted.value = false
  emit('closed')
}

const workspaceReveal = useWorkspaceReveal(handleHidden)

const syncRevealRoot = () => {
  workspaceReveal.setRoot(resolveRevealRoot())
}

watch(
  [() => props.revealTarget, slotRef],
  () => {
    syncRevealRoot()
  },
  { flush: 'post', immediate: true }
)

watch(
  () => props.open,
  async (open, prev) => {
    if (open) {
      internalClosing.value = false
      internalMounted.value = true
      await nextTick()
      syncRevealRoot()
      workspaceReveal.reveal(true, isMobile.value || prefersReducedMotion())
    } else if (prev) {
      if (isMobile.value || prefersReducedMotion()) {
        workspaceReveal.reveal(false, true)
        internalClosing.value = false
        internalMounted.value = false
        emit('closed')
      } else {
        internalClosing.value = true
        syncRevealRoot()
        workspaceReveal.reveal(false, false)
      }
    }
  },
  { immediate: true }
)

watch(isMobile, (mobile) => {
  if (mobile && internalClosing.value) {
    workspaceReveal.reveal(false, true)
    internalClosing.value = false
    internalMounted.value = false
    emit('closed')
  } else if (!mobile && props.open) {
    void nextTick(() => {
      syncRevealRoot()
      workspaceReveal.reveal(true, true)
    })
  }
})

watch(
  () => props.contentKey,
  (nextKey, prevKey) => {
    if (!props.open || !prevKey || !nextKey || nextKey === prevKey) return
    if (prefersReducedMotion()) return
    swapping.value = false
    if (swapTimer !== undefined) clearTimeout(swapTimer)
    void nextTick(() => {
      swapping.value = true
      swapTimer = setTimeout(() => {
        swapping.value = false
        swapTimer = undefined
      }, 180)
    })
  }
)

if (props.historyKey) {
  useHistoryLayer(
    props.historyKey,
    computed(() => isMobile.value && props.open),
    () => emit('close')
  )
}

const mobileSheetStyle = computed(() => {
  if (!isMobile.value) return undefined
  return {
    top: `${viewportOffsetTop.value}px`,
    height: viewportHeight.value ? `${viewportHeight.value}px` : '100dvh',
  }
})

const handleCopyPath = async () => {
  if (!props.filePath) return
  try {
    await navigator.clipboard?.writeText(props.filePath)
  } catch {
    // Clipboard may be unavailable in restricted contexts; still emit so host can react.
  }
  copiedPath.value = true
  if (copyTimer !== undefined) clearTimeout(copyTimer)
  copyTimer = setTimeout(() => {
    copiedPath.value = false
    copyTimer = undefined
  }, 1500)
  emit('copyPath', props.filePath)
}

const onKeydown = (event: KeyboardEvent) => {
  if (event.key !== 'Escape' || event.defaultPrevented) return
  event.preventDefault()
  event.stopPropagation()
  emit('close')
}

onScopeDispose(() => {
  if (swapTimer !== undefined) clearTimeout(swapTimer)
  if (copyTimer !== undefined) clearTimeout(copyTimer)
})
</script>

<template>
  <!-- Mobile PWA (< 768px): Teleport to body to escape transformed tracks and backdrop-filter
       ancestors, binding reactive visualViewport height/offsetTop for accurate keyboard resize. -->
  <Teleport v-if="isMobile" to="body">
    <aside
      v-if="open"
      class="inspector-mobile-sheet text-ink"
      :style="mobileSheetStyle"
      :aria-label="resolvedAriaLabel"
      data-testid="file-inspector-sheet"
      data-inspector-surface="mobile"
      @keydown="onKeydown"
    >
      <header class="inspector-head">
        <div class="inspector-title-wrap" :class="{ 'is-swapping': swapping }">
          <h2 class="inspector-title" :title="title">{{ title }}</h2>
          <p v-if="subtitle" class="inspector-subtitle" :title="subtitle">{{ subtitle }}</p>
        </div>
        <div class="inspector-actions">
          <button
            type="button"
            class="inspector-close-btn inspector-close-btn--mobile"
            :title="t('preview.closePreview')"
            :aria-label="t('preview.closePreview')"
            @click="emit('close')"
          >
            <X class="h-5 w-5" aria-hidden="true" />
          </button>
        </div>
      </header>

      <div v-if="$slots.actions" class="inspector-mobile-toolbar">
        <slot name="actions" />
      </div>

      <div
        class="inspector-body"
        :class="[
          scrollable ? 'inspector-body--scroll' : 'inspector-body--contained',
          { 'is-swapping': swapping },
        ]"
      >
        <slot />
      </div>

      <footer v-if="filePath || $slots['footer-extra']" class="inspector-foot">
        <button
          v-if="filePath"
          type="button"
          class="inspector-foot-path"
          :title="t('preview.clickCopyPath', { path: filePath })"
          :aria-label="t('env.copyPathTitle', { path: filePath })"
          @click="handleCopyPath"
        >
          <Check v-if="copiedPath" class="inline-block h-3 w-3 shrink-0 text-ok-ink" />
          <span class="truncate">{{ copiedPath ? t('env.pathCopied') : filePath }}</span>
        </button>
        <div v-else class="flex-1" />
        <div class="inspector-foot-right">
          <slot name="footer-extra" />
        </div>
      </footer>
    </aside>
  </Teleport>

  <!-- Desktop: Zero-jitter single-plate slot driven purely by --workspace-reveal spring. -->
  <div
    v-else-if="internalMounted"
    ref="slotRef"
    class="inspector-slot"
    :class="[
      fileInspectorStyle === 'tapered' ? 'inspector-slot--tapered' : 'inspector-slot--inset',
      {
        'inspector-slot--overlay': isOverlay,
        'is-closing': internalClosing,
      },
    ]"
    :data-inspector-style="fileInspectorStyle"
    :data-inspector-variant="variant"
    data-testid="file-inspector-slot"
  >
    <!-- Visually-hidden accessible keyboard width control (zero visible resize grip bar). -->
    <div
      v-if="!isOverlay && !internalClosing"
      class="sr-only"
      role="separator"
      aria-orientation="vertical"
      :aria-label="t('preview.resizeWidthAria')"
      :aria-valuenow="Math.round(inspectorWidth)"
      :aria-valuemin="Math.round(minWidth)"
      :aria-valuemax="Math.round(maxWidth)"
      tabindex="0"
      @keydown.left.prevent="emit('grow')"
      @keydown.right.prevent="emit('shrink')"
    />

    <aside
      class="inspector-sheet text-ink"
      :class="[
        fileInspectorStyle === 'tapered' ? 'inspector-sheet--tapered' : 'inspector-sheet--inset',
        variant === 'env' ? 'inspector-sheet--env' : '',
        {
          'inspector-sheet--overlay': isOverlay,
          'is-swapping': swapping,
        },
      ]"
      :aria-label="resolvedAriaLabel"
      :aria-hidden="internalClosing || undefined"
      :inert="internalClosing || undefined"
      data-testid="file-inspector-sheet"
      data-inspector-surface="desktop"
      @keydown="onKeydown"
    >
      <header class="inspector-head">
        <div class="inspector-title-wrap">
          <h2 class="inspector-title" :title="displayTitle">{{ displayTitle }}</h2>
          <p v-if="displaySubtitle" class="inspector-subtitle" :title="displaySubtitle">
            {{ displaySubtitle }}
          </p>
        </div>
        <div class="inspector-actions">
          <slot name="actions" />
          <button
            type="button"
            class="inspector-close-btn"
            :title="t('preview.closePreview')"
            :aria-label="t('preview.closePreview')"
            @click="emit('close')"
          >
            <X class="h-4 w-4" aria-hidden="true" />
          </button>
        </div>
      </header>

      <div
        class="inspector-body"
        :class="scrollable ? 'inspector-body--scroll' : 'inspector-body--contained'"
      >
        <slot />
      </div>

      <footer v-if="displayFilePath || $slots['footer-extra']" class="inspector-foot">
        <button
          v-if="displayFilePath"
          type="button"
          class="inspector-foot-path"
          :title="t('preview.clickCopyPath', { path: displayFilePath })"
          :aria-label="t('env.copyPathTitle', { path: displayFilePath })"
          @click="handleCopyPath"
        >
          <Check v-if="copiedPath" class="inline-block h-3 w-3 shrink-0 text-ok-ink" />
          <span class="truncate">{{ copiedPath ? t('env.pathCopied') : displayFilePath }}</span>
        </button>
        <div v-else class="flex-1" />
        <div class="inspector-foot-right">
          <slot name="footer-extra" />
        </div>
      </footer>
    </aside>
  </div>
</template>

<style scoped src="./fileInspectorSheet.css"></style>
