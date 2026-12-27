<template>
  <!-- A channel's API Key: typed for a new one; a saved one is only said, and replaced.
       Under it: where a key is got, then what the key typed says. -->
  <div class="ms-field">
    <label class="ms-label" :for="keyId">API Key</label>
    <div v-if="hasKey && !replacingKey" class="flex items-center gap-2">
      <span class="ms-input surface-input flex items-center gap-2 text-ink-2">
        <ShieldCheck :size="14" class="text-ink-2" />{{ t('settings.channels.keySaved') }}
      </span>
      <button type="button" class="ms-btn ms-btn-quiet shrink-0 !min-h-9" @click="replaceKey">
        {{ t('settings.channels.keyReplace') }}
      </button>
    </div>
    <div v-else class="relative">
      <input
        :id="keyId"
        ref="keyInput"
        v-model.trim="key"
        class="ms-input surface-input pr-10 font-mono !text-code"
        :class="!showKey && 'ms-input-secret'"
        type="text"
        autocomplete="off"
        autocorrect="off"
        autocapitalize="off"
        spellcheck="false"
        :placeholder="hasKey ? t('settings.channels.keyNewPlaceholder') : placeholder"
      />
      <button
        type="button"
        class="absolute right-1 top-1/2 -translate-y-1/2 grid place-items-center w-8 h-8 rounded-md text-ink-2 hover:text-ink hover:bg-fill-1"
        :aria-label="showKey ? t('settings.channels.keyHide') : t('settings.channels.keyShow')"
        @click="showKey = !showKey"
      >
        <Eye v-if="showKey" :size="14" />
        <EyeOff v-else :size="14" />
      </button>
    </div>
    <a
      v-if="link"
      class="ms-link justify-self-start"
      :href="link.url"
      target="_blank"
      rel="noopener noreferrer"
      >{{ link.label }} ↗</a
    >
    <p
      v-if="note"
      class="ms-hint"
      :class="[note.action && 'flex flex-wrap items-center gap-x-2', note.warn && '!text-warn-ink']"
    >
      <span>{{ note.text }}</span>
      <button v-if="note.action" type="button" class="ms-link" @click="note.action.run">
        {{ note.action.label }}
      </button>
    </p>
    <slot />
  </div>
</template>

<script setup lang="ts">
import { nextTick, onMounted, ref, useId } from 'vue'
import { t } from '@/shared/i18n'
import { Eye, EyeOff, ShieldCheck } from '@/shared/icons'

const key = defineModel<string>({ required: true })
const props = withDefaults(
  defineProps<{
    hasKey: boolean
    placeholder?: string
    autofocus?: boolean
    link?: { url: string; label: string } | null
    /** What the key says, with the way to act on it when there is one. */
    note?: { text: string; warn?: boolean; action?: { label: string; run: () => void } } | null
  }>(),
  { placeholder: 'sk-…', autofocus: false, link: null, note: null }
)

const keyId = useId()
const showKey = ref(false)
const replacingKey = ref(false)
const keyInput = ref<HTMLInputElement | null>(null)
const replaceKey = () => {
  replacingKey.value = true
  nextTick(() => keyInput.value?.focus())
}
// The page slides in as it opens: focused without scrolling, so it does not jump.
onMounted(() => {
  if (props.autofocus) keyInput.value?.focus({ preventScroll: true })
})
</script>
