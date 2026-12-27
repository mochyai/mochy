<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from '@/shared/i18n'
import { MessageSquare, Cloud, Server, Settings } from '@/shared/icons'

const props = withDefaults(
  defineProps<{
    activeView: 'conversations' | 'cloud-space' | 'containers'
    settingsActive?: boolean
    orientation?: 'vertical' | 'horizontal'
    showCloudSpace?: boolean
    showContainers?: boolean
  }>(),
  { orientation: 'vertical', showCloudSpace: true, showContainers: true }
)

const emit = defineEmits<{
  (e: 'navigate', view: 'conversations' | 'cloud-space' | 'containers'): void
  (e: 'settings'): void
}>()

const { t } = useI18n()

const allItems = computed(() => [
  { view: 'conversations' as const, icon: MessageSquare, label: t('nav.messages') },
  { view: 'cloud-space' as const, icon: Cloud, label: t('nav.fileSpace') },
  { view: 'containers' as const, icon: Server, label: t('nav.environments') },
])

const items = computed(() =>
  allItems.value.filter((item) => {
    if (item.view === 'cloud-space') return props.showCloudSpace
    if (item.view === 'containers') return props.showContainers
    return true
  })
)

const activeIndex = computed(() => {
  const index = items.value.findIndex((i) => i.view === props.activeView)
  return index >= 0 ? index : 0
})
// Item offset = h-10(40px) + gap-1(4px) = 44px
const itemOffset = 44

// Mobile bottom tab bar: visible section switches + settings in one row.
const tabs = computed(() => [
  ...items.value,
  { view: 'settings' as const, icon: Settings, label: t('nav.settings') },
])
const isTabActive = (view: string) =>
  view === 'settings' ? !!props.settingsActive : !props.settingsActive && props.activeView === view
</script>

<template>
  <!-- Mobile: a floating glass capsule, 56px: 4px around 48px tabs, each a capsule of its own
       (28 - 4 = 24, concentric). The current tab sits on the neutral fill-2 a selected
       navigation row uses; its icon and label take the accent ink. The label's line box is
       12px, about its glyphs' height: at the meta size's 16px the empty band under the glyphs
       lifted the 20 + 4 + 16 group, and a filled current icon nearly met the capsule's top. -->
  <nav
    v-if="orientation === 'horizontal'"
    class="mobile-bottom-nav workspace-popover relative flex items-stretch gap-1 rounded-full p-1"
  >
    <button
      v-for="tab in tabs"
      :key="tab.view"
      type="button"
      class="relative z-[1] flex min-h-12 min-w-0 flex-1 flex-col items-center justify-center gap-1 rounded-full py-1 transition-colors duration-200"
      :class="
        isTabActive(tab.view)
          ? 'bg-(--selected-surface) text-accent-ink'
          : 'text-ink-2 active:bg-fill-1'
      "
      :aria-current="isTabActive(tab.view) ? 'page' : undefined"
      @click="tab.view === 'settings' ? emit('settings') : emit('navigate', tab.view)"
    >
      <component
        :is="tab.icon"
        :filled="isTabActive(tab.view)"
        class="h-5 w-5"
        aria-hidden="true"
      />
      <span class="text-meta leading-3" :class="{ 'font-medium': isTabActive(tab.view) }">{{
        tab.label
      }}</span>
    </button>
  </nav>

  <!-- Desktop: vertical icon rail. The current section sits on the same neutral fill-2 as the
       phone's current tab and the selected rows beside the rail; the theme colour stays in
       its icon (accent ink, filled). -->
  <nav v-else class="flex flex-col items-center pt-3.5 pb-1 gap-1 h-full relative">
    <!-- Sliding highlight background -->
    <div
      data-testid="nav-slide"
      aria-hidden="true"
      class="absolute left-0 w-10 h-10 rounded-xl bg-(--selected-surface) nav-slide"
      :class="{ 'is-away': settingsActive }"
      :style="{ top: '14px', transform: `translateY(${activeIndex * itemOffset}px)` }"
    />

    <button
      v-for="item in items"
      :key="item.view"
      type="button"
      class="relative z-[1] w-10 h-10 flex items-center justify-center rounded-xl transition-colors duration-200"
      :class="[
        !settingsActive && activeView === item.view
          ? 'text-accent-ink'
          : 'text-ink-2 hover:text-ink hover:bg-fill-1',
      ]"
      :title="item.label"
      :aria-label="item.label"
      :aria-current="!settingsActive && activeView === item.view ? 'page' : undefined"
      @click="emit('navigate', item.view)"
    >
      <component
        :is="item.icon"
        :filled="isTabActive(item.view)"
        class="w-5 h-5"
        aria-hidden="true"
      />
    </button>

    <!-- Settings at bottom -->
    <button
      type="button"
      class="mt-auto w-10 h-10 flex items-center justify-center rounded-xl transition-colors duration-200"
      :class="
        settingsActive
          ? 'text-accent-ink bg-(--selected-surface)'
          : 'text-ink-2 hover:text-ink hover:bg-fill-1'
      "
      :title="t('nav.settings')"
      :aria-label="t('nav.settings')"
      :aria-current="settingsActive ? 'page' : undefined"
      @click="emit('settings')"
    >
      <Settings :filled="settingsActive" class="w-5 h-5" aria-hidden="true" />
    </button>
  </nav>
</template>

<style scoped>
/* Slides between sections; fades out as the settings button takes the selection (its
   200ms colour fade) and back in on leaving it. */
.nav-slide {
  transition:
    transform var(--motion-pop-duration) var(--motion-pop),
    opacity 200ms var(--motion-fade);
}
.nav-slide.is-away {
  opacity: 0;
}
@media (prefers-reduced-motion: reduce) {
  .mobile-bottom-nav > button,
  .nav-slide {
    transition: none;
  }
}
</style>
