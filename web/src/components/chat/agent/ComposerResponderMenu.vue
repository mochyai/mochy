<script setup lang="ts">
// Popover menu for ComposerResponder: Chat splits conversation and image models via a
// concave glass tab pill; Agent separates saved presets from a pinned bottom model drill-in.
import { computed, nextTick, onMounted, ref, useId } from 'vue'
import { t } from '@/shared/i18n'
import {
  ArrowLeft,
  Bookmark,
  Check,
  ChevronRight,
  Image,
  MessageSquare,
  RotateCcw,
  Settings,
} from '@/shared/icons'
import {
  outputsImage,
  supportsAgentTools,
  type ModelCapabilityLike,
} from '@/shared/models/imageCapabilities'
import ModelAvatar from '../ModelAvatar.vue'
import { TEMPORARY_ID } from '@/features/agent/composables/useAgentSession'
import type { WorkMode } from '@/features/agent/sessionTypes'

const props = defineProps<{
  model: string
  activeId: string
  currentName: string
  mode: WorkMode
  modified: boolean
  models: ({ id: string; name: string } & ModelCapabilityLike)[]
  instances: { id: string; name: string; status: string; model: string }[]
  emptyLabel: string
  settingsLabel: string
}>()
const emit = defineEmits<{
  select: [id: string]
  'choose-model': [id: string]
  save: []
  reset: []
  'open-settings': []
}>()

const panelId = useId()
const chosen = computed(() => props.models.find((m) => m.id === props.model))
const chatModels = computed(() => props.models.filter((m) => !outputsImage(m)))
const imageModels = computed(() => props.models.filter((m) => outputsImage(m)))
const agentModels = computed(() => props.models.filter((m) => supportsAgentTools(m)))
const isChatTabbed = computed(
  () => props.mode === 'chat' && chatModels.value.length > 0 && imageModels.value.length > 0
)
const hasSavedAgents = computed(() => props.instances.length > 1)

// Subpage belongs solely to the mounted menu instance; closing leaves it untouched during
// the popover fade-out, and reopening mounts fresh from the current mode and selection.
const subpage = ref<0 | 1>(
  props.mode === 'chat' && chosen.value && outputsImage(chosen.value) ? 1 : 0
)
const slideDir = ref<'left' | 'right' | null>(null)
const slideClass = computed(() => (slideDir.value ? `slide-in-from-${slideDir.value}` : undefined))

const isAgentInstancesPage = computed(
  () => props.mode === 'agent' && hasSavedAgents.value && subpage.value === 0
)
const isAgentModelsDrillIn = computed(
  () => props.mode === 'agent' && hasSavedAgents.value && subpage.value === 1
)
const isTempAgentOnly = computed(() => props.mode === 'agent' && !hasSavedAgents.value)
const listedModels = computed(() => {
  if (props.mode === 'agent') return agentModels.value
  if (!isChatTabbed.value) return props.models
  return subpage.value === 1 ? imageModels.value : chatModels.value
})
const modelListLabel = computed(() =>
  isChatTabbed.value
    ? subpage.value === 1
      ? t('chatUi.responder.imageModels')
      : t('chatUi.responder.chatModels')
    : t('chatUi.responder.models')
)
const modelPageKey = computed(() => {
  if (isChatTabbed.value) return `chat-${subpage.value}`
  if (props.mode === 'chat') return 'chat-all'
  return isAgentModelsDrillIn.value ? 'agent-models' : 'agent-temp'
})

const segTrack = ref<HTMLElement>()
const tabButtons: Partial<Record<0 | 1, HTMLButtonElement | null>> = {}
const panelViewport = ref<HTMLElement>()
const modelEntryBtn = ref<HTMLButtonElement>()
const modelBackBtn = ref<HTMLButtonElement>()
const chatTabs = computed(() => [
  {
    page: 0 as const,
    testId: 'chat-tab-text',
    label: t('chatUi.responder.tabChat'),
    icon: MessageSquare,
    count: chatModels.value.length,
  },
  {
    page: 1 as const,
    testId: 'chat-tab-image',
    label: t('chatUi.responder.tabImage'),
    icon: Image,
    count: imageModels.value.length,
  },
])

// Hold the tallest panel height observed during this open session so switching from a tall
// text list to a shorter image list keeps the top pill stationary above the bottom-anchored edge.
const chatViewportMinHeight = ref(0)
function recordPanelHeight() {
  const height = panelViewport.value?.offsetHeight ?? 0
  if (height > chatViewportMinHeight.value) chatViewportMinHeight.value = height
}
onMounted(() => {
  if (isChatTabbed.value) recordPanelHeight()
})

function switchChatTab(next: 0 | 1) {
  if (next === subpage.value) return
  recordPanelHeight()
  slideDir.value = next > subpage.value ? 'right' : 'left'
  subpage.value = next
  void nextTick(recordPanelHeight)
}
function onTabKeydown(event: KeyboardEvent) {
  const map: Record<string, 0 | 1> = {
    ArrowRight: subpage.value === 0 ? 1 : 0,
    ArrowLeft: subpage.value === 1 ? 0 : 1,
    Home: 0,
    End: 1,
  }
  const next = map[event.key]
  if (next === undefined) return
  event.preventDefault()
  if (next !== subpage.value) switchChatTab(next)
  void nextTick(() => tabButtons[next]?.focus())
}

// Same-direction thumb drag on the top glass pill (drag right -> image, drag left -> text).
// Pointer capture runs on each tab button itself so short taps still click that button, while
// drags that leave the button still release cleanly on pointerup or lostpointercapture.
let tabPointerStart: number | null = null
let tabSlideDistance = 118
let tabDragged = false
const tabDragOffset = ref(0)
const segThumbStyle = computed(() => {
  if (tabDragOffset.value === 0) return undefined
  const base = subpage.value === 1 ? 'translateX(100%) ' : ''
  return { transform: `${base}translateX(${tabDragOffset.value}px)` }
})
function startTabDrag(event: PointerEvent) {
  if (event.button !== 0) return
  tabPointerStart = event.clientX
  tabDragged = false
  const inner = (segTrack.value?.clientWidth ?? 0) - 4
  tabSlideDistance = inner > 0 ? inner / 2 : 118
  ;(event.currentTarget as HTMLElement).setPointerCapture?.(event.pointerId)
}
function moveTabDrag(event: PointerEvent) {
  if (tabPointerStart === null) return
  const delta = event.clientX - tabPointerStart
  if (Math.abs(delta) > 5) tabDragged = true
  tabDragOffset.value =
    subpage.value === 0
      ? Math.max(0, Math.min(tabSlideDistance, delta))
      : Math.max(-tabSlideDistance, Math.min(0, delta))
}
function endTabDrag() {
  if (tabPointerStart === null) return
  const offset = tabDragOffset.value
  tabPointerStart = null
  tabDragOffset.value = 0
  if (Math.abs(offset) > Math.min(20, tabSlideDistance * 0.25)) {
    switchChatTab(subpage.value === 0 ? 1 : 0)
  }
}
function cancelTabDrag() {
  tabPointerStart = null
  tabDragOffset.value = 0
  tabDragged = false
}
function clickChatTab(target: 0 | 1, event: MouseEvent) {
  if (event.detail === 0 || !tabDragged) switchChatTab(target)
  tabDragged = false
}

function openAgentModels() {
  slideDir.value = 'right'
  subpage.value = 1
  void nextTick(() => modelBackBtn.value?.focus())
}
function back(): boolean {
  if (!isAgentModelsDrillIn.value) return false
  slideDir.value = 'left'
  subpage.value = 0
  void nextTick(() => modelEntryBtn.value?.focus())
  return true
}

const showAgentActions = computed(
  () => props.mode === 'agent' && (!hasSavedAgents.value || subpage.value === 0)
)
const saveLabel = computed(() =>
  props.activeId === TEMPORARY_ID
    ? t('chatUi.responder.saveNamedAgent')
    : props.modified
      ? t('chatUi.responder.saveChanges')
      : t('chatUi.responder.saveAsNewAgent')
)
const resetLabel = computed(() =>
  props.activeId === TEMPORARY_ID
    ? t('chatUi.responder.resetDefault')
    : t('chatUi.responder.resetSaved')
)
defineExpose({ back })
</script>
<template>
  <!-- Agent mode carries the Agent menu's content too, so it takes that menu's height cap. -->
  <div class="flex flex-col" :class="mode === 'agent' ? 'max-h-[65dvh]' : 'max-h-[48vh]'">
    <div v-if="isChatTabbed" class="shrink-0 px-2 pt-2 pb-1">
      <div
        ref="segTrack"
        class="glass-seg-track"
        :class="{ 'is-dragging': tabDragOffset !== 0 }"
        role="tablist"
        :aria-label="t('chatUi.responder.modelCategoryAria')"
        @keydown="onTabKeydown"
      >
        <div
          class="glass-seg-thumb glass-thumb"
          :class="{ 'is-right': subpage === 1 }"
          :style="segThumbStyle"
          aria-hidden="true"
        />
        <button
          v-for="tab in chatTabs"
          :id="`${panelId}-tab-${tab.page}`"
          :key="tab.page"
          :ref="(el) => (tabButtons[tab.page] = el as HTMLButtonElement | null)"
          type="button"
          role="tab"
          :data-testid="tab.testId"
          class="glass-seg-btn"
          :aria-selected="subpage === tab.page"
          :aria-controls="subpage === tab.page ? `${panelId}-panel` : undefined"
          :tabindex="subpage === tab.page ? 0 : -1"
          @click="clickChatTab(tab.page, $event)"
          @pointerdown="startTabDrag"
          @pointermove="moveTabDrag"
          @pointerup="endTabDrag"
          @lostpointercapture="endTabDrag"
          @pointercancel="cancelTabDrag"
        >
          <component :is="tab.icon" :size="12" class="shrink-0" />
          <span>{{ tab.label }}</span>
          <span class="glass-seg-count tabular-nums">{{ tab.count }}</span>
        </button>
      </div>
    </div>

    <template v-else-if="isTempAgentOnly">
      <div class="menu-section shrink-0 flex items-center justify-between gap-2">
        <span>{{ t('chatUi.responder.useModel') }}</span>
        <span class="text-label-sm font-normal text-ink-3 shrink-0">{{
          t('chatUi.responder.tempAgentUse')
        }}</span>
      </div>
      <p data-testid="agent-empty-hint" class="menu-hint shrink-0">
        {{ t('chatUi.responder.noSavedAgents') }}
      </p>
    </template>

    <div
      ref="panelViewport"
      class="flex flex-col min-h-0 flex-1 overflow-hidden"
      :style="
        isChatTabbed && chatViewportMinHeight
          ? { minHeight: `${chatViewportMinHeight}px` }
          : undefined
      "
    >
      <div
        v-if="isAgentInstancesPage"
        key="agent-instances"
        class="flex flex-col min-h-0 flex-1"
        :class="slideClass"
      >
        <div class="menu-section shrink-0">Agent</div>
        <div class="min-h-0 flex-1 overflow-y-auto p-1 space-y-0.5">
          <div role="listbox" :aria-label="t('chatUi.responder.agentListAria')" class="space-y-0.5">
            <button
              v-for="instance in instances"
              :key="instance.id"
              type="button"
              class="w-full px-3 py-1.5 text-left rounded-lg transition-all duration-200 group cursor-pointer"
              :class="
                instance.id === activeId
                  ? 'bg-accent-fill-1 hover:bg-accent-fill-2'
                  : 'hover:bg-fill-1'
              "
              role="option"
              :aria-selected="instance.id === activeId"
              :data-instance="instance.id"
              @click="emit('select', instance.id)"
            >
              <div class="flex items-center gap-2.5">
                <ModelAvatar
                  :avatars="[{ type: 'agent', id: instance.id, modelId: instance.model }]"
                  size="message"
                  class="shrink-0 group-hover:scale-105 transition-transform duration-300"
                />
                <div class="flex-1 min-w-0">
                  <div class="flex items-center justify-between">
                    <span
                      class="text-xs font-medium truncate"
                      :class="instance.id === activeId ? 'text-accent-ink' : 'text-ink'"
                      >{{ instance.name }}</span
                    >
                    <Check v-if="instance.id === activeId" class="w-3 h-3 text-accent-ink" />
                  </div>
                  <div class="text-label-sm text-ink-3 truncate">{{ instance.status }}</div>
                </div>
              </div>
            </button>
          </div>
        </div>
        <div class="shrink-0 mx-1 border-t border-edge py-1">
          <button
            ref="modelEntryBtn"
            type="button"
            data-testid="agent-model-entry"
            class="w-full px-3 py-1.5 text-left rounded-lg hover:bg-fill-1 active:bg-fill-2 transition-colors group flex items-center gap-2 cursor-pointer"
            @click="openAgentModels"
          >
            <span class="shrink-0 text-meta font-medium text-ink-2">{{
              t('chatUi.responder.useModel')
            }}</span>
            <span class="ml-auto min-w-0 flex items-center gap-1.5">
              <template v-if="chosen">
                <ModelAvatar
                  :avatars="[{ type: 'model', id: model }]"
                  size="message"
                  class="shrink-0"
                />
                <span class="text-xs font-medium text-ink truncate">{{ chosen.name }}</span>
              </template>
              <span v-else class="text-xs text-ink-3 truncate">{{ emptyLabel }}</span>
            </span>
            <ChevronRight
              :size="14"
              class="text-ink-3 group-hover:text-ink-2 group-hover:translate-x-0.5 transition-all shrink-0"
            />
          </button>
        </div>
      </div>

      <div
        v-else
        :id="isChatTabbed ? `${panelId}-panel` : undefined"
        :key="modelPageKey"
        :role="isChatTabbed ? 'tabpanel' : undefined"
        :aria-labelledby="isChatTabbed ? `${panelId}-tab-${subpage}` : undefined"
        class="flex flex-col min-h-0 flex-1"
        :class="slideClass"
      >
        <div
          v-if="isAgentModelsDrillIn"
          class="menu-section shrink-0 flex items-center justify-between gap-2"
        >
          <button
            ref="modelBackBtn"
            type="button"
            data-testid="agent-model-back"
            class="flip-back min-w-0"
            @click="back"
          >
            <ArrowLeft :size="13" class="shrink-0" />
            <span class="truncate">{{ currentName }}</span>
          </button>
          <span class="text-label-sm font-normal text-ink-3 shrink-0">{{
            t('chatUi.responder.useModel')
          }}</span>
        </div>
        <div class="min-h-0 flex-1 overflow-y-auto p-1 space-y-0.5">
          <div role="listbox" :aria-label="modelListLabel" class="space-y-0.5">
            <button
              v-for="item in listedModels"
              :key="item.id"
              type="button"
              class="w-full px-3 py-1.5 text-left rounded-lg transition-all duration-200 group cursor-pointer"
              :class="
                item.id === model ? 'bg-accent-fill-1 hover:bg-accent-fill-2' : 'hover:bg-fill-1'
              "
              role="option"
              :aria-selected="item.id === model"
              :data-model="item.id"
              @click="emit('choose-model', item.id)"
            >
              <div class="flex items-center gap-2.5">
                <ModelAvatar
                  :avatars="[{ type: 'model', id: item.id }]"
                  size="message"
                  class="shrink-0 group-hover:scale-105 transition-transform duration-300"
                />
                <span
                  class="text-xs font-medium truncate flex-1"
                  :class="item.id === model ? 'text-accent-ink' : 'text-ink'"
                  >{{ item.name }}</span
                >
                <Check v-if="item.id === model" class="w-3 h-3 text-accent-ink shrink-0" />
              </div>
            </button>
          </div>
        </div>
      </div>
    </div>

    <div class="shrink-0 mx-2 border-t border-edge py-1.5">
      <template v-if="showAgentActions">
        <button
          type="button"
          data-testid="save-agent-menu"
          class="footer-action w-full px-3 py-1.5 rounded-lg hover:bg-fill-1 text-xs font-medium flex items-center justify-center gap-2 transition-colors duration-200 cursor-pointer"
          @click="emit('save')"
        >
          <Bookmark class="w-3.5 h-3.5 shrink-0" />{{ saveLabel }}
        </button>
        <button
          v-if="modified || activeId === TEMPORARY_ID"
          type="button"
          data-testid="reset-agent-menu"
          class="footer-action w-full px-3 py-1.5 rounded-lg hover:bg-fill-1 text-xs font-medium flex items-center justify-center gap-2 transition-colors duration-200 text-ink-2 cursor-pointer"
          @click="emit('reset')"
        >
          <RotateCcw class="w-3.5 h-3.5 shrink-0" />{{ resetLabel }}
        </button>
      </template>
      <button
        type="button"
        data-testid="settings-entry"
        class="footer-action w-full px-3 py-1.5 rounded-lg hover:bg-fill-1 text-xs font-medium flex items-center justify-center gap-2 transition-colors duration-200 cursor-pointer"
        @click="emit('open-settings')"
      >
        <Settings class="w-3.5 h-3.5 shrink-0" /><span class="truncate">{{ settingsLabel }}</span>
      </button>
    </div>
  </div>
</template>
<style scoped>
/* Concave glass segmented pill matching the composer responder track material; the thumb
   takes its surface, rim and fallbacks from .glass-thumb. */
.glass-seg-track {
  position: relative;
  display: grid;
  grid-template-columns: 1fr 1fr;
  padding: 2px;
  border-radius: 999px;
  background: var(--track);
  box-shadow: var(--elev-well);
  touch-action: pan-y;
  user-select: none;
}
.glass-seg-thumb {
  position: absolute;
  top: 2px;
  bottom: 2px;
  left: 2px;
  width: calc(50% - 2px);
  border-radius: 999px;
  transition: transform var(--motion-layout-duration) var(--motion-layout);
  pointer-events: none;
}
.glass-seg-track.is-dragging .glass-seg-thumb {
  transition: none;
}
.glass-seg-thumb.is-right {
  transform: translateX(100%);
}
.glass-seg-btn {
  position: relative;
  z-index: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
  height: 26px;
  border-radius: 999px;
  font-size: var(--text-xs);
  line-height: var(--text-xs--line-height);
  font-weight: 500;
  color: var(--ink-3);
  cursor: pointer;
  touch-action: pan-y;
  user-select: none;
  transition: color var(--motion-fade-duration) var(--motion-fade);
}
.glass-seg-btn:hover {
  color: var(--ink-2);
}
.glass-seg-btn[aria-selected='true'] {
  color: var(--ink);
}
.glass-seg-count {
  font-size: var(--text-label-sm);
  line-height: var(--text-label-sm--line-height);
  font-weight: 400;
  color: var(--ink-3);
}
.glass-seg-btn[aria-selected='true'] .glass-seg-count {
  color: var(--ink-2);
}
.menu-section {
  padding: 8px 10px 4px 12px;
  font-size: var(--text-meta);
  font-weight: 500;
  color: var(--ink-2);
  line-height: var(--text-meta--line-height);
}
.menu-hint {
  padding: 4px 12px;
  font-size: var(--text-label-sm);
  line-height: 1.25rem;
  color: var(--ink-3);
}
.flip-back {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 6px;
  margin: -2px -6px;
  border-radius: var(--radius-sm);
  font-size: var(--text-meta);
  line-height: var(--text-meta--line-height);
  font-weight: 500;
  color: var(--ink-2);
  cursor: pointer;
  transition:
    background-color var(--motion-fade-duration) var(--motion-fade),
    color var(--motion-fade-duration) var(--motion-fade);
}
.flip-back:hover {
  background: var(--fill-1);
  color: var(--ink);
}
/* Several actions read as a list: left-align them on the row avatar column. */
.footer-action:not(:only-child) {
  justify-content: flex-start;
  padding-inline: 8px;
}
.slide-in-from-right {
  --slide-from: 24px;
  animation: responder-slide-in var(--motion-layout-duration) var(--motion-layout) both;
}
.slide-in-from-left {
  --slide-from: -24px;
  animation: responder-slide-in var(--motion-layout-duration) var(--motion-layout) both;
}
@keyframes responder-slide-in {
  from {
    opacity: 0;
    transform: translateX(var(--slide-from));
  }
  to {
    opacity: 1;
    transform: translateX(0);
  }
}
button:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: 2px;
}
@media (prefers-reduced-motion: reduce) {
  .glass-seg-thumb,
  .glass-seg-btn,
  .flip-back {
    transition: none;
  }
  .slide-in-from-right,
  .slide-in-from-left {
    animation: none;
  }
}
</style>
