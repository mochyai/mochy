<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { t } from '@/shared/i18n'
import { RotateCcw, SlidersHorizontal } from '@/shared/icons'
import {
  countActiveImageParams,
  formatImageParamsSummary,
  imageBackgroundLabel,
  maxImageOutputs,
  type ImageCapabilities,
  type ImageParams,
} from '@/shared/models/imageCapabilities'

const params = defineModel<ImageParams>({ required: true })
const open = defineModel<boolean>('open', { default: false })

const props = defineProps<{
  capabilities: ImageCapabilities
  modelName?: string
}>()

const root = ref<HTMLElement>()
const button = ref<HTMLButtonElement>()
const card = ref<HTMLElement>()

const groups = computed(() => {
  const caps = props.capabilities
  const max = maxImageOutputs(caps)
  const counts = max > 1 ? Array.from({ length: max }, (_, i) => i + 1) : []
  const options = [
    {
      key: 'aspect_ratio',
      label: t('session.image.paramAspect'),
      title: t('session.image.paramAspectTitle'),
      values: caps.aspect_ratios,
    },
    { key: 'resolution', label: t('session.image.paramResolution'), values: caps.resolutions },
    {
      key: 'n',
      label: t('session.image.paramCount'),
      title: t('session.image.paramCountTitle'),
      values: counts,
    },
    { key: 'quality', label: t('session.image.paramQuality'), values: caps.qualities },
    { key: 'background', label: t('session.image.paramBackground'), values: caps.backgrounds },
  ] as const
  return options.filter((group) => group.values?.length)
})

const activeCount = computed(() => countActiveImageParams(params.value))
const summaryText = computed(() => formatImageParamsSummary(params.value))
const compactSummary = computed(() => {
  if (activeCount.value === 0) return ''
  if (activeCount.value === 1) return summaryText.value
  return t('session.image.activeParamCount', { count: activeCount.value })
})
const spokenLabel = computed(() =>
  summaryText.value
    ? t('session.image.paramsTitleWithSummary', { summary: summaryText.value })
    : t('session.image.paramsTitleAuto')
)

function updateParam<K extends keyof ImageParams>(key: K, value: ImageParams[K] | undefined) {
  const next: ImageParams = { ...params.value }
  if (value === undefined) delete next[key]
  else next[key] = value
  params.value = next
}

function resetAll() {
  params.value = {}
  // The reset button disables itself now; keep focus in the card so Esc can return it.
  card.value?.querySelector<HTMLElement>('[role="radio"]')?.focus()
}

function toggle() {
  open.value = !open.value
}

const gutter = 14
function placeCard() {
  const el = card.value
  const at = root.value?.getBoundingClientRect()
  const from = button.value?.getBoundingClientRect()
  if (!el || !at || !from) return
  const width = el.getBoundingClientRect().width
  const centred = from.left + from.width / 2 - width / 2
  const left = Math.max(gutter, Math.min(centred, window.innerWidth - gutter - width))
  el.style.left = `${left - at.left}px`
}

watch(
  card,
  () => {
    void nextTick(placeCard)
  },
  { flush: 'post' }
)

let pressInside = false
function pressed(e: PointerEvent) {
  pressInside = !!root.value?.contains(e.target as Node)
}
function outside(e: MouseEvent) {
  const inside = pressInside
  pressInside = false
  if (!inside && !root.value?.contains(e.target as Node)) open.value = false
}
function escape(e: KeyboardEvent) {
  if (e.key !== 'Escape' || !open.value) return
  e.preventDefault()
  const inside = root.value?.contains(document.activeElement)
  open.value = false
  if (inside) button.value?.focus()
}

window.addEventListener('resize', placeCard)
document.addEventListener('click', outside)
document.addEventListener('keydown', escape)
document.addEventListener('pointerdown', pressed, true)
onBeforeUnmount(() => {
  window.removeEventListener('resize', placeCard)
  document.removeEventListener('click', outside)
  document.removeEventListener('keydown', escape)
  document.removeEventListener('pointerdown', pressed, true)
})
</script>

<template>
  <div ref="root" class="image-params-control">
    <button
      ref="button"
      type="button"
      data-testid="image-params"
      class="image-params-trigger"
      :class="{ 'is-active': activeCount > 0 }"
      :aria-expanded="open"
      aria-haspopup="true"
      :aria-label="spokenLabel"
      :title="spokenLabel"
      @click="toggle"
    >
      <SlidersHorizontal :size="14" class="shrink-0" />
      <span class="image-params-label-full truncate">{{
        summaryText || t('session.image.paramsLabel')
      }}</span>
      <span v-if="compactSummary" class="image-params-label-mid truncate">{{
        compactSummary
      }}</span>
      <span v-if="activeCount > 0" class="image-params-dot" aria-hidden="true" />
    </button>

    <Transition name="agent-popover">
      <div
        v-if="open"
        ref="card"
        class="image-params-popover workspace-popover"
        data-testid="image-params-popover"
        role="group"
        :aria-label="t('session.image.paramsLabel')"
      >
        <div class="image-params-head">
          <div class="min-w-0 flex-1">
            <strong class="block text-xs font-medium text-ink">{{
              t('session.image.paramsLabel')
            }}</strong>
            <span v-if="modelName" class="block truncate text-meta text-ink-3">{{
              modelName
            }}</span>
          </div>
          <button
            type="button"
            data-testid="image-params-reset"
            class="image-params-reset"
            :aria-label="t('session.image.resetAutoAria')"
            :title="t('session.image.resetAutoTitle')"
            :disabled="activeCount === 0"
            @click="resetAll"
          >
            <RotateCcw :size="14" />
          </button>
        </div>

        <div class="image-params-body">
          <section
            v-for="group in groups"
            :key="group.key"
            class="image-params-group"
            :aria-label="'title' in group ? group.title : group.label"
          >
            <span class="image-params-group-label">{{ group.label }}</span>
            <div class="image-params-options" role="radiogroup" :aria-label="group.label">
              <button
                type="button"
                role="radio"
                class="image-params-option"
                :aria-checked="group.key === 'n' ? params.n === undefined : !params[group.key]"
                @click="updateParam(group.key, undefined)"
              >
                {{ t('session.image.auto') }}
              </button>
              <button
                v-for="value in group.values"
                :key="value"
                type="button"
                role="radio"
                class="image-params-option"
                :aria-checked="params[group.key] === value"
                @click="updateParam(group.key, value)"
              >
                {{
                  group.key === 'background'
                    ? imageBackgroundLabel(String(value))
                    : group.key === 'n'
                      ? t('session.image.countLabel', { count: value })
                      : value
                }}
              </button>
            </div>
          </section>
        </div>
      </div>
    </Transition>
  </div>
</template>

<style scoped>
.image-params-control {
  position: relative;
  flex-shrink: 0;
}
.image-params-trigger {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
  height: 28px;
  max-width: 168px;
  padding: 0 8px;
  border-radius: 999px;
  font-size: var(--text-xs);
  line-height: var(--text-xs--line-height);
  font-weight: 500;
  color: var(--ink-2);
  background: var(--fill-1);
  cursor: pointer;
  white-space: nowrap;
  transition:
    color var(--motion-fade-duration) var(--motion-fade),
    background-color var(--motion-fade-duration) var(--motion-fade);
}
.image-params-trigger:hover,
.image-params-trigger[aria-expanded='true'] {
  color: var(--ink);
  background: var(--fill-2);
}
.image-params-trigger.is-active {
  color: var(--accent-ink);
  background: var(--accent-fill-1);
}
.image-params-trigger.is-active:hover,
.image-params-trigger.is-active[aria-expanded='true'] {
  background: var(--accent-fill-2);
}
.image-params-trigger:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: 1px;
}
.image-params-label-mid,
.image-params-dot {
  display: none;
}

/* Container queries anchored on .chat-window-core (never .chat-input-integrated). */
@container chat-window (max-width: 607px) {
  .image-params-label-full {
    display: none;
  }
  .image-params-label-mid {
    display: inline;
  }
  .image-params-trigger {
    max-width: 96px;
    padding: 0 8px;
  }
}

@container chat-window (max-width: 359px) {
  .image-params-label-full,
  .image-params-label-mid {
    display: none;
  }
  .image-params-trigger {
    width: 28px;
    height: 28px;
    padding: 0;
  }
  .image-params-dot {
    position: absolute;
    top: 4px;
    right: 4px;
    display: block;
    width: 6px;
    height: 6px;
    border-radius: 999px;
    background: var(--accent-color);
  }
}

.image-params-popover {
  position: absolute;
  bottom: 100%;
  left: 0;
  z-index: 120;
  width: 280px;
  max-width: calc(100vw - 28px);
  margin-bottom: 12px;
  padding: 12px;
  border-radius: var(--radius-lg);
}
.image-params-head {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 12px;
}
.image-params-reset {
  display: grid;
  place-items: center;
  width: 28px;
  height: 28px;
  border-radius: 999px;
  color: var(--ink-2);
  cursor: pointer;
  transition:
    color var(--motion-fade-duration) var(--motion-fade),
    background-color var(--motion-fade-duration) var(--motion-fade),
    opacity var(--motion-fade-duration) var(--motion-fade);
}
.image-params-reset:hover:not(:disabled) {
  background: var(--fill-1);
  color: var(--ink);
}
.image-params-reset:disabled {
  opacity: 0.35;
  cursor: default;
}
.image-params-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
  max-height: 50dvh;
  overflow-y: auto;
}
.image-params-group {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.image-params-group-label {
  font-size: var(--text-meta);
  line-height: var(--text-meta--line-height);
  color: var(--ink-3);
}
.image-params-options {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}
.image-params-option {
  padding: 4px 8px;
  border-radius: var(--radius-md);
  font-size: var(--text-xs);
  line-height: var(--text-xs--line-height);
  color: var(--ink-soft);
  background: var(--fill-1);
  cursor: pointer;
  transition:
    color var(--motion-fade-duration) var(--motion-fade),
    background-color var(--motion-fade-duration) var(--motion-fade);
}
.image-params-option:hover {
  background: var(--fill-2);
  color: var(--ink);
}
.image-params-option[aria-checked='true'] {
  color: var(--accent-ink);
  background: var(--accent-fill-1);
  font-weight: 500;
}
.image-params-option[aria-checked='true']:hover {
  background: var(--accent-fill-2);
}
.image-params-option:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: 1px;
}
@media (prefers-reduced-motion: reduce) {
  .image-params-trigger,
  .image-params-reset,
  .image-params-option {
    transition: none;
  }
}
</style>
