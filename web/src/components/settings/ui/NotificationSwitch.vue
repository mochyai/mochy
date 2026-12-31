<template>
  <!-- The 系统通知 switch. While the system asks the person, the switch stands
       on and a small card under it, spinning, says to answer there; once
       allowed the card shows so for a moment and closes. A press outside the
       switch and card, or Escape, gives up the wait. -->
  <div ref="root" class="notification-switch">
    <button
      type="button"
      role="switch"
      class="ui-switch"
      :aria-checked="on"
      :aria-busy="prompt === 'asking'"
      :aria-label="label"
      @click="emit('toggle', !on)"
    />
    <Transition name="notification-card">
      <div v-if="prompt" class="notification-card workspace-popover" role="status">
        <template v-if="prompt === 'granted'">
          <span class="granted-mark" aria-hidden="true"><Check :size="16" /></span>
          <span class="text-sm font-medium text-ink">{{ t('settings.ui.notifyEnabled') }}</span>
        </template>
        <template v-else>
          <Loader2 :size="20" class="animate-spin text-ink-3" aria-hidden="true" />
          <span class="text-sm font-medium text-ink">{{ t('settings.ui.notifyAllowTitle') }}</span>
          <span class="text-xs text-ink-2">{{ t('settings.ui.notifyAllowHint') }}</span>
        </template>
      </div>
    </Transition>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { t } from '@/shared/i18n'
import { Check, Loader2 } from '@/shared/icons'
import { useEventListener } from '@/shared/composables/useEventListener'

const props = defineProps<{
  label: string
  checked: boolean
  prompt: 'asking' | 'granted' | null
}>()
const emit = defineEmits<{ toggle: [value: boolean]; dismiss: [] }>()

// Pulled on as soon as the system is asked; it springs back if the wait is
// given up or the system refuses.
const on = computed(() => props.checked || !!props.prompt)

const root = ref<HTMLElement | null>(null)
useEventListener(
  () => document,
  'pointerdown',
  (e: PointerEvent) => {
    if (props.prompt && !root.value?.contains(e.target as Node)) emit('dismiss')
  },
  true
)
useEventListener(
  () => document,
  'keydown',
  (e: KeyboardEvent) => {
    if (props.prompt && e.key === 'Escape') emit('dismiss')
  }
)
</script>

<style scoped>
.notification-switch {
  position: relative;
  display: flex;
  flex-shrink: 0;
}
.notification-card {
  position: absolute;
  top: calc(100% + 8px);
  right: 0;
  z-index: 20;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 4px;
  width: 176px;
  min-height: 72px;
  padding: 12px;
  border-radius: 12px;
  text-align: center;
}
.granted-mark {
  display: grid;
  place-items: center;
  width: 28px;
  height: 28px;
  border-radius: 50%;
  color: hsl(var(--primary-foreground));
  background: hsl(var(--primary));
  animation: granted-pop 420ms cubic-bezier(0.34, 1.56, 0.64, 1) both;
}
@keyframes granted-pop {
  from {
    opacity: 0;
    transform: scale(0.5);
  }
  to {
    opacity: 1;
    transform: scale(1);
  }
}
.notification-card-enter-active,
.notification-card-leave-active {
  transition:
    opacity 160ms ease,
    transform 160ms ease;
}
.notification-card-enter-from,
.notification-card-leave-to {
  opacity: 0;
  transform: translateY(-4px) scale(0.97);
}
@media (prefers-reduced-motion: reduce) {
  .granted-mark {
    animation: none;
  }
  .notification-card-enter-active,
  .notification-card-leave-active {
    transition: none;
  }
}
</style>
