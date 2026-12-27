<template>
  <!-- The channel's own fields, shared by 添加渠道 and the channel page. A known channel
       being added leads with its key, its address and formats already filled and folded. -->
  <template v-if="preset">
    <section class="ms-group" aria-label="API Key">
      <div class="ms-fields">
        <ChannelKeyField
          v-model="draft.apiKey"
          :has-key="false"
          :placeholder="
            named(
              t('settings.channels.pasteKeyPlaceholder', { name: '{name}' }),
              presetDisplayName(preset)
            )
          "
          :link="link"
          :note="keyNote"
          autofocus
        >
          <slot name="key" />
        </ChannelKeyField>
      </div>
    </section>
    <ChannelWhere v-model="draft" />
  </template>

  <section class="ms-group" aria-labelledby="cf-conn">
    <div class="ms-group-head">
      <h3 id="cf-conn" class="ms-group-title">
        {{ preset ? t('settings.channels.connSettings') : t('settings.channels.conn') }}
      </h3>
      <slot name="conn-action" />
    </div>
    <!-- Folded to one line: what is filled in, and the way to it. -->
    <button
      v-if="preset"
      type="button"
      class="ms-row ms-row-single"
      :aria-expanded="connOpen"
      @click="connOpen = !connOpen"
    >
      <span class="ms-row-main truncate text-sm text-ink-2">{{ connSummary }}</span>
      <span class="ms-link shrink-0">{{
        connOpen ? t('settings.channels.collapse') : t('settings.channels.viewOrEdit')
      }}</span>
    </button>
    <Collapse v-if="preset" :open="connOpen">
      <ChannelConnFields
        v-model="draft"
        :sample-model="sampleModel"
        class="pt-2"
        @formats-change="emit('formatsChange')"
      />
    </Collapse>
    <ChannelConnFields
      v-else
      v-model="draft"
      :sample-model="sampleModel"
      @base-blur="onBaseBlur"
      @formats-change="emit('formatsChange')"
    >
      <template #base>
        <p v-if="baseMatch" class="ms-hint flex flex-wrap items-center gap-x-2">
          <span>{{
            named(
              t('settings.channels.addressMatchHint', { name: '{name}' }),
              presetDisplayName(baseMatch)
            )
          }}</span>
          <button type="button" class="ms-link" @click="usePreset(baseMatch, false)">
            {{ t('settings.channels.useRecommended') }}
          </button>
        </p>
      </template>
      <template #key>
        <ChannelKeyField v-model="draft.apiKey" :has-key="hasKey" :note="keyNote">
          <slot name="key" />
        </ChannelKeyField>
      </template>
    </ChannelConnFields>
  </section>

  <ChannelWhere v-if="!preset" v-model="draft" />
  <ChannelRoutingSection v-model="draft.routingPolicy" />
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { t } from '@/shared/i18n'
import Collapse from '@/shared/ui/Collapse.vue'
import { useProviderStore, type ChannelPreset } from '@/features/provider'
import ChannelConnFields from './ChannelConnFields.vue'
import ChannelKeyField from './ChannelKeyField.vue'
import ChannelRoutingSection from './ChannelRoutingSection.vue'
import ChannelWhere from './ChannelWhere.vue'
import {
  differsFromPreset,
  draftOf,
  draftProblem,
  formatLabel,
  keyHint,
  keyLink,
  matchPreset,
  named,
  SAMPLE_GEMINI_MODEL,
  urlHost,
  type ChannelDraft,
} from '@/features/settings/channels/channelRules'
import { presetDisplayName } from '@/features/settings/channels/presetDisplay'

const draft = defineModel<ChannelDraft>({ required: true })
const props = withDefaults(
  defineProps<{
    hasKey: boolean
    /** The model a Gemini address is previewed with. */
    sampleModel?: string
    /** The known channel being added: its key first, the rest folded. */
    preset?: ChannelPreset
    /** A new channel of any other service: say when its address or key is a known one's. */
    suggest?: boolean
  }>(),
  { sampleModel: SAMPLE_GEMINI_MODEL, preset: undefined, suggest: false }
)
const emit = defineEmits<{
  (e: 'switchPreset', p: ChannelPreset): void
  (e: 'baseBlur'): void
  (e: 'formatsChange'): void
}>()

const store = useProviderStore()

const link = computed(() => props.preset && keyLink(props.preset))

// What the key says: on a known channel, whose it looks like or what kind it is; on any
// other new one, only that it looks like a known channel's.
const hint = computed(() => {
  if (!props.preset && !props.suggest) return null
  const current = props.preset ?? matchPreset(draft.value.baseUrl, store.presets)
  const h = keyHint(draft.value.apiKey, current, store.presets)
  return props.preset || (h && 'other' in h) ? h : null
})
// The line under the key. One that looks like another known channel's: on a known channel,
// its page instead; on any other, its settings filled in here.
const keyNote = computed(() => {
  const h = hint.value
  if (h && 'other' in h) {
    const other = h.other
    const otherName = presetDisplayName(other)
    return {
      text: named(t('settings.channels.keyLooksLikeOther', { name: '{name}' }), otherName),
      action: props.preset
        ? {
            label: named(t('settings.channels.switchToPreset', { name: '{name}' }), otherName),
            run: () => emit('switchPreset', other),
          }
        : {
            label: named(t('settings.channels.fillAsPreset', { name: '{name}' }), otherName),
            run: () => usePreset(other, true),
          },
    }
  }
  if (h) return { text: h.text, warn: h.level === 'warn' }
  return props.preset || props.hasKey ? null : { text: t('settings.channels.localKeyOptional') }
})

// An address typed that is a known channel's, once the field is left, while its formats
// are not that channel's yet. The address itself stays as typed.
const baseChecked = ref('')
const onBaseBlur = () => {
  emit('baseBlur')
  baseChecked.value = draft.value.baseUrl
}
const baseMatch = computed(() => {
  if (!props.suggest || !baseChecked.value || baseChecked.value !== draft.value.baseUrl) return
  const p = matchPreset(draft.value.baseUrl, store.presets)
  return p && differsFromPreset({ ...draft.value, baseUrl: p.baseUrl }, p) ? p : undefined
})
// Fills in a known channel's formats and request addresses, and its name when none is
// typed (a name filled in from another known channel is not the user's); withAddress:
// its address too (the key was its).
const filledName = ref('')
const usePreset = (p: ChannelPreset, withAddress: boolean) => {
  const d = draft.value
  const known = draftOf(p)
  if (withAddress) d.baseUrl = known.baseUrl
  d.formats = known.formats
  d.endpoints = known.endpoints
  if (!d.name.trim() || d.name === filledName.value)
    d.name = filledName.value = presetDisplayName(p)
  emit('formatsChange')
}

// --- A known channel's folded settings ---
const connOpen = ref(!!props.preset && !!draftProblem(draft.value))
const connSummary = computed(() => {
  const d = draft.value
  const host = urlHost(d.baseUrl)
  const first = formatLabel(d.formats[0] ?? '')
  const formats =
    d.formats.length > 1
      ? t('settings.channels.formatsMore', { first, count: d.formats.length })
      : first
  return [host, formats, t('settings.channels.summaryName', { name: d.name.trim() || host })]
    .filter(Boolean)
    .join(' · ')
})
</script>
