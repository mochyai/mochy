<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref, useId, watch } from 'vue'
import {
  ChevronLeft,
  Loader2,
  MessageSquare,
  Moon,
  MoreVertical,
  Pencil,
  Play,
  Plus,
  SlidersHorizontal,
  SquareTerminal,
  Trash2,
} from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import { focusFirstMenuItem, handleMenuKeydown } from '@/shared/lib/menuKeyboard'

defineProps<{
  name: string
  isEphemeral: boolean
  isRunning: boolean
  showDefaultChip: boolean
  showSpecItem: boolean
  lampClass: string
  statusText: string
  specs: string
  sourceBranchId: string
  busy: boolean
  mobile?: boolean
  fullBleed?: boolean
}>()

const emit = defineEmits<{
  back: []
  toggleSleep: []
  openConversation: [branchId: string]
  menuAction: [action: 'rename' | 'spec' | 'startup' | 'create' | 'delete']
}>()

const { t } = useI18n()
const menuOpen = ref(false)
const menuTriggerId = useId()
const menuTriggerRef = ref<HTMLButtonElement | null>(null)
const menuRef = ref<HTMLElement | null>(null)
const closeMenu = () => {
  menuOpen.value = false
}

watch(menuOpen, (open) => {
  if (open) void nextTick(() => focusFirstMenuItem(menuRef.value))
})

const onMenuKeydown = (event: KeyboardEvent) => {
  handleMenuKeydown(event, closeMenu, () => menuTriggerRef.value?.focus({ preventScroll: true }))
}

const triggerAction = (action: 'rename' | 'spec' | 'startup' | 'create' | 'delete') => {
  menuOpen.value = false
  emit('menuAction', action)
}

onMounted(() => document.addEventListener('click', closeMenu))
onBeforeUnmount(() => document.removeEventListener('click', closeMenu))
</script>

<template>
  <header
    class="flex shrink-0 items-start justify-between gap-3 px-4 md:px-7 pb-3"
    :style="
      mobile || fullBleed
        ? { paddingTop: 'max(1rem, env(safe-area-inset-top))' }
        : { paddingTop: '1rem' }
    "
  >
    <div class="flex min-w-0 flex-1 items-start gap-2">
      <button
        v-if="mobile"
        type="button"
        class="-ml-2 grid h-11 w-11 shrink-0 place-items-center rounded-full text-ink-2 hover:bg-fill-1 hover:text-ink"
        :aria-label="t('env.backToListAria')"
        @click="emit('back')"
      >
        <ChevronLeft :size="20" aria-hidden="true" />
      </button>
      <div class="min-w-0 flex-1">
        <div class="flex flex-wrap items-center gap-2">
          <h2 class="truncate text-lg font-medium text-ink">{{ name }}</h2>
          <span v-if="showDefaultChip" class="ms-chip">{{ t('env.defaultChip') }}</span>
          <span v-if="isEphemeral" class="ms-chip">{{ t('env.sectionEphemeral') }}</span>
          <span class="inline-flex min-w-0 items-center gap-1.5 text-xs text-ink-2">
            <span class="ms-lamp" :class="lampClass" aria-hidden="true" />
            <span class="truncate" :title="statusText">{{ statusText }}</span>
          </span>
        </div>
        <p v-if="specs" class="mt-1 text-xs text-ink-2">{{ specs }}</p>
      </div>
    </div>

    <!-- Ephemeral sandbox actions: Back to chat + Destroy now -->
    <div v-if="isEphemeral" class="flex shrink-0 items-center gap-2">
      <button
        v-if="sourceBranchId"
        :aria-label="t('env.backToConversation')"
        type="button"
        class="ms-btn ms-btn-quiet"
        @click="emit('openConversation', sourceBranchId)"
      >
        <MessageSquare :size="14" aria-hidden="true" />
        <span class="hidden sm:inline">{{ t('env.backToConversation') }}</span>
      </button>
      <button
        type="button"
        class="ms-btn ms-btn-danger"
        :disabled="busy"
        @click="triggerAction('delete')"
      >
        <Trash2 :size="14" aria-hidden="true" />
        <span class="sr-only sm:not-sr-only">{{ t('env.destroyNow') }}</span>
      </button>
    </div>

    <!-- Persistent workspace actions: Sleep/Wake + quiet ... overflow menu -->
    <div v-else class="relative flex shrink-0 items-center gap-2" @click.stop>
      <button
        type="button"
        class="ms-btn ms-btn-primary"
        :disabled="busy"
        @click="emit('toggleSleep')"
      >
        <Loader2 v-if="busy" :size="15" class="animate-spin" aria-hidden="true" />
        <Moon v-else-if="isRunning" :size="15" aria-hidden="true" />
        <Play v-else :size="15" aria-hidden="true" />
        <span>{{ isRunning ? t('env.sleep') : t('env.wake') }}</span>
      </button>
      <button
        :id="menuTriggerId"
        ref="menuTriggerRef"
        type="button"
        class="grid h-11 w-11 md:h-8 md:w-8 shrink-0 place-items-center rounded-md bg-fill-1 text-ink-2 hover:bg-fill-2 hover:text-ink"
        :aria-label="t('env.moreSettingsAria')"
        aria-haspopup="menu"
        data-testid="workspace-overflow-menu-btn"
        :aria-expanded="menuOpen"
        @click="menuOpen = !menuOpen"
      >
        <MoreVertical :size="16" aria-hidden="true" />
      </button>

      <div
        v-if="menuOpen"
        ref="menuRef"
        class="workspace-popover absolute right-0 top-full z-30 mt-1.5 min-w-48 rounded-lg p-1"
        role="menu"
        :aria-labelledby="menuTriggerId"
        @keydown="onMenuKeydown"
      >
        <button
          type="button"
          role="menuitem"
          class="flex min-h-11 md:min-h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-xs text-ink hover:bg-fill-1"
          @click="triggerAction('rename')"
        >
          <Pencil :size="14" aria-hidden="true" />
          <span>{{ t('env.rename') }}</span>
        </button>
        <button
          v-if="showSpecItem"
          type="button"
          role="menuitem"
          data-testid="menu-spec-item"
          class="flex min-h-11 md:min-h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-xs text-ink hover:bg-fill-1"
          @click="triggerAction('spec')"
        >
          <SlidersHorizontal :size="14" aria-hidden="true" />
          <span>{{ t('env.menuSpec') }}</span>
        </button>
        <button
          type="button"
          role="menuitem"
          class="flex min-h-11 md:min-h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-xs text-ink hover:bg-fill-1"
          @click="triggerAction('startup')"
        >
          <SquareTerminal :size="14" aria-hidden="true" />
          <span>{{ t('env.menuStartup') }}</span>
        </button>
        <button
          type="button"
          role="menuitem"
          data-testid="menu-create-workspace-item"
          class="flex min-h-11 md:min-h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-xs text-ink hover:bg-fill-1"
          @click="triggerAction('create')"
        >
          <Plus :size="14" aria-hidden="true" />
          <span>{{ t('env.menuCreateAnother') }}</span>
        </button>
        <div class="my-1 h-px bg-line" />
        <button
          type="button"
          role="menuitem"
          class="flex min-h-11 md:min-h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-xs text-danger-ink hover:bg-danger-soft"
          @click="triggerAction('delete')"
        >
          <Trash2 :size="14" aria-hidden="true" />
          <span>{{ t('env.menuDestroy') }}</span>
        </button>
      </div>
    </div>
  </header>
</template>
