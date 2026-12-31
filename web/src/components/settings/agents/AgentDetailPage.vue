<template>
  <div v-if="creating || agent" class="ms-body">
    <div class="ms-hero">
      <AgentAvatar :model-id="draft.model || undefined" size="lg" class="ms-avatar-hero" />
      <div class="min-w-0 flex-1">
        <div class="ms-row-title">
          <span>{{ draft.name.trim() || t('settings.agents.newAgentFallback') }}</span>
        </div>
        <div class="ms-row-sub">
          <span>{{ heroLine }}</span>
        </div>
      </div>
    </div>

    <section class="ms-group" aria-labelledby="agent-basic">
      <div class="ms-group-head">
        <h3 id="agent-basic" class="ms-group-title">{{ t('settings.agents.basicSection') }}</h3>
      </div>
      <div class="ms-fields">
        <label class="ms-field">
          <span class="ms-label">{{ t('settings.agents.nameLabel') }}</span>
          <input
            v-model="draft.name"
            class="ms-input surface-input"
            type="text"
            autocomplete="off"
            :placeholder="t('settings.agents.namePlaceholder')"
            :aria-invalid="!!nameError || undefined"
          />
          <p v-if="nameError" class="ms-error">{{ nameError }}</p>
        </label>
        <label class="ms-field">
          <span class="ms-label">{{ t('settings.agents.descLabel') }}</span>
          <input
            v-model="draft.description"
            class="ms-input surface-input"
            type="text"
            :placeholder="t('settings.agents.descPlaceholder')"
          />
          <p class="ms-hint">{{ t('settings.agents.descHint') }}</p>
        </label>
      </div>
    </section>

    <section class="ms-group" aria-labelledby="agent-model">
      <!-- The row picks another model; the link opens the chosen one's own page. -->
      <div class="ms-group-head">
        <h3 id="agent-model" class="ms-group-title">{{ t('settings.agents.modelSection') }}</h3>
        <button
          v-if="chosen"
          type="button"
          class="ms-link"
          data-testid="agent-model-settings"
          @click="openModel"
        >
          {{ t('settings.agents.modelSettings') }}
        </button>
      </div>
      <div class="ms-rows">
        <button type="button" class="ms-row" aria-haspopup="dialog" @click="picking = true">
          <AgentAvatar :model-id="draft.model || undefined" size="lg" :mark="false" />
          <span class="ms-row-main">
            <span class="ms-row-title"
              ><span>{{
                draft.model ? modelNameOf(world, draft.model) : t('settings.agents.unselectedModel')
              }}</span></span
            >
            <span v-if="problem" class="ms-row-sub ms-warn">
              <AlertCircle :size="12" class="shrink-0" /><span>{{ problem }}</span>
            </span>
            <span v-else class="ms-row-sub"
              ><span>{{
                t('settings.agents.preferredChannel', { channel: sendable[0]?.channelName ?? '' })
              }}</span></span
            >
          </span>
          <span class="ms-row-value">{{
            draft.model ? t('settings.agents.change') : t('settings.agents.choose')
          }}</span>
          <ChevronRight :size="16" class="ms-chevron" aria-hidden="true" />
        </button>
      </div>
      <div class="ms-fields mt-3">
        <div class="ms-field">
          <span class="ms-label">{{ t('settings.agents.thinkingLabel') }}</span>
          <template v-if="chosen && ladder.length">
            <ThinkingControl
              v-model="draft.thinking"
              inline
              :supported="ladder"
              :model-name="chosen.name"
            />
            <p class="ms-hint">{{ t('settings.agents.thinkingHint') }}</p>
          </template>
          <p v-else-if="chosen" class="ms-hint">{{ t('settings.agents.thinkingNone') }}</p>
          <p v-else class="ms-hint">{{ t('settings.agents.thinkingNeedModel') }}</p>
        </div>
      </div>
    </section>

    <section class="ms-group" aria-labelledby="agent-prompt">
      <div class="ms-group-head">
        <h3 id="agent-prompt" class="ms-group-title">
          {{ t('settings.agents.systemPromptSection') }}
        </h3>
        <span class="text-xs tabular-nums text-ink-3">{{
          t('settings.agents.charCount', { count: draft.system_prompt.length })
        }}</span>
      </div>
      <div class="px-2">
        <textarea
          v-model="draft.system_prompt"
          class="ms-input surface-input !min-h-44 !p-3"
          rows="8"
          aria-labelledby="agent-prompt"
          :placeholder="t('settings.agents.systemPromptPlaceholder')"
        ></textarea>
      </div>
    </section>

    <section class="ms-group" aria-labelledby="agent-tools">
      <div class="ms-group-head">
        <h3 id="agent-tools" class="ms-group-title tabular-nums">
          {{
            t('settings.agents.toolsTitle', {
              selected: toolsChosen,
              total: registryTools.length,
            })
          }}
        </h3>
        <button v-if="registryTools.length" type="button" class="ms-link" @click="toggleAllTools">
          {{ allTools ? t('settings.agents.deselectAll') : t('settings.agents.selectAll') }}
        </button>
      </div>
      <div
        v-if="registryTools.length"
        class="agent-tools"
        role="group"
        aria-labelledby="agent-tools"
      >
        <button
          v-for="tool in registryTools"
          :key="tool"
          type="button"
          role="checkbox"
          class="ms-row ms-row-single"
          :aria-checked="draft.tools.includes(tool)"
          @click="toggle(draft.tools, tool)"
        >
          <span class="ms-check" :data-on="draft.tools.includes(tool)" aria-hidden="true"
            ><Check v-if="draft.tools.includes(tool)" :size="12"
          /></span>
          <span class="ms-row-main truncate font-mono text-code text-ink">{{ tool }}</span>
        </button>
      </div>
      <p v-else class="ms-group-note">{{ t('settings.agents.noTools') }}</p>
      <div
        v-if="draft.image_model"
        data-testid="agent-legacy-image-model"
        class="mt-2 flex items-center justify-between gap-3 rounded-lg bg-fill-1 px-3 py-2 text-xs text-ink-2"
      >
        <span class="min-w-0 truncate">
          {{
            t('settings.agents.legacyImageModel', {
              name: modelNameOf(world, draft.image_model),
            })
          }}
        </span>
        <button
          type="button"
          class="ms-link shrink-0"
          data-testid="clear-legacy-image-model"
          @click="draft.image_model = ''"
        >
          {{ t('settings.agents.useGlobalDefault') }}
        </button>
      </div>
    </section>

    <section class="ms-group" aria-labelledby="agent-skills">
      <div class="ms-group-head">
        <h3 id="agent-skills" class="ms-group-title tabular-nums">
          {{
            t('settings.agents.skillsTitle', {
              selected: skillsChosen,
              total: registrySkills.length,
            })
          }}
        </h3>
      </div>
      <div v-if="registrySkills.length" class="ms-rows" role="group" aria-labelledby="agent-skills">
        <button
          v-for="skill in registrySkills"
          :key="skill.name"
          type="button"
          role="checkbox"
          class="ms-row"
          :aria-checked="draft.skills.includes(skill.name)"
          @click="toggle(draft.skills, skill.name)"
        >
          <span class="ms-check" :data-on="draft.skills.includes(skill.name)" aria-hidden="true"
            ><Check v-if="draft.skills.includes(skill.name)" :size="12"
          /></span>
          <span class="ms-row-main">
            <span class="ms-row-title"
              ><span class="font-mono text-code">{{ skill.name }}</span></span
            >
            <span v-if="skill.description" class="ms-row-sub"
              ><span>{{ skill.description }}</span></span
            >
          </span>
        </button>
      </div>
      <p class="ms-group-note">
        {{
          registrySkills.length ? t('settings.agents.skillsNote') : t('settings.agents.noSkills')
        }}
      </p>
    </section>

    <!-- Veiled in place, never removed: a Chat preset, memory off for the user or for the
         deployment. The choice stays as it was and is saved with the rest. -->
    <section
      class="ms-group"
      aria-labelledby="agent-memory"
      data-testid="agent-memory"
      :data-veiled="memoryVeil || undefined"
    >
      <div class="ms-group-head">
        <h3 id="agent-memory" class="ms-group-title tabular-nums">{{ memoryTitle }}</h3>
      </div>
      <div
        v-if="memoryRows.length"
        class="ms-rows"
        role="group"
        aria-labelledby="agent-memory"
        aria-describedby="agent-memory-note"
      >
        <button
          v-for="row in memoryRows"
          :key="row.name"
          type="button"
          role="checkbox"
          class="ms-row"
          :class="(memoryLocked || row.missing) && 'ms-row-dim'"
          :aria-checked="draft.memory_sections.includes(row.name)"
          :aria-disabled="memoryLocked || undefined"
          :data-unavailable="memoryLocked || undefined"
          @click="!memoryLocked && toggle(draft.memory_sections, row.name)"
        >
          <span
            class="ms-check"
            :data-on="draft.memory_sections.includes(row.name)"
            aria-hidden="true"
            ><Check v-if="draft.memory_sections.includes(row.name)" :size="12"
          /></span>
          <span class="ms-row-main">
            <span class="ms-row-title"
              ><span class="font-mono text-code">{{ row.name }}</span></span
            >
            <span v-if="row.missing" class="ms-row-sub"
              ><span>{{ t('settings.agents.memoryMissing') }}</span></span
            >
            <span v-else-if="row.description" class="ms-row-sub"
              ><span>{{ row.description }}</span></span
            >
          </span>
        </button>
      </div>
      <!-- The note and the memory-off note share one cell, the hidden one keeping its
           room: the switch turned elsewhere must move nothing below. -->
      <p id="agent-memory-note" class="ms-group-note grid">
        <span class="col-start-1 row-start-1" :style="memoryOff ? hidden : undefined">{{
          memoryNote
        }}</span>
        <span
          v-if="!fixedVeil"
          class="col-start-1 row-start-1"
          :style="memoryOff ? undefined : hidden"
          >{{ t('settings.agents.memoryOff') }}</span
        >
      </p>
    </section>

    <!-- Veiled in place, never removed: a Chat preset or a deployment without sandboxes.
         The stored choice stays intact and is saved with the rest. -->
    <section
      class="ms-group"
      aria-labelledby="agent-env-policy"
      data-testid="agent-env-policy"
      :data-veiled="envPolicyVeil || undefined"
    >
      <div class="ms-group-head">
        <h3 id="agent-env-policy" class="ms-group-title">
          {{ t('settings.agents.envPolicySection') }}
        </h3>
      </div>
      <div class="ms-rows">
        <div
          class="ms-row justify-between gap-4"
          :class="envPolicyLocked && 'ms-row-dim'"
          :data-unavailable="envPolicyLocked || undefined"
        >
          <div class="min-w-0">
            <span class="text-sm text-ink">{{ t('settings.agents.defaultLockTitle') }}</span>
            <p class="mt-1 max-w-md text-xs text-ink-2">
              {{ t('settings.agents.defaultLockDesc') }}
            </p>
          </div>
          <button
            type="button"
            role="switch"
            class="ui-switch shrink-0"
            data-testid="agent-default-lock-switch"
            :aria-checked="draft.envPolicy === 'isolated'"
            :aria-disabled="envPolicyLocked || undefined"
            :aria-label="t('settings.agents.defaultLockTitle')"
            :aria-describedby="envPolicyNote ? 'agent-env-policy-note' : undefined"
            @click="toggleDefaultLock"
          />
        </div>
      </div>
      <p v-if="envPolicyNote" id="agent-env-policy-note" class="ms-group-note">
        {{ envPolicyNote }}
      </p>
    </section>

    <section v-if="agent" class="ms-group">
      <p v-if="removeError" role="alert" class="ms-error mx-2 mb-2">{{ removeError }}</p>
      <button type="button" class="ms-btn ms-btn-lg ms-btn-danger" @click="remove">
        <Trash2 :size="16" />{{ t('settings.agents.deleteButton') }}
      </button>
    </section>

    <SaveBar
      :shown="creating || dirty"
      :label="creating ? t('settings.agents.addAgent') : t('settings.agents.unsavedLabel')"
      :message="blocker || (creating ? '' : t('settings.agents.unsavedMessage'))"
      :error="error"
      :save-label="creating ? t('settings.agents.addAction') : t('settings.agents.saveAction')"
      :cancel-label="
        creating ? t('settings.agents.cancelAction') : t('settings.agents.discardAction')
      "
      :disabled="!!blocker || saving"
      @save="save"
      @cancel="creating ? cancel() : reset()"
    />
    <ModelPickerSheet
      v-model="draft.model"
      :open="picking"
      :world="world"
      :filter="isAgentPrimaryModel"
      @close="closePicker"
    />
  </div>

  <div v-else class="ms-body">
    <p class="px-3 py-8 text-center text-sm text-ink-3">
      {{
        isLoading || !loaded ? t('settings.agents.loading') : t('settings.agents.notFoundOrDeleted')
      }}
    </p>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { storeToRefs } from 'pinia'
import { useRouter } from 'vue-router'
import { AlertCircle, Check, ChevronRight, Trash2 } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import AgentAvatar from '@/shared/ui/AgentAvatar.vue'
import ThinkingControl from '@/components/chat/agent/ThinkingControl.vue'
import {
  agentConflictMessage,
  fetchMemorySections,
  useAgentManagement,
  useAgentStore,
  type MemorySection,
} from '@/features/agent'
import { ladderOf, type CatalogModel } from '@/features/provider'
import { supportsAgentTools } from '@/shared/models/imageCapabilities'
import { settingsLocation } from '@/shared/composables/useDestinationNav'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { sendProblem, sendableRoutes } from '@/features/settings/models/modelRules'
import {
  agentSummary,
  draftOf,
  memoryRowsOf,
  modelNameOf,
  nameProblem,
  requestOf,
} from '@/features/settings/agents/agentRules'
import { useSettingsDraft } from '@/features/settings/useSettingsDraft'
import SaveBar from '../ui/SaveBar.vue'
import { confirmAction } from '../ui/confirm'
import { markCreated } from '../ui/useJustCreated'
import { useSettingsNav } from '../useSettingsNav'
import { useUnsavedGuard } from '../useUnsavedGuard'
import { errorText } from '../errorText'
import { useFreshModelWorld } from '../models/useFreshModelWorld'
import ModelPickerSheet from './ModelPickerSheet.vue'

const props = defineProps<{ id?: string }>()
const creating = computed(() => !props.id)

const { t } = useI18n()
const nav = useSettingsNav()
const router = useRouter()
const store = useAgentStore()
const {
  agents,
  isLoading,
  registryTools,
  registrySkills,
  loadAgents,
  loadRegistry,
  addAgent,
  editAgent,
  removeAgent,
} = useAgentManagement()
const world = useFreshModelWorld()
const agent = computed(() => agents.value.find((a) => a.id === props.id))

// The model picker. A link opens it by address (<id>/model), kept while it is open;
// closing it returns to the Agent's own address.
const picking = ref(false)
const isAgentPrimaryModel = (m: CatalogModel) => supportsAgentTools(m) || m.id === draft.value.model
watch(
  () => nav.sheet.value[0] === 'model',
  (asked) => {
    if (asked) picking.value = true
  },
  { immediate: true }
)
const closePicker = () => {
  picking.value = false
  nav.closeSheet()
}
const loaded = ref(false)
// The memory sections to choose from: undefined until known (or when they could not be
// read, which memorySectionsFailed says), null when the deployment runs without memory.
const memorySections = ref<MemorySection[] | null>()
const memorySectionsFailed = ref(false)
const capabilities = useCapabilitiesStore()
const loadMemorySections = async () => {
  await capabilities.load()
  // Without the deployment's answer, memory off cannot be told from a list not read.
  if (!capabilities.loaded) {
    memorySectionsFailed.value = true
    return
  }
  if (!capabilities.memory) {
    memorySections.value = null
    return
  }
  try {
    memorySections.value = await fetchMemorySections()
  } catch (err) {
    memorySectionsFailed.value = true
    console.error('Failed to load memory sections:', err)
  }
}
onMounted(async () => {
  void loadMemorySections()
  await Promise.all([loadAgents(), loadRegistry()])
  loaded.value = true
})

// --- The form: every field waits for the save bar ---
const fromAgent = () => draftOf(world.value, agent.value, store.defaultConfig)
const baseVersion = ref<number | null>(agent.value?.version ?? null)
const baseMode = ref<'agent' | 'chat'>(agent.value?.mode ?? 'agent')
// The agent, the defaults or the model list load late, or change elsewhere: the form
// follows them while nothing is typed. When dirty, baseVersion stays locked so saving
// against a newer server version triggers 409 conflict instead of overwriting.
const { draft, dirty, error, done, hasUnsavedChanges, reset } = useSettingsDraft({
  initial: fromAgent,
  syncWhen: () => [JSON.stringify(fromAgent()), agent.value?.version, agent.value?.mode] as const,
  onReset: () => {
    const current = agent.value
    baseVersion.value = current?.version ?? null
    baseMode.value = current?.mode ?? 'agent'
  },
})
useUnsavedGuard(() => hasUnsavedChanges.value)
// 取消 on a new item is the choice to leave: nothing is asked.
const cancel = () => {
  done.value = true
  nav.up()
}

const chosen = computed(() => world.value.catalog.find((m) => m.id === draft.value.model))
const openModel = () => router.push(settingsLocation('models', draft.value.model))
const ladder = computed(() => (chosen.value ? ladderOf(chosen.value) : []))
const problem = computed(() =>
  draft.value.model
    ? sendProblem(world.value, draft.value.model)
    : t('settings.agents.noModelSelected')
)
const sendable = computed(() => sendableRoutes(world.value, draft.value.model))

const heroLine = computed(() => {
  const d = draft.value
  const line = agentSummary(world.value, d)
  return d.skills.length
    ? t('settings.agents.skillCountSuffix', { summary: line, count: d.skills.length })
    : line
})

// Counted against what the server offers now: a tool it no longer has is not one chosen.
const toolsChosen = computed(
  () => registryTools.value.filter((t) => draft.value.tools.includes(t)).length
)
const skillsChosen = computed(
  () => registrySkills.value.filter((s) => draft.value.skills.includes(s.name)).length
)
const allTools = computed(() => toolsChosen.value === registryTools.value.length)
const toggleAllTools = () => {
  draft.value.tools = allTools.value ? [] : [...registryTools.value]
}
const toggle = (list: string[], item: string) => {
  const at = list.indexOf(item)
  if (at >= 0) list.splice(at, 1)
  else list.push(item)
}

// --- Memory sections: chosen ones load their summaries when a conversation starts ---
// The switch is the user's, kept live by the preference store; read here if not yet read.
const preferences = usePreferenceStore()
const { memoryEnabled, memoryLoaded } = storeToRefs(preferences)
if (!memoryLoaded.value) void preferences.reloadPreferenceTopic('memory')
const memoryRows = computed(() => memoryRowsOf(memorySections.value, draft.value.memory_sections))
// Counted against the sections there are now, like the skills; while the list is unknown,
// no count is given.
const memoryTitle = computed(() => {
  const listed = memorySections.value
  if (!listed) return t('settings.agents.memorySection')
  const chosen = listed.filter((s) => draft.value.memory_sections.includes(s.name)).length
  return t('settings.agents.memorySectionCount', { selected: chosen, total: listed.length })
})
// Veils that hold for this page as it is; the user's switch can turn while it is open.
const fixedVeil = computed(() => {
  if (baseMode.value === 'chat') return 'chat'
  if (memorySections.value === null) return 'deployment'
  return ''
})
const memoryOff = computed(() => !fixedVeil.value && memoryLoaded.value && !memoryEnabled.value)
const memoryVeil = computed(() => fixedVeil.value || (memoryOff.value ? 'user' : ''))
// Until the user's switch and the section list are both known (or when either could not be
// read), the rows hold still: a click could drop a choice the page cannot show again.
const memoryLocked = computed(
  () => !!memoryVeil.value || !memoryLoaded.value || memorySections.value === undefined
)
const hasFileTools = computed(() => draft.value.tools.some((t) => t === 'runner' || t === 'fs'))
const memoryNote = computed(() => {
  if (fixedVeil.value === 'chat') return t('settings.agents.memoryNoteChat')
  if (fixedVeil.value === 'deployment') return t('settings.agents.memoryNoteDeployment')
  if (memorySectionsFailed.value) return t('settings.agents.memoryNoteFailed')
  if (memorySections.value?.length === 0) return t('settings.agents.memoryNoteEmpty')
  return hasFileTools.value
    ? t('settings.agents.memoryNoteLoadsOnDemand')
    : t('settings.agents.memoryNoteLoads')
})
const hidden = { visibility: 'hidden' } as const

// --- Execution environment default lock ---
const envPolicyVeil = computed(() => {
  if (baseMode.value === 'chat') return 'chat'
  if (capabilities.loaded && capabilities.sandboxes.length === 0) return 'deployment'
  return ''
})
const envPolicyLocked = computed(() => !!envPolicyVeil.value || !capabilities.loaded)
const envPolicyNote = computed(() => {
  if (envPolicyVeil.value === 'chat') return t('settings.agents.envPolicyChat')
  if (envPolicyVeil.value === 'deployment') return t('settings.agents.envPolicyDeployment')
  if (!capabilities.loaded) return t('settings.agents.envPolicyLoading')
  return ''
})
const toggleDefaultLock = () => {
  if (envPolicyLocked.value) return
  draft.value.envPolicy = draft.value.envPolicy === 'isolated' ? 'default' : 'isolated'
}

// --- Saving ---
const nameIssue = computed(() => nameProblem(draft.value.name, agents.value, props.id))
// An empty name is said by the save bar; a taken one where it is typed.
const nameError = computed(() => (draft.value.name.trim() ? nameIssue.value : ''))
// A model the list does not have (deleted) cannot be saved; while the list loads, it may.
const modelMissing = computed(
  () => !draft.value.model || (world.value.catalog.length > 0 && !chosen.value)
)
// What keeps it from being saved, said where the disabled button is.
const blocker = computed(() => {
  if (!draft.value.name.trim())
    return creating.value
      ? t('settings.agents.blockerNeedNameCreate')
      : t('settings.agents.blockerNeedName')
  if (nameIssue.value) return nameIssue.value
  if (modelMissing.value) return t('settings.agents.blockerNeedModel')
  return ''
})

const saving = ref(false)
const save = async () => {
  saving.value = true
  error.value = ''
  try {
    const req = requestOf(draft.value)
    if (creating.value) {
      const created = await addAgent(req)
      done.value = true
      markCreated(created.id)
      nav.up()
    } else {
      if (baseVersion.value === null || !props.id) {
        error.value = t('settings.agents.versionMissing')
        return
      }
      await editAgent(props.id, { ...req, version: baseVersion.value, mode: baseMode.value })
      reset()
    }
  } catch (err) {
    done.value = false
    error.value =
      agentConflictMessage(err) ??
      errorText(
        creating.value ? t('settings.agents.addFailed') : t('settings.agents.saveFailed'),
        err
      )
  } finally {
    saving.value = false
  }
}

// --- Delete ---
const removeError = ref('')
const remove = async () => {
  const a = agent.value
  if (!a) return
  const version = a.version
  const ok = await confirmAction({
    title: t('settings.agents.deleteConfirmTitle', { name: a.name }),
    body: t('settings.agents.deleteConfirmBody'),
    confirm: t('settings.agents.deleteButton'),
    danger: true,
  })
  if (!ok) return
  removeError.value = ''
  done.value = true
  try {
    await removeAgent(a.id, version)
    nav.up()
  } catch (err) {
    done.value = false
    removeError.value = errorText(t('settings.agents.deleteFailed'), err)
  }
}
</script>

<style scoped>
.agent-tools {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(180px, 1fr));
  gap: 2px 8px;
}
</style>
