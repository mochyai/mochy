<template>
  <!-- One provider choice with the chosen provider's write-only key. While the method above
       does not use it, it stays where it is, disabled, so nothing jumps. -->
  <section class="ms-group" :aria-labelledby="titleId">
    <div class="ms-group-head">
      <h3 :id="titleId" class="ms-group-title">{{ title }}</h3>
    </div>
    <fieldset
      class="min-w-0 transition-opacity"
      :class="!active && 'opacity-50'"
      :disabled="!active || busy"
    >
      <div class="ms-rows" role="radiogroup" :aria-labelledby="titleId" @keydown="rovingKey">
        <button
          v-for="p in providers"
          :key="p"
          type="button"
          role="radio"
          class="ms-row ms-row-single"
          :aria-checked="chosen === p"
          :tabindex="p === tabStop ? 0 : -1"
          @click="p !== chosen && emit('choose', p)"
        >
          <span class="ms-row-main text-sm">{{ providerName(p) }}</span>
          <span v-if="keys[p]" class="ms-chip">{{ t('settings.search.keySaved') }}</span>
          <Check
            :size="16"
            class="shrink-0 text-primary transition-opacity"
            :class="chosen === p ? 'opacity-100' : 'opacity-0'"
            aria-hidden="true"
          />
        </button>
      </div>
      <div class="ms-fields pt-3">
        <div class="ms-field">
          <label class="ms-label" :for="keyId">API Key</label>
          <form class="flex items-center gap-2" @submit.prevent="submit">
            <input
              :id="keyId"
              v-model.trim="key"
              class="ms-input ms-input-secret surface-input font-mono !text-code"
              type="text"
              autocomplete="off"
              autocorrect="off"
              autocapitalize="off"
              spellcheck="false"
              :placeholder="
                saved
                  ? t('settings.search.keyReplacePlaceholder')
                  : t('settings.search.keyPastePlaceholder')
              "
              :disabled="!chosen"
            />
            <button
              type="submit"
              class="ms-btn ms-btn-quiet shrink-0 !min-h-9"
              :disabled="!key || !chosen"
            >
              {{ t('settings.search.save') }}
            </button>
          </form>
          <p v-if="saved" class="ms-hint flex items-center gap-2">
            <ShieldCheck :size="14" class="text-ink-2" /><span>{{
              t('settings.search.keySaved')
            }}</span>
            <button type="button" class="ms-link" @click="saveKey(chosen, '')">
              {{ t('settings.search.clear') }}
            </button>
          </p>
          <p v-else class="ms-hint">
            {{
              chosen
                ? t('settings.search.keyMissing', { provider: providerName(chosen) })
                : t('settings.search.chooseProviderFirst')
            }}
          </p>
        </div>
      </div>
    </fieldset>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { Check, ShieldCheck } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import { rovingKey } from '../ui/roving'
import { providerName } from './providers'

const props = defineProps<{
  title: string
  providers: string[]
  /** The provider chosen; '' while none is. */
  chosen: string
  /** Per provider: whether a key is saved. One key serves a provider wherever it is chosen. */
  keys: Record<string, boolean>
  /** Whether the method above uses this choice. */
  active: boolean
  /** Whether a save request is currently in flight. */
  busy?: boolean
  /** Saves the key of a provider, '' clearing it; resolves whether it was saved. */
  saveKey: (provider: string, key: string) => Promise<boolean>
}>()
const emit = defineEmits<{ choose: [provider: string] }>()

const { t } = useI18n()
const titleId = useId()
const keyId = useId()
// Write-only: typed here, sent once, never read back.
const key = ref('')
const saved = computed(() => !!props.chosen && !!props.keys[props.chosen])
const tabStop = computed(() =>
  props.providers.includes(props.chosen) ? props.chosen : props.providers[0]
)

// A key typed so far was meant for the provider left.
watch(
  () => props.chosen,
  () => (key.value = '')
)

const submit = async () => {
  if (props.chosen && key.value && (await props.saveKey(props.chosen, key.value))) key.value = ''
}
</script>
