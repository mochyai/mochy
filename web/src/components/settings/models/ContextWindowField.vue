<template>
  <!-- Context window input shared between promoted required mode (unknown new models) and
       compact inline mode inside Advanced settings. -->
  <div class="ms-field" :class="compact && 'ms-field-compact'">
    <label class="ms-label inline-flex items-center gap-1.5" :for="fieldId">
      <span>{{ t('settings.models.contextWindow') }}</span>
      <span v-if="required" class="ms-badge">{{ t('settings.models.requiredBadge') }}</span>
    </label>

    <div>
      <div v-if="!compact && canProbe" class="mb-1.5 flex items-center justify-end">
        <button
          type="button"
          class="ms-link inline-flex items-center gap-1"
          :disabled="probing"
          @click="emit('probe')"
        >
          <Loader2 v-if="probing" :size="12" class="animate-spin" />
          <RefreshCw v-else :size="12" />
          {{ probing ? t('settings.models.probing') : probeLabel }}
        </button>
      </div>

      <div :class="compact ? 'flex flex-wrap items-center gap-3' : undefined">
        <input
          :id="fieldId"
          :value="model"
          type="text"
          class="ms-input surface-input tabular-nums"
          :class="compact && 'win-input-compact'"
          autocomplete="off"
          :placeholder="
            compact
              ? t('settings.models.windowPlaceholderCompact')
              : t('settings.models.windowPlaceholder')
          "
          :aria-invalid="invalid || undefined"
          @input="model = ($event.target as HTMLInputElement).value.trim()"
        />
        <button
          v-if="compact && canProbe"
          type="button"
          class="ms-link inline-flex shrink-0 items-center gap-1"
          :disabled="probing"
          @click="emit('probe')"
        >
          <Loader2 v-if="probing" :size="12" class="animate-spin" />
          <RefreshCw v-else :size="12" />
          {{ probing ? t('settings.models.probing') : probeLabel }}
        </button>
        <button
          v-if="compact && canReset"
          type="button"
          class="ms-link shrink-0"
          @click="emit('reset')"
        >
          {{ t('settings.models.restoreDefault') }}
        </button>
      </div>

      <p v-if="invalid" class="ms-error" :class="compact ? 'mt-1' : 'mt-1.5'">
        {{ t('settings.models.windowFormatError') }}
      </p>
      <p
        v-else-if="probeStatus"
        class="ms-hint"
        :class="compact ? 'win-hint-compact mt-1' : 'mt-1.5'"
        role="status"
      >
        {{ probeStatus }}
      </p>
      <p
        v-else-if="windowTokens"
        class="ms-hint tabular-nums"
        :class="compact ? 'win-hint-compact mt-1' : 'mt-1.5'"
      >
        {{ windowTokens.toLocaleString(locale) }} tokens
      </p>
      <p v-else-if="!compact && required" class="ms-hint mt-1.5">
        {{ t('settings.models.windowUnknownHint') }}
      </p>
    </div>
  </div>
</template>

<script setup lang="ts">
import { useId } from 'vue'
import { Loader2, RefreshCw } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'

const { t, locale } = useI18n()

defineProps<{
  windowTokens?: number
  invalid: boolean
  required?: boolean
  canReset?: boolean
  compact?: boolean
  canProbe: boolean
  probing: boolean
  probeStatus: string
  probeLabel: string
}>()

const emit = defineEmits<{
  (e: 'probe'): void
  (e: 'reset'): void
}>()

const model = defineModel<string>({ required: true })
const fieldId = useId()
</script>

<style scoped>
.win-input-compact {
  max-width: 140px;
  min-height: 32px;
  padding: 4px 8px;
  font-size: var(--text-xs);
  line-height: 18px;
}
.win-hint-compact {
  font-size: var(--text-meta);
  line-height: 16px;
}
</style>
