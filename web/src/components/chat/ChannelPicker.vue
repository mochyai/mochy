<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref } from 'vue'
import { t } from '@/shared/i18n'
import { ChevronDown } from '@/shared/icons'
import { routeHopReasonLabel, type RouteHop } from '@/features/provider/types'

// "指定渠道": the reply's channels in order, to go to one of them. The one in use
// can't be picked, nor one that can't be reached now; one that just failed can,
// marked so. Its list floats over the page (the line it sits in clips).
// current: the channel in use, by name; currentId: its provider id, which
// decides when known (names are not unique).
const props = defineProps<{
  load: () => Promise<RouteHop[]>
  current?: string
  currentId?: string
  failed: string[]
}>()
const emit = defineEmits<{ pick: [providerId: string] }>()

const open = ref(false)
const hops = ref<RouteHop[] | null>(null)
const button = ref<HTMLButtonElement>()
const list = ref<HTMLElement>()
const at = ref({ left: 0, top: 0, up: true })

const WIDTH = 224
const GUTTER = 8
const place = () => {
  const rect = button.value?.getBoundingClientRect()
  if (!rect) return
  const height = list.value?.offsetHeight ?? 0
  const up = rect.top - height - GUTTER > 0
  at.value = {
    left: Math.max(GUTTER, Math.min(rect.left, window.innerWidth - GUTTER - WIDTH)),
    top: up ? rect.top - 6 : rect.bottom + 6,
    up,
  }
}
const toggle = async () => {
  if (open.value) return close()
  open.value = true
  hops.value = null
  place()
  hops.value = await props.load().catch(() => [])
  await nextTick()
  place()
}
const close = () => (open.value = false)
const isCurrent = (h: RouteHop) =>
  props.currentId ? h.providerId === props.currentId : h.providerName === props.current
const isFailed = (h: RouteHop) =>
  !isCurrent(h) && h.available && props.failed.includes(h.providerName)
const note = (h: RouteHop) => {
  if (isCurrent(h)) return t('chatUi.channelPicker.current')
  if (!h.available)
    return h.reason ? routeHopReasonLabel[h.reason] : t('chatUi.channelPicker.unavailable')
  return props.failed.includes(h.providerName) ? t('chatUi.channelPicker.justFailed') : ''
}
const pickable = (h: RouteHop) => h.available && !isCurrent(h)
const pick = (h: RouteHop) => {
  close()
  emit('pick', h.providerId)
}

// A click closes it only if its press was outside too; Escape, scrolling and
// resizing close it.
let pressInside = false
const inside = (e: Event) =>
  !!button.value?.contains(e.target as Node) || !!list.value?.contains(e.target as Node)
const pressed = (e: PointerEvent) => (pressInside = inside(e))
const outside = (e: MouseEvent) => {
  const was = pressInside
  pressInside = false
  if (!was && !inside(e)) close()
}
const escape = (e: KeyboardEvent) => {
  if (e.key !== 'Escape' || !open.value) return
  // Consumed: closing this is not the first press of the double-Esc stop.
  e.preventDefault()
  close()
  button.value?.focus()
}
const away = (e: Event) => !list.value?.contains(e.target as Node) && close()
document.addEventListener('pointerdown', pressed, true)
document.addEventListener('click', outside)
document.addEventListener('keydown', escape)
window.addEventListener('scroll', away, true)
window.addEventListener('resize', close)
// Its owner closes it once it stops offering the list.
defineExpose({ close })
onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', pressed, true)
  document.removeEventListener('click', outside)
  document.removeEventListener('keydown', escape)
  window.removeEventListener('scroll', away, true)
  window.removeEventListener('resize', close)
})
</script>

<template>
  <button
    ref="button"
    type="button"
    class="inline-flex h-6 items-center gap-0.5 rounded-full px-2 text-xs text-ink-3 transition-colors hover:bg-fill-1 hover:text-ink"
    aria-haspopup="listbox"
    :aria-expanded="open"
    @click="toggle"
  >
    {{ t('chatUi.channelPicker.trigger') }}
    <ChevronDown class="w-3 h-3" />
  </button>
  <Teleport to="body">
    <Transition name="agent-popover">
      <div
        v-if="open"
        ref="list"
        class="workspace-popover fixed z-[120] rounded-xl p-1"
        :class="at.up ? '-translate-y-full' : ''"
        :style="{ left: `${at.left}px`, top: `${at.top}px`, width: `${WIDTH}px` }"
      >
        <p v-if="!hops" class="px-3 py-2 text-meta text-ink-2">
          {{ t('chatUi.channelPicker.loading') }}
        </p>
        <p v-else-if="!hops.length" class="px-3 py-2 text-meta text-ink-2">
          {{ t('chatUi.channelPicker.empty') }}
        </p>
        <div
          v-else
          role="listbox"
          :aria-label="t('chatUi.channelPicker.listAria')"
          class="space-y-0.5"
        >
          <button
            v-for="h in hops"
            :key="h.providerId"
            type="button"
            role="option"
            :aria-selected="isCurrent(h)"
            :disabled="!pickable(h)"
            class="flex w-full items-center justify-between gap-2 rounded-lg px-3 py-1.5 text-left text-xs transition-colors enabled:hover:bg-fill-1 disabled:cursor-default"
            @click="pick(h)"
          >
            <span
              class="min-w-0 truncate font-medium"
              :class="pickable(h) ? 'text-ink' : 'text-ink-2'"
              >{{ h.providerName }}</span
            >
            <span
              v-if="note(h)"
              class="shrink-0 text-label-sm"
              :class="isFailed(h) ? 'text-danger-ink' : 'text-ink-2'"
              >{{ note(h) }}</span
            >
          </button>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>
