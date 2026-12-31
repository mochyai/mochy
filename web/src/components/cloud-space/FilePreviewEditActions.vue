<script setup lang="ts">
import { useI18n } from '@/shared/i18n'
import { Loader2, Pencil } from '@/shared/icons'

const { t } = useI18n()

const tab = defineModel<'edit' | 'preview'>('tab', { default: 'edit' })

const props = withDefaults(
  defineProps<{
    canEdit: boolean
    isEditing: boolean
    isSaving: boolean
    isMarkdown: boolean
    testIdPrefix?: string
    compactIconButton?: boolean
  }>(),
  { testIdPrefix: 'file-preview', compactIconButton: false }
)

const emit = defineEmits<{
  start: []
  cancel: []
  save: []
}>()
</script>

<template>
  <template v-if="props.isEditing">
    <div
      v-if="props.isMarkdown"
      class="mr-1 flex items-center rounded-md border border-edge bg-fill-1 p-0.5 text-meta"
    >
      <button
        type="button"
        :data-testid="`${props.testIdPrefix}-tab-edit`"
        class="rounded px-2 py-0.5 transition-colors"
        :class="tab === 'edit' ? 'bg-fill-2 font-medium text-ink' : 'text-ink-2'"
        @click="tab = 'edit'"
      >
        {{ t('preview.tabEdit') }}
      </button>
      <button
        type="button"
        :data-testid="`${props.testIdPrefix}-tab-preview`"
        class="rounded px-2 py-0.5 transition-colors"
        :class="tab === 'preview' ? 'bg-fill-2 font-medium text-ink' : 'text-ink-2'"
        @click="tab = 'preview'"
      >
        {{ t('preview.tabPreview') }}
      </button>
    </div>
    <button
      type="button"
      :data-testid="`${props.testIdPrefix}-cancel-edit`"
      class="ms-btn ms-btn-quiet ms-btn-sm"
      :disabled="props.isSaving"
      @click="emit('cancel')"
    >
      {{ t('devices.cancel') }}
    </button>
    <button
      type="button"
      :data-testid="`${props.testIdPrefix}-save-edit`"
      class="ms-btn ms-btn-primary ms-btn-sm"
      :disabled="props.isSaving"
      @click="emit('save')"
    >
      <Loader2 v-if="props.isSaving" class="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
      <span>{{ t('env.modalSave') }}</span>
    </button>
  </template>
  <button
    v-else-if="props.canEdit"
    type="button"
    :data-testid="`${props.testIdPrefix}-start-edit`"
    :class="
      props.compactIconButton
        ? 'grid h-11 w-11 md:h-7 md:w-7 shrink-0 place-items-center rounded-md text-ink-2 hover:bg-fill-1 hover:text-ink'
        : 'grid h-11 w-11 md:h-8 md:w-8 shrink-0 place-items-center rounded-full md:rounded-md text-ink-2 transition-colors hover:bg-fill-1 hover:text-ink'
    "
    :title="t('preview.editOnline')"
    :aria-label="t('preview.editOnline')"
    @click="emit('start')"
  >
    <Pencil :size="props.compactIconButton ? 14 : 16" aria-hidden="true" />
  </button>
</template>
