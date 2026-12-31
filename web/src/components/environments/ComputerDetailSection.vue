<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useId, watch } from 'vue'
import { ChevronLeft, MoreVertical, Pencil, Trash2 } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import { focusFirstMenuItem, handleMenuKeydown } from '@/shared/lib/menuKeyboard'
import DeviceOsTag from '@/features/machines/components/DeviceOsTag.vue'
import type { UserMachine } from '@/features/machines/types'
import { formatLastSeen } from './envDisplay'

const props = defineProps<{
  machine: UserMachine
  online: boolean
  isHost: boolean
  isDefault: boolean
  mobile?: boolean
  fullBleed?: boolean
  error?: string
}>()

const emit = defineEmits<{
  back: []
  setDefault: [machineId: string]
  rename: [machine: UserMachine]
  revoke: [machine: UserMachine]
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
const setDefault = () => {
  closeMenu()
  emit('setDefault', props.machine.id)
}
const handleRename = (machine: UserMachine) => {
  menuOpen.value = false
  emit('rename', machine)
}
const handleRevoke = (machine: UserMachine) => {
  menuOpen.value = false
  emit('revoke', machine)
}

onMounted(() => document.addEventListener('click', closeMenu))
onBeforeUnmount(() => document.removeEventListener('click', closeMenu))
const deviceInfo = computed(() => {
  const { hostname, name, last_seen_at } = props.machine
  const host = name && name !== hostname ? hostname : ''
  return [host, props.online ? '' : formatLastSeen(last_seen_at)].filter(Boolean).join(' · ')
})
</script>

<template>
  <header
    class="flex shrink-0 items-start justify-between gap-4 px-4 md:px-7 pb-3.5"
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
          <h2 class="truncate text-lg font-medium text-ink">
            {{ machine.name || machine.hostname }}
          </h2>
          <span v-if="isHost" class="ms-chip">{{ t('devices.thisDevice') }}</span>
          <DeviceOsTag :os="machine.os" :arch="machine.arch" />
          <span class="inline-flex items-center gap-1.5 text-xs text-ink-2">
            <span
              class="ms-lamp"
              :class="online ? 'ms-lamp-ok' : 'ms-lamp-off'"
              aria-hidden="true"
            />
            <span>{{ online ? t('devices.online') : t('devices.offline') }}</span>
          </span>
          <span v-if="!isHost && isDefault" class="ms-badge">{{ t('env.defaultComputer') }}</span>
        </div>
        <p v-if="deviceInfo" class="mt-1 truncate text-xs text-ink-2">{{ deviceInfo }}</p>
      </div>
    </div>

    <div v-if="!isHost" class="relative flex shrink-0 items-center gap-2" @click.stop>
      <button
        v-if="!isDefault && !mobile"
        type="button"
        class="ms-btn ms-btn-quiet"
        @click="setDefault"
      >
        {{ t('env.setDefaultComputer') }}
      </button>
      <button
        :id="menuTriggerId"
        ref="menuTriggerRef"
        type="button"
        class="grid h-11 w-11 md:h-8 md:w-8 shrink-0 place-items-center rounded-md bg-fill-1 text-ink-2 hover:bg-fill-2 hover:text-ink"
        :aria-label="t('env.moreActionsAria')"
        aria-haspopup="menu"
        :aria-expanded="menuOpen"
        @click="menuOpen = !menuOpen"
      >
        <MoreVertical :size="16" aria-hidden="true" />
      </button>
      <div
        v-if="menuOpen"
        ref="menuRef"
        class="workspace-popover absolute right-0 top-full z-30 mt-1.5 min-w-40 rounded-lg p-1"
        role="menu"
        :aria-labelledby="menuTriggerId"
        @keydown="onMenuKeydown"
      >
        <button
          v-if="!isDefault && mobile"
          type="button"
          role="menuitem"
          class="flex min-h-11 w-full items-center rounded-md px-2.5 text-left text-xs text-ink hover:bg-fill-1"
          @click="setDefault"
        >
          {{ t('env.setDefaultComputer') }}
        </button>
        <button
          type="button"
          role="menuitem"
          class="flex min-h-11 md:min-h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-xs text-ink hover:bg-fill-1"
          @click="handleRename(machine)"
        >
          <Pencil :size="14" aria-hidden="true" />
          <span>{{ t('env.rename') }}</span>
        </button>
        <button
          type="button"
          role="menuitem"
          class="flex min-h-11 md:min-h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-xs text-danger-ink hover:bg-danger-soft"
          @click="handleRevoke(machine)"
        >
          <Trash2 :size="14" aria-hidden="true" />
          <span>{{ t('env.disconnectUnbind') }}</span>
        </button>
      </div>
    </div>
  </header>

  <p v-if="error" class="px-4 md:px-7 pb-2 text-xs text-danger-ink" role="alert">{{ error }}</p>
</template>
