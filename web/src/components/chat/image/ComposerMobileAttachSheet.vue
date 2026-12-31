<script setup lang="ts">
import { onBeforeUnmount, onMounted } from 'vue'
import { useI18n } from '@/shared/i18n'
import { Upload } from '@/shared/icons'
import type { SpacePickedAttachment } from './useComposerAttachments'
import ComposerSpaceBrowserPanel from './ComposerSpaceBrowserPanel.vue'

const { t } = useI18n()
const open = defineModel<boolean>('open', { default: false })

defineProps<{
  allowAnyFile: boolean
  maxImages: number
  selectedFileIds: ReadonlySet<string>
}>()

const emit = defineEmits<{
  localFile: []
  pick: [item: SpacePickedAttachment]
}>()

const close = () => {
  open.value = false
}

const triggerLocalFile = () => {
  close()
  emit('localFile')
}

const handleKeydown = (event: KeyboardEvent) => {
  if (event.key !== 'Escape' || !open.value) return
  event.preventDefault()
  close()
}

onMounted(() => document.addEventListener('keydown', handleKeydown))
onBeforeUnmount(() => document.removeEventListener('keydown', handleKeydown))
</script>

<template>
  <Teleport to="body">
    <Transition name="mobile-attach-sheet">
      <div
        v-if="open"
        class="fixed inset-0 z-[180] flex flex-col justify-end"
        role="dialog"
        aria-modal="true"
        :aria-label="t('spacePicker.sheetAria')"
      >
        <button
          type="button"
          class="mobile-sheet-backdrop absolute inset-0"
          :aria-label="t('spacePicker.closeSheetAria')"
          @click="close"
        />

        <div
          data-testid="composer-mobile-attach-sheet"
          class="workspace-popover relative z-10 flex max-h-[78dvh] flex-col overflow-hidden rounded-t-2xl pb-[max(12px,env(safe-area-inset-bottom))]"
        >
          <div class="flex items-center justify-between border-b border-line px-4 py-3">
            <span class="text-sm font-medium text-ink">
              {{ allowAnyFile ? t('spacePicker.sheetTitleAll') : t('spacePicker.sheetTitleSpace') }}
            </span>
            <button
              type="button"
              data-testid="mobile-sheet-done"
              class="rounded-full bg-fill-1 px-3 py-1 text-xs font-medium text-ink hover:bg-fill-2"
              @click="close"
            >
              {{ t('spacePicker.done') }}
            </button>
          </div>

          <div v-if="allowAnyFile" class="shrink-0 border-b border-line px-4 py-2.5">
            <button
              type="button"
              data-testid="mobile-sheet-local-file"
              class="flex w-full items-center gap-3 rounded-xl border border-edge bg-fill-1 px-3.5 py-2.5 text-left transition-colors active:bg-fill-2"
              @click="triggerLocalFile"
            >
              <span
                class="grid h-8 w-8 shrink-0 place-items-center rounded-lg bg-fill-2 text-ink-soft"
              >
                <Upload :size="16" />
              </span>
              <span class="min-w-0 flex-1">
                <span class="block truncate text-xs font-medium text-ink">{{
                  t('spacePicker.uploadLocalFile')
                }}</span>
                <span class="block truncate text-meta text-ink-3">{{
                  t('spacePicker.localFileTypesHint')
                }}</span>
              </span>
            </button>
          </div>

          <!-- Inline File Space browser -->
          <ComposerSpaceBrowserPanel
            variant="sheet"
            :open="open"
            :allow-any-file="allowAnyFile"
            :max-images="maxImages"
            :selected-file-ids="selectedFileIds"
            @pick="emit('pick', $event)"
          />
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.mobile-sheet-backdrop {
  background: var(--color-media-scrim);
  -webkit-backdrop-filter: blur(2px);
  backdrop-filter: blur(2px);
}
.mobile-attach-sheet-enter-active,
.mobile-attach-sheet-leave-active {
  transition: opacity var(--motion-fade-duration) var(--motion-fade);
}
.mobile-attach-sheet-enter-from,
.mobile-attach-sheet-leave-to {
  opacity: 0;
}
</style>
