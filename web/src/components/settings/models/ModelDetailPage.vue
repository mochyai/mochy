<template>
  <div v-if="creating || model" class="ms-body">
    <ModelCardHeader
      :id="draft.id"
      ref="cardHeaderRef"
      :creating="creating"
      :id-locked="!!createdId"
      :id-problem="idProblem"
      :name="draft.name"
      :description="draft.description"
      :avatar-model-id="draft.id"
      :problem="problem"
      :saving="cardSaving"
      :save-error="cardSaveError"
      @update:id="onIdChange"
      @update:name="draft.name = $event"
      @update:description="draft.description = $event"
      @save-card="onSaveCard"
      @clear-save-error="cardSaveError = ''"
    />

    <ModelRoutes v-if="model" :model="model" :world="world" />

    <ModelNewChannelsSection
      v-if="creating && owned.length"
      :owned="owned"
      :picks="draft.picks"
      :target="target"
      :listed="listed"
      :api-id-of="apiIdOf"
      @toggle="togglePick"
      @set-pick="setPick"
      @retry-list="readList($event, true)"
    />

    <ModelCompactionSection
      v-if="!pureImage"
      v-model:window-text="draft.window"
      :direct-preset="directPreset"
      :presets="catalog.presets"
      :reference-model="draft.referenceModel"
      :window-promoted="windowPromoted"
      :window-tokens="validWindow"
      :window-invalid="windowInvalid"
      :can-probe="probeableChannels.length > 0"
      :probing-limits="probingLimits"
      :probe-status="probeStatus"
      :compaction-mode="draft.compactionMode"
      :custom-threshold="draft.customThreshold"
      :sweet-tokens="sweetTokens"
      :full-tokens="fullTokens"
      :custom-problem="customProblem"
      @select-reference="onSelectReference"
      @probe="probeFromChannels"
      @update:compaction-mode="onCompactionModeChange"
      @update:custom-threshold="draft.customThreshold = $event"
    />

    <ModelAdvancedSection
      ref="advSectionRef"
      v-model:window-text="draft.window"
      v-model:levels="draft.levels"
      v-model:instructions="draft.instructions"
      :pure-image="pureImage"
      :official="official"
      :window-promoted="windowPromoted"
      :window-tokens="validWindow"
      :default-window="presetWindow"
      :window-invalid="windowInvalid"
      :can-probe="probeableChannels.length > 0"
      :probing-limits="probingLimits"
      :probe-status="probeStatus"
      :probe-label="
        creating ? t('settings.models.probeFromSelected') : t('settings.models.probeFromBound')
      "
      :official-template="officialTemplate"
      @probe="probeFromChannels"
    />

    <section v-if="model && !model.officialOnly" class="ms-group">
      <p v-if="removeError" role="alert" class="ms-error mx-2 mb-2">{{ removeError }}</p>
      <button type="button" class="ms-btn ms-btn-lg ms-btn-danger" @click="remove">
        <Trash2 :size="16" />{{ t('settings.models.deleteButton') }}
      </button>
    </section>

    <!-- Card name/desc and channel order apply at once on an existing model;
         the bar holds compaction, reference spec, window, thinking ladder, and instructions. -->
    <SaveBar
      :shown="creating || dirty"
      :label="creating ? t('settings.models.addModel') : t('settings.models.unsavedLabel')"
      :message="
        blocker || (creating ? t('settings.models.addModel') : t('settings.models.unsavedMessage'))
      "
      :error="error"
      :save-label="creating ? t('settings.models.addAction') : t('settings.models.save')"
      :cancel-label="creating ? t('settings.models.cancel') : t('settings.models.discard')"
      :disabled="!!blocker || saving"
      @save="save"
      @cancel="creating ? cancel() : reset()"
    />
  </div>

  <div v-else class="ms-body">
    <p class="px-3 py-8 text-center text-sm text-ink-3">
      {{ catalog.syncing ? t('settings.models.loading') : t('settings.models.notFoundOrDeleted') }}
    </p>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { storeToRefs } from 'pinia'
import { Trash2 } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import { isPureImageModel } from '@/shared/models/imageCapabilities'
import {
  channelIdProblem,
  useModelCatalogStore,
  useProviderStore,
  type CompactionMode,
} from '@/features/provider'
import { useAgentManagement } from '@/features/agent'
import {
  autoCompactionThreshold,
  compactionThresholdProblem,
  fullCompactionThreshold,
  modelIdProblem,
  parseWindow,
  sendProblem,
  sweetCompactionThreshold,
  tokensInputValue,
} from '@/features/settings/models/modelRules'
import { sameLadder, supersetLadder } from '@/features/settings/models/thinkingLadder'
import { useSettingsDraft } from '@/features/settings/useSettingsDraft'
import SaveBar from '../ui/SaveBar.vue'
import { confirmAction } from '../ui/confirm'
import { markCreated } from '../ui/useJustCreated'
import { useSettingsNav } from '../useSettingsNav'
import { useUnsavedGuard } from '../useUnsavedGuard'
import { errorText } from '../errorText'
import ModelAdvancedSection from './ModelAdvancedSection.vue'
import ModelCardHeader from './ModelCardHeader.vue'
import ModelCompactionSection from './ModelCompactionSection.vue'
import ModelNewChannelsSection from './ModelNewChannelsSection.vue'
import ModelRoutes from './ModelRoutes.vue'
import { useFreshModelWorld } from './useFreshModelWorld'
import { useModelChannelTools } from './useModelChannelTools'

const props = defineProps<{ id?: string }>()
const creating = computed(() => !props.id)

const { t } = useI18n()
const nav = useSettingsNav()
const catalog = useModelCatalogStore()
const providerStore = useProviderStore()
const { providers } = storeToRefs(providerStore)
const { agents, loadAgents } = useAgentManagement()
const world = useFreshModelWorld()
const model = computed(() => (props.id ? catalog.getModelById(props.id) : undefined))

onMounted(() => {
  void catalog.loadPresets()
  // The agents using a model are named when it is deleted; settings may open before chat.
  if (props.id && !agents.value.length) void loadAgents()
})

interface ModelDraft {
  id: string
  name: string
  description: string
  referenceModel: string
  window: string
  maxOutput?: number
  compactionMode: CompactionMode
  customThreshold: number
  instructions: string
  levels: string[] | null
  picks: Record<string, string | null>
}

const fromModel = (): ModelDraft => {
  const m = model.value
  const customThreshold =
    m?.compactionThreshold && m.compactionThreshold > 0 ? m.compactionThreshold : 0
  const compactionMode: CompactionMode =
    m?.compactionMode ?? (customThreshold > 0 ? 'custom' : 'sweet')
  return {
    id: m?.id ?? '',
    name: m?.name ?? '',
    description: m?.description ?? '',
    referenceModel: m?.referenceModel ?? '',
    window: tokensInputValue(m?.contextWindow),
    // Silent probed max_output; never exposed as a form input.
    maxOutput: m?.maxOutput,
    compactionMode,
    customThreshold,
    instructions: m?.instructions ?? '',
    // A new model starts from every word gateways take; an existing one from what it has.
    levels: creating.value ? [...supersetLadder] : m?.thinkingLevels ? [...m.thinkingLevels] : null,
    // A new model's channels: channel id -> the ID typed for it, null while it takes the closest.
    picks: {} as Record<string, string | null>,
  }
}

// The model loads late, or changes elsewhere: the form follows it while nothing is typed.
const { draft, saved, dirty, error, done, hasUnsavedChanges, reset } = useSettingsDraft<ModelDraft>(
  {
    initial: fromModel,
    syncWhen: model,
    requireTruthySync: true,
    onReset: () => {
      probeStatus.value = ''
    },
  }
)
const owned = computed(() => world.value.entries.flatMap((e) => (e.provider ? [e.provider] : [])))
const target = computed(() => ({
  id: draft.value.id,
  name: draft.value.name.trim() || draft.value.id,
}))
const picksRef = computed(() => draft.value.picks)
const {
  listed,
  readList,
  pickedChannels,
  apiIdOf,
  togglePick,
  setPick,
  probeableChannels,
  probingLimits,
  probeStatus,
  probeFromChannels,
} = useModelChannelTools({
  creating,
  model,
  providers,
  owned,
  picks: picksRef,
  target,
  applyProbedLimits: (windowText, maxOutput) => {
    draft.value.window = windowText
    draft.value.maxOutput = maxOutput
  },
})

const createdId = ref('')
useUnsavedGuard(() => hasUnsavedChanges.value)
const cancel = () => {
  done.value = true
  nav.up()
}

// --- Preset resolution & derived model specs ---
const directPreset = computed(() => {
  const key = draft.value.id.trim().toLowerCase()
  if (!key) return null
  return catalog.presets.find((p) => p.id.toLowerCase() === key) ?? null
})
const referencePreset = computed(() => {
  if (directPreset.value || !draft.value.referenceModel) return null
  return catalog.presets.find((p) => p.id === draft.value.referenceModel) ?? null
})
const inheritedPreset = computed(() => directPreset.value ?? referencePreset.value)
const pureImage = computed(() => {
  if (model.value) return isPureImageModel(model.value)
  if (directPreset.value) return isPureImageModel(directPreset.value)
  return false
})
const windowPromoted = computed(
  () => creating.value && !pureImage.value && !directPreset.value && !draft.value.referenceModel
)

const onIdChange = (nextId: string) => {
  draft.value.id = nextId
  const matched = catalog.presets.find((p) => p.id.toLowerCase() === nextId.trim().toLowerCase())
  if (matched) {
    draft.value.referenceModel = ''
    if (!draft.value.window && matched.contextWindow) {
      draft.value.window = tokensInputValue(matched.contextWindow)
    }
  }
}

const onSelectReference = (presetId: string) => {
  draft.value.referenceModel = presetId
  if (!presetId) {
    if (creating.value && draft.value.levels === null) {
      draft.value.levels = [...supersetLadder]
    }
    return
  }
  const preset = catalog.presets.find((p) => p.id === presetId)
  if (!preset) return
  if (preset.contextWindow) draft.value.window = tokensInputValue(preset.contextWindow)
  if (preset.officialThinkingLevels) draft.value.levels = null
}

// --- Card immediate save (registered models) ---
const cardHeaderRef = ref<InstanceType<typeof ModelCardHeader> | null>(null)
const cardSaving = ref(false)
const cardSaveError = ref('')

const onSaveCard = async (payload: { name: string; description: string }) => {
  const m = model.value
  if (!m) return
  cardSaving.value = true
  cardSaveError.value = ''
  try {
    const updated = await catalog.updateModel(m.id, {
      name: payload.name,
      description: payload.description,
    })
    draft.value.name = updated.name
    draft.value.description = updated.description
    // Keep any other unsaved edits intact while marking card fields as saved.
    const snapshot = JSON.parse(saved.value) as ModelDraft
    snapshot.name = updated.name
    snapshot.description = updated.description
    saved.value = JSON.stringify(snapshot)
    cardHeaderRef.value?.finishEdit()
  } catch (err) {
    cardSaveError.value = errorText(t('settings.models.saveFailed'), err)
  } finally {
    cardSaving.value = false
  }
}

// --- Official thinking ladder & official instructions template ---
const defaultInstructionsTemplate = computed(
  () =>
    catalog.presets.find(
      (p) => p.officialInstructionsTemplateDefault && p.officialInstructionsTemplate
    )?.officialInstructionsTemplate ?? ''
)
const referenceChanged = computed(
  () => !creating.value && draft.value.referenceModel !== (model.value?.referenceModel ?? '')
)

const official = computed(() => {
  if (creating.value || referenceChanged.value) {
    return inheritedPreset.value?.officialThinkingLevels ?? null
  }
  return (
    model.value?.officialThinkingLevels ?? inheritedPreset.value?.officialThinkingLevels ?? null
  )
})

const officialTemplate = computed(() => {
  if (!creating.value && !referenceChanged.value && model.value?.officialInstructionsTemplate) {
    return model.value.officialInstructionsTemplate
  }
  return inheritedPreset.value?.officialInstructionsTemplate ?? defaultInstructionsTemplate.value
})

// --- Context window & compaction thresholds ---
const windowTokens = computed(() => parseWindow(draft.value.window))
const windowInvalid = computed(() => windowTokens.value === null)
const validWindow = computed(() =>
  typeof windowTokens.value === 'number' && windowTokens.value > 0 ? windowTokens.value : undefined
)
const presetWindow = computed(() => inheritedPreset.value?.contextWindow)

const matchesStoredSpec = computed(
  () =>
    !creating.value &&
    !!model.value &&
    validWindow.value === model.value.contextWindow &&
    !referenceChanged.value &&
    draft.value.maxOutput === model.value.maxOutput
)

const sweetTokens = computed(() => {
  if (
    matchesStoredSpec.value &&
    typeof model.value?.sweetCompactionThreshold === 'number' &&
    model.value.sweetCompactionThreshold > 0
  ) {
    return model.value.sweetCompactionThreshold
  }
  return sweetCompactionThreshold(
    validWindow.value,
    draft.value.maxOutput,
    inheritedPreset.value?.contextWindow,
    inheritedPreset.value?.sweetSpot
  )
})

const fullTokens = computed(() => {
  if (
    matchesStoredSpec.value &&
    typeof model.value?.fullCompactionThreshold === 'number' &&
    model.value.fullCompactionThreshold > 0
  ) {
    return model.value.fullCompactionThreshold
  }
  return fullCompactionThreshold(validWindow.value, draft.value.maxOutput)
})

const onCompactionModeChange = (mode: CompactionMode) => {
  draft.value.compactionMode = mode
  if (mode === 'custom' && draft.value.customThreshold <= 0) {
    draft.value.customThreshold =
      sweetTokens.value ||
      autoCompactionThreshold(validWindow.value, draft.value.maxOutput) ||
      160_000
  }
}

const customProblem = computed(() =>
  pureImage.value
    ? ''
    : compactionThresholdProblem(
        draft.value.compactionMode,
        draft.value.customThreshold,
        validWindow.value
      )
)

// --- Validation & save ---
const idProblem = computed(() =>
  creating.value && !createdId.value ? modelIdProblem(draft.value.id, catalog.models) : ''
)
const advSectionRef = ref<InstanceType<typeof ModelAdvancedSection> | null>(null)
const blocker = computed(() => {
  if (creating.value && !draft.value.id) return t('settings.models.blockerNeedId')
  if (windowPromoted.value && !validWindow.value) return t('settings.models.blockerNeedWindow')
  if (
    idProblem.value ||
    windowInvalid.value ||
    customProblem.value ||
    !(advSectionRef.value?.valid() ?? true)
  )
    return t('settings.models.blockerFixHighlighted')
  if (pickedChannels.value.some((p) => channelIdProblem(p, apiIdOf(p))))
    return t('settings.models.blockerFixChannelIds')
  return ''
})

const saving = ref(false)
const save = () => (creating.value ? create() : update())

const compactionThresholdForSave = (): number =>
  draft.value.compactionMode === 'custom' ? draft.value.customThreshold : 0

const update = async () => {
  const m = model.value
  if (!m) return
  saving.value = true
  try {
    const levels = draft.value.levels
    const sendMaxOutput = draft.value.maxOutput !== m.maxOutput
    await catalog.updateModel(m.id, {
      name: draft.value.name.trim() || draft.value.id,
      description: draft.value.description,
      ...(pureImage.value
        ? {}
        : {
            contextWindow: validWindow.value ?? 0,
            ...(sendMaxOutput ? { maxOutput: draft.value.maxOutput ?? 0 } : {}),
            compactionMode: draft.value.compactionMode,
            compactionThreshold: compactionThresholdForSave(),
            referenceModel: directPreset.value ? '' : draft.value.referenceModel,
            instructions: draft.value.instructions.trim(),
          }),
      ...(sameLadder(levels, m.thinkingLevels) ? {} : { thinkingLevels: levels }),
    })
    reset()
  } catch (err) {
    error.value = errorText(t('settings.models.saveFailed'), err)
  } finally {
    saving.value = false
  }
}

const boundTo = new Set<string>()
const create = async () => {
  const d = draft.value
  saving.value = true
  try {
    if (!createdId.value) {
      await catalog.addModel(d.id, {
        name: d.name.trim() || d.id,
        description: d.description,
        ...(pureImage.value
          ? {}
          : {
              contextWindow: validWindow.value,
              ...(d.maxOutput ? { maxOutput: d.maxOutput } : {}),
              compactionMode: d.compactionMode,
              compactionThreshold: compactionThresholdForSave(),
              ...(!directPreset.value && d.referenceModel
                ? { referenceModel: d.referenceModel }
                : {}),
              ...(d.instructions.trim() ? { instructions: d.instructions.trim() } : {}),
            }),
        thinkingLevels: d.levels,
      })
      createdId.value = d.id
    }
  } catch (err) {
    saving.value = false
    return (error.value = errorText(t('settings.models.addFailed'), err))
  }
  const failed: string[] = []
  for (const p of pickedChannels.value) {
    if (boundTo.has(p.id)) continue
    try {
      await providerStore.attach(p.id, apiIdOf(p), d.id)
      boundTo.add(p.id)
    } catch {
      failed.push(p.name)
    }
  }
  saving.value = false
  if (failed.length) {
    error.value = t('settings.models.addedPartialFailed', {
      names: failed.join(t('common.listSep')),
    })
    return
  }
  done.value = true
  markCreated(createdId.value)
  nav.up()
}

const problem = computed(() => (props.id ? sendProblem(world.value, props.id) : ''))

// --- Delete: its channel IDs stay, unlinked ---
const removeError = ref('')
const remove = async () => {
  const m = model.value
  if (!m) return
  const channels = providerStore.providers.filter((p) => p.bindings.some((b) => b.modelId === m.id))
  const users = agents.value.filter((a) => a.model === m.id)
  const parts: string[] = []
  if (channels.length)
    parts.push(t('settings.models.deleteDetailChannels', { count: channels.length }))
  if (users.length)
    parts.push(
      t('settings.models.deleteDetailAgents', {
        names: users.map((a) => a.name).join(t('common.listSep')),
      })
    )
  const ok = await confirmAction({
    title: t('settings.models.deleteConfirmTitle', { name: m.name }),
    body: parts.length
      ? t('settings.models.deleteDetailSuffix', {
          details: parts.join(t('settings.models.deleteJoinSep')),
        })
      : t('settings.models.deleteDetailUnused'),
    confirm: t('settings.models.deleteButton'),
    danger: true,
  })
  if (!ok) return
  removeError.value = ''
  done.value = true
  try {
    await catalog.removeModel(m.id)
    await providerStore.loadFromApi()
    nav.up()
  } catch (err) {
    done.value = false
    removeError.value = errorText(t('settings.models.deleteFailed'), err)
  }
}
</script>
