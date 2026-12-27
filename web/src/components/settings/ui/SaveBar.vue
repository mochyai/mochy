<template>
  <!-- Floats over the page's foot while there are edits to keep: rises on the pop
       spring, fades out when they are saved or dropped. -->
  <div class="ms-savebar-dock" aria-live="polite">
    <Transition name="ms-savebar">
      <div v-if="shown" class="ms-savebar workspace-popover" role="region" :aria-label="label">
        <span class="ms-savebar-msg" :class="error && 'is-error'"
          ><slot name="message">{{ error || resolvedMessage }}</slot></span
        >
        <button type="button" class="ms-btn ms-btn-ghost" @click="$emit('cancel')">
          {{ resolvedCancelLabel }}
        </button>
        <button
          type="button"
          class="ms-btn ms-btn-primary"
          :disabled="disabled"
          @click="$emit('save')"
        >
          {{ resolvedSaveLabel }}
        </button>
      </div>
    </Transition>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/shared/i18n'

const props = withDefaults(
  defineProps<{
    shown: boolean
    /** What the bar is for, named to assistive tech. */
    label: string
    message?: string
    error?: string
    saveLabel?: string
    cancelLabel?: string
    disabled?: boolean
  }>(),
  { message: undefined, error: '', saveLabel: undefined, cancelLabel: undefined, disabled: false }
)
const resolvedMessage = computed(() => props.message ?? t('settings.ui.unsavedChanges'))
const resolvedSaveLabel = computed(() => props.saveLabel ?? t('settings.ui.save'))
const resolvedCancelLabel = computed(() => props.cancelLabel ?? t('settings.ui.discard'))
defineEmits<{ (e: 'save'): void; (e: 'cancel'): void }>()
</script>

<style scoped>
/* In the flow at the end of the page, stuck to the bottom while the page scrolls: it floats
   over the content above, and scrolled to the end it sits after the last field, covering none. */
.ms-savebar-dock {
  position: sticky;
  bottom: 0;
  z-index: 10;
  display: flex;
  justify-content: center;
  margin-top: 24px;
  padding: 0 0 calc(16px + env(safe-area-inset-bottom));
  pointer-events: none;
}
.ms-savebar {
  display: flex;
  align-items: center;
  gap: 4px;
  width: min(100%, 480px);
  padding: 6px 6px 6px 16px;
  border-radius: var(--radius-xl);
  pointer-events: auto;
}
.ms-savebar-msg {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--text-sm);
  color: var(--ink-2);
}
.ms-savebar-msg.is-error {
  color: var(--danger-ink);
}
.ms-savebar-enter-active {
  transition:
    transform var(--motion-pop-duration) var(--motion-pop),
    opacity var(--motion-fade-duration) var(--motion-fade);
}
.ms-savebar-leave-active {
  transition: opacity var(--motion-fade-duration) var(--motion-fade);
}
.ms-savebar-enter-from {
  transform: translateY(16px) scale(0.96);
  opacity: 0;
}
.ms-savebar-leave-to {
  opacity: 0;
}
@media (prefers-reduced-motion: reduce) {
  .ms-savebar-enter-active {
    transition: opacity var(--motion-fade-duration) var(--motion-fade);
  }
  .ms-savebar-enter-from {
    transform: none;
  }
}
</style>
