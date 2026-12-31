<template>
  <!-- A channel's address, formats and name; its key goes in the #key slot, after the address. -->
  <div class="ms-fields">
    <div class="ms-field">
      <label class="ms-label" :for="baseId">Base URL</label>
      <input
        :id="baseId"
        v-model.trim="draft.baseUrl"
        class="ms-input surface-input font-mono !text-code"
        type="url"
        inputmode="url"
        autocomplete="off"
        spellcheck="false"
        placeholder="https://api.example.com/v1"
        @blur="$emit('baseBlur')"
      />
      <slot name="base" />
    </div>
    <slot name="key" />
    <div class="ms-field">
      <span :id="formatId" class="ms-label">{{ t('settings.channels.apiFormat') }}</span>
      <button
        type="button"
        class="ms-input surface-input flex items-center gap-2 text-left hover:bg-fill-2"
        :aria-labelledby="formatId"
        aria-haspopup="dialog"
        @click="pickingFormats = true"
      >
        <span class="min-w-0 flex-1 truncate">{{ formatSummary }}</span>
        <ChevronRight :size="16" class="ms-chevron" />
      </button>
      <p v-if="addressProblems.errors" class="ms-error flex items-center gap-1.5">
        <AlertCircle :size="12" class="shrink-0" />{{
          t('settings.channels.addressErrorsCount', { count: addressProblems.errors })
        }}
      </p>
      <p
        v-else-if="addressProblems.warnings"
        class="ms-hint flex items-center gap-1.5 !text-warn-ink"
      >
        <AlertCircle :size="12" class="shrink-0" />{{
          t('settings.channels.addressWarningsCount', { count: addressProblems.warnings })
        }}
      </p>
      <p v-else-if="ownAddresses" class="ms-hint">
        {{ t('settings.channels.customAddressesCount', { count: ownAddresses }) }}
      </p>
    </div>
    <label class="ms-field">
      <span class="ms-label">{{ t('settings.channels.nameLabel') }}</span>
      <input
        v-model="draft.name"
        class="ms-input surface-input"
        type="text"
        :placeholder="namePlaceholder"
      />
    </label>
  </div>

  <FormatSheet
    v-model="draft.formats"
    v-model:endpoints="draft.endpoints"
    :open="pickingFormats"
    :choices="formatChoices"
    :base-url="draft.baseUrl"
    :sample-model="sampleModel"
    @close="pickingFormats = false"
    @user-change="$emit('formatsChange')"
  />
</template>

<script setup lang="ts">
import { computed, ref, useId } from 'vue'
import { AlertCircle, ChevronRight } from '@/shared/icons'
import { t } from '@/shared/i18n'
import { useProviderStore } from '@/features/provider'
import FormatSheet from './FormatSheet.vue'
import {
  KNOWN_FORMATS,
  endpointCheck,
  formatLabel,
  hostName,
  type ChannelDraft,
} from '@/features/settings/channels/channelRules'

const draft = defineModel<ChannelDraft>({ required: true })
defineProps<{ sampleModel: string }>()
defineEmits<{ (e: 'baseBlur'): void; (e: 'formatsChange'): void }>()

const baseId = useId()
const formatId = useId()

// The formats the server speaks, and any the channel has that it no longer lists.
const providerStore = useProviderStore()
const formatChoices = computed(() => [
  ...new Set([
    ...(providerStore.requestFormats.length ? providerStore.requestFormats : KNOWN_FORMATS),
    ...draft.value.formats,
  ]),
])
const pickingFormats = ref(false)
const addressProblems = computed(() => {
  const checks = draft.value.formats.map((f) =>
    endpointCheck(draft.value.baseUrl, f, draft.value.endpoints[f])
  )
  return {
    errors: checks.filter((c) => c.error).length,
    warnings: checks.filter((c) => !c.error && c.warning).length,
  }
})
const ownAddresses = computed(
  () => draft.value.formats.filter((f) => draft.value.endpoints[f]).length
)
const formatSummary = computed(
  () =>
    draft.value.formats.map(formatLabel).join(' · ') ||
    t('settings.channels.selectFormatPlaceholder')
)

const namePlaceholder = computed(
  () => hostName(draft.value.baseUrl) || t('settings.channels.namePlaceholderFallback')
)
</script>
