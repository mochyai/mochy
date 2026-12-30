<template>
  <!-- A known channel opened by a link before the list is in, or one the server no longer lists. -->
  <div v-if="presetId && !preset" class="ms-body">
    <p class="px-3 py-8 text-center text-sm text-ink-3">
      <template v-if="presetsLoading">{{ t('settings.channels.missingLoading') }}</template>
      <template v-else>
        {{ t('settings.channels.presetNotFound') }}
        <button type="button" class="ms-link" @click="nav.up()">
          {{ t('settings.channels.chooseAnotherChannel') }}
        </button>
      </template>
    </p>
  </div>
  <div v-else class="ms-body">
    <!-- Two steps of one form, either open at any time: the channel is created at the end. -->
    <nav ref="stepsEl" class="ms-steps" :aria-label="t('settings.channels.newStepsAria')">
      <ol>
        <li v-for="(label, i) in steps" :key="i">
          <button
            type="button"
            class="ms-step"
            :data-state="stateOf(i) || undefined"
            :aria-current="step === i ? 'step' : undefined"
            @click="step = i"
          >
            <!-- The step open shows its number; the other one, done or what blocks it. -->
            <span class="ms-step-dot" aria-hidden="true">
              <Check v-if="step !== i && stateOf(i) === 'done'" :size="12" />
              <AlertCircle v-else-if="step !== i && stateOf(i) === 'problem'" :size="13" />
              <template v-else>{{ i + 1 }}</template>
            </span>
            <span
              ><span class="sr-only">{{
                t('settings.channels.stepIndexSr', { index: i + 1 })
              }}</span
              >{{ label
              }}<span v-if="stateOf(i)" class="sr-only">{{
                t('settings.channels.stepStateSr', { state: stateLabel(stateOf(i)) })
              }}</span></span
            >
          </button>
        </li>
      </ol>
    </nav>

    <template v-if="step === 0">
      <div v-if="preset" class="ms-hero">
        <ChannelAvatar :name="presetDisplayName(preset)" :preset-id="preset.id" size="lg" />
        <div class="min-w-0 flex-1">
          <div class="ms-row-title">
            <span>{{ presetDisplayName(preset) }}</span>
          </div>
          <p class="ms-hint truncate">{{ hostName(preset.baseUrl) }}</p>
        </div>
        <button type="button" class="ms-btn ms-btn-quiet shrink-0" @click="nav.up()">
          {{ t('settings.channels.changePreset') }}
        </button>
      </div>
      <p v-else class="ms-lead">{{ t('settings.channels.customNewLead') }}</p>
      <ChannelForm
        v-model="draft"
        :has-key="false"
        :preset="preset"
        :suggest="!preset"
        @switch-preset="switchPreset"
        @base-blur="onBaseBlur"
        @formats-change="onFormatsChange"
      >
        <template #key>
          <!-- What checking the key found, and what checking it put in step 2. -->
          <p v-if="line" class="ms-probe" :data-tone="line.tone" role="status" aria-live="polite">
            <span class="ms-probe-main inline-flex min-w-0 flex-1 items-start gap-1.5">
              <Loader2
                v-if="line.tone === 'busy'"
                :size="12"
                class="mt-[3px] shrink-0 animate-spin"
              />
              <Check v-else-if="line.tone === 'ok'" :size="12" class="mt-[3px] shrink-0" />
              <AlertCircle v-else :size="12" class="mt-[3px] shrink-0" />
              <span class="min-w-0 flex-1">{{ line.text }}</span>
            </span>
            <button v-if="line.action === 'retry'" type="button" class="ms-link" @click="readNow">
              {{ t('settings.channels.retry') }}
            </button>
            <button
              v-else-if="line.action === 'machine'"
              type="button"
              class="ms-link"
              @click="sendFromMachine"
            >
              {{ t('settings.channels.switchToMachine') }}
            </button>
          </p>
          <button
            v-if="summary"
            type="button"
            class="ms-picked"
            @click="summary.own ? pickOwn() : (step = 1)"
          >
            <span class="min-w-0 flex-1 truncate">{{ summary.text }}</span>
            <span class="ms-link shrink-0">{{ summary.action }}</span>
          </button>
        </template>
      </ChannelForm>
    </template>
    <template v-else>
      <p class="ms-lead">{{ t('settings.channels.step2Lead') }}</p>
      <p
        v-if="customBalanceLine"
        class="ms-probe mx-2 -mt-3 mb-4"
        :data-tone="customBalanceLine.tone"
        role="status"
        aria-live="polite"
      >
        <span class="ms-probe-main inline-flex min-w-0 flex-1 items-start gap-1.5">
          <Check v-if="customBalanceLine.tone === 'ok'" :size="12" class="mt-[3px] shrink-0" />
          <AlertCircle v-else :size="12" class="mt-[3px] shrink-0" />
          <span class="min-w-0 flex-1">{{ customBalanceLine.text }}</span>
        </span>
      </p>
      <ChannelModelList
        ref="listEl"
        :channel="{ name: channelName(draft, t('settings.channels.thisChannel')), bindings }"
        :base-url="draft.baseUrl"
        :list="listState"
        :lists-none="listsNone"
        :add="checkByHand"
        :remove="uncheckByHand"
        @reload="readNow"
      >
        <!-- What the list needs is filled in step 1. -->
        <template #unread>
          <button type="button" class="ms-btn ms-btn-quiet" @click="step = 0">
            {{ t('settings.channels.backToStep1') }}
          </button>
        </template>
      </ChannelModelList>
    </template>

    <SaveBar
      shown
      :label="t('settings.channels.addChannel')"
      :message="message"
      :error="error"
      :save-label="direct ? t('settings.channels.add') : t('settings.channels.nextStep')"
      :cancel-label="t('settings.ui.cancel')"
      :disabled="disabled"
      @save="direct ? create() : (step = 1)"
      @cancel="cancel"
    >
      <!-- Blocked by a field of step 1: the way back to it, next to the reason. -->
      <template v-if="step === 1 && blocker && !error" #message>
        <!-- Padded so the message box, which clips, holds the link's whole hit area. -->
        <span class="flex min-w-0 items-center gap-2 py-1.5">
          <span class="truncate">{{ blocker }}</span>
          <button type="button" class="ms-link shrink-0" @click="step = 0">
            {{ t('settings.channels.backToStep1') }}
          </button>
        </span>
      </template>
    </SaveBar>
  </div>
</template>

<script lang="ts">
import { onAccountReset } from '@/shared/lib/accountReset'

// A key typed for one known channel that looks like another's goes with the user to that
// channel's page, kept in memory only, never in the address.
let handedKey = ''
onAccountReset(() => {
  handedKey = ''
})
</script>

<script setup lang="ts">
import { computed, nextTick, onScopeDispose, onUnmounted, ref, watch } from 'vue'
import { debounce } from '@/shared/lib/debounce'
import { useRouter } from 'vue-router'
import { t } from '@/shared/i18n'
import { AlertCircle, Check, Loader2 } from '@/shared/icons'
import {
  bindingKey,
  bindingRef,
  useModelCatalogStore,
  useProviderStore,
  useRemoteModels,
  type BindingRef,
  type ChannelPreset,
  type ProbeTarget,
  type Provider,
} from '@/features/provider'
import { modelRequestState, useMachineStore } from '@/features/machines'
import { settingsLocation } from '@/shared/composables/useDestinationNav'
import ChannelAvatar from '../ui/ChannelAvatar.vue'
import SaveBar from '../ui/SaveBar.vue'
import { markAdded, markCreated } from '../ui/useJustCreated'
import { useSettingsNav } from '../useSettingsNav'
import { useSettingsDraft } from '@/features/settings/useSettingsDraft'
import { useUnsavedGuard } from '../useUnsavedGuard'
import { errorText } from '../errorText'
import ChannelForm from './ChannelForm.vue'
import ChannelModelList from './ChannelModelList.vue'
import {
  autoSelect,
  balanceLow,
  balanceSegment,
  channelName,
  draftOf,
  draftProblem,
  hostName,
  inferKeyFormat,
  isLoopbackUrl,
  keptEndpoints,
  keptRoutingPolicy,
  normalizeCustomBaseUrl,
  preferredMachine,
  presetChannelName,
  probeLine,
  tNamed,
  urlHost,
  type Attachment,
  type ChannelDraft,
} from '@/features/settings/channels/channelRules'
import { presetDisplayName } from '@/features/settings/channels/presetDisplay'

/** presetId: a known channel's page; none: 其他服务, every field typed. */
const props = defineProps<{ presetId?: string }>()

const nav = useSettingsNav()
const router = useRouter()
const store = useProviderStore()
const catalog = useModelCatalogStore()
const machineStore = useMachineStore()

void store.loadPresets()
void store.fetchRoutingPolicy()
const preset = computed(() => store.presetOf(props.presetId))
const presetsLoading = computed(() => ['idle', 'loading'].includes(store.presetsState))

const steps = computed(() => [t('settings.channels.step1Title'), t('settings.channels.step2Title')])
const step = ref(0)
const stepsEl = ref<HTMLElement | null>(null)
watch(step, () => nextTick(() => stepsEl.value?.scrollIntoView({ block: 'nearest' })))

const blank = (): ChannelDraft => ({
  name: '',
  baseUrl: '',
  apiKey: '',
  formats: [store.requestFormats[0] ?? 'openai'],
  endpoints: {},
  executionMode: 'server',
  machineId: '',
  routingPolicy: {},
})
// The models checked: kept here, saved with the channel. An ID checked again (an unlinked
// one added by hand) takes its new model.
const bindings = ref<BindingRef[]>([])
const addDraftBinding = ({ apiId, modelId }: Attachment) => {
  removeDraftBinding(apiId)
  bindings.value.push(bindingRef(apiId, modelId))
}
const removeDraftBinding = (key: string) => {
  bindings.value = bindings.value.filter((b) => bindingKey(b) !== key)
}

// Anything typed or checked is lost by leaving without adding; ask first. A key brought
// from another channel's page counts as typed.
const { draft, done, hasUnsavedChanges, markClean } = useSettingsDraft<ChannelDraft>({
  initial: blank,
  serialize: (d) => JSON.stringify([d, bindings.value]),
  clearErrorOnEdit: false,
})
// A known channel's page starts from its settings, named after it (numbered when the name
// is taken), once it is known.
const start = (p: ChannelPreset) => {
  const taken = store.providers.map((x) => x.name)
  draft.value = draftOf(p, presetChannelName(p, taken))
  markClean()
  draft.value.apiKey = handedKey
  handedKey = ''
}
if (preset.value) start(preset.value)
else if (props.presetId) {
  const stop = watch(preset, (p) => {
    if (!p) return
    stop()
    start(p)
  })
}
useUnsavedGuard(() => hasUnsavedChanges.value)
// 取消 on a new item is the choice to leave: nothing is asked.
const cancel = () => {
  done.value = true
  nav.up()
}
// The key looks like another known channel's: its page, the key along, in this one's place.
let handingOff = false
const switchPreset = (p: ChannelPreset) => {
  if (handingOff) return
  handedKey = draft.value.apiKey
  handingOff = true
  done.value = true
  const abortHandoff = () => {
    handingOff = false
    handedKey = ''
    done.value = false
  }
  void router.replace(settingsLocation('channels', 'new', p.id)).then((failure) => {
    if (failure) abortHandoff()
  }, abortHandoff)
}
onUnmounted(() => {
  if (!handingOff) handedKey = ''
})

// --- Local format inference for custom channels (stops once the user picks formats) ---
const formatsTouched = ref(false)
const onFormatsChange = () => {
  formatsTouched.value = true
}
const defaultCustomFormat = () => store.requestFormats[0] ?? 'openai'
let normalizedBaseTo = ''
const normalizeDraftBase = () => {
  if (preset.value || formatsTouched.value) return
  const norm = normalizeCustomBaseUrl(draft.value.baseUrl)
  if (norm.baseUrl !== draft.value.baseUrl) {
    normalizedBaseTo = norm.baseUrl
    draft.value.baseUrl = norm.baseUrl
  }
  if (norm.formats?.length) {
    draft.value.formats = [...norm.formats]
    draft.value.endpoints = {}
  }
}
const onBaseBlur = () => {
  normalizeDraftBase()
}
// Changing a custom channel's Base URL clears previously auto-detected formats/endpoints
// so a new key is never sent to an old host's sub-base URL.
watch(
  () => draft.value.baseUrl,
  (next) => {
    if (next === normalizedBaseTo) {
      normalizedBaseTo = ''
      return
    }
    normalizedBaseTo = ''
    if (preset.value || formatsTouched.value) return
    draft.value.endpoints = {}
    const inferred = inferKeyFormat(draft.value.apiKey)
    draft.value.formats = [inferred ?? defaultCustomFormat()]
  }
)
watch(
  () => draft.value.apiKey,
  (k) => {
    if (preset.value || formatsTouched.value) return
    const fmt = inferKeyFormat(k)
    if (fmt && !draft.value.formats.includes(fmt)) {
      draft.value.formats = [fmt]
      draft.value.endpoints = {}
    }
  }
)

// --- Reading the channel through the server: its key, its models, its balance ---
const probe = useRemoteModels()
const target = computed<ProbeTarget>(() => ({
  baseUrl: draft.value.baseUrl,
  formats: draft.value.formats,
  endpoints: keptEndpoints(draft.value.formats, draft.value.endpoints),
  apiKey: draft.value.apiKey,
  executionMode: draft.value.executionMode,
  machineId: draft.value.machineId,
}))
const signature = computed(() => JSON.stringify(target.value))
// The computer it sends from is not online: nothing can be read until it is.
const machineOffline = computed(() => {
  if (draft.value.executionMode !== 'machine' || !machineStore.loaded) return false
  const m = machineStore.machines.find((x) => x.id === draft.value.machineId)
  return !m || modelRequestState(m) !== 'ready'
})
const listsNone = computed(() => preset.value?.modelList === 'none')
const allowKeylessCustom = computed(() => !preset.value && isLoopbackUrl(draft.value.baseUrl))
// A known channel is read once its key is in; any other once its address is.
const canRead = computed(
  () =>
    !!hostName(draft.value.baseUrl) &&
    !machineOffline.value &&
    (!preset.value || !!draft.value.apiKey)
)
// Step-1 auto-probing runs for presets once a key is typed, and for custom channels once
// a key is typed or the URL points at a local loopback service.
const canAutoRead = computed(
  () => canRead.value && (!!preset.value || !!draft.value.apiKey.trim() || allowKeylessCustom.value)
)
const readSig = ref('')
const readNow = () => {
  pause.cancel()
  normalizeDraftBase()
  if (!canRead.value) return
  readSig.value = signature.value
  void probe.fetchModels(target.value)
}
const pause = debounce(readNow, 600)
// Auto-probe 600ms after the last change on step 1; step 2 reads immediately on entry.
// Applying auto-detected formats updates readSig in sync to avoid a duplicate probe loop.
watch([signature, canRead], () => {
  if (canRead.value && readSig.value && signature.value === readSig.value) return
  probe.clear()
  readSig.value = ''
  pause.cancel()
  if (!canRead.value) return
  if (preset.value) pause()
  else if (step.value === 1) readNow()
  else if (canAutoRead.value) pause()
})
watch(step, (s) => {
  if (s === 1 && !preset.value && readSig.value !== signature.value) readNow()
})
watch(probe.result, (res) => {
  if (preset.value || formatsTouched.value || !res?.detectedFormats?.length) return
  draft.value.formats = [...res.detectedFormats]
  draft.value.endpoints = Object.fromEntries(
    Object.entries(res.detectedEndpoints ?? {}).map(([f, ep]) => [f, ep && { ...ep }])
  )
  readSig.value = signature.value
})
// A key brought along, or the page reopened with one, is checked at once.
if (preset.value && draft.value.apiKey) readNow()
onScopeDispose(() => pause.cancel())

// The list step's read: still waiting for the key's pause counts as reading.
const listState = computed(() => {
  const waiting =
    canRead.value &&
    readSig.value !== signature.value &&
    (!!preset.value || (step.value === 0 && canAutoRead.value))
  let error = probe.error.value
  if (machineOffline.value) error = t('settings.channels.listMachineOffline')
  else if (preset.value && !draft.value.apiKey) error = t('settings.channels.listNeedKey')
  return {
    models: probe.remoteModels.value,
    loading: probe.isLoading.value || waiting,
    error,
  }
})

// The models the user has that the list surely names start checked, and follow each new
// read (another key may be another account) until the user checks or unchecks one; from
// then on the checks are theirs. A rejected key checks nothing: a public list still comes
// with it, and checks beside "rejected" would contradict it.
const touched = ref(false)
const checkByHand = (a: Attachment) => {
  touched.value = true
  addDraftBinding(a)
}
const uncheckByHand = (key: string) => {
  touched.value = true
  removeDraftBinding(key)
}
const keyRejected = computed(() => probe.result.value?.auth === 'invalid')
watch(probe.remoteModels, (models) => {
  if (touched.value) return
  bindings.value = []
  if (keyRejected.value) return
  for (const a of autoSelect(catalog.models, models)) addDraftBinding(a)
})

// --- What step 1 says of the check, and of step 2 ---
const line = computed(() => {
  if (!preset.value && !hostName(draft.value.baseUrl)) return null
  return probeLine({
    preset: preset.value,
    host: urlHost(draft.value.baseUrl),
    hasKey: !!draft.value.apiKey.trim(),
    allowKeyless: allowKeylessCustom.value,
    executionMode: draft.value.executionMode,
    machineOffline: machineOffline.value,
    canUseMachine: machineStore.machines.length > 0,
    loading: listState.value.loading,
    result: probe.result.value,
    failed: probe.failed.value,
  })
})
// Sends from the user's computer instead (a ready one first); the change reads it again.
const sendFromMachine = () => {
  draft.value.executionMode = 'machine'
  if (!draft.value.machineId) draft.value.machineId = preferredMachine(machineStore.machines)
}

// Balance detected for a custom channel when entering step 2.
const customBalanceLine = computed(() => {
  if (preset.value || listState.value.loading || keyRejected.value) return null
  const b = probe.result.value?.balance
  if (!b) return null
  const seg = balanceSegment(b)
  if (balanceLow(b))
    return { tone: 'warn' as const, text: t('settings.channels.customBalanceLow', { seg }) }
  const prefix =
    b.kind === 'account'
      ? t('settings.channels.detectedBalance')
      : b.kind === 'key_remaining'
        ? t('settings.channels.detectedQuota')
        : t('settings.channels.detectedUsage')
  return { tone: 'ok' as const, text: t('settings.channels.customBalanceOk', { prefix, seg }) }
})

// Said once the list is read; not for a rejected key, which the check line already says.
const summary = computed(() => {
  const ready = preset.value ? !!draft.value.apiKey : canAutoRead.value
  if (!ready || listState.value.loading || keyRejected.value) return null
  const picked = bindings.value
  if (picked.length) {
    const names = picked.map((b) => (b.modelId ? catalog.modelName(b.modelId) : bindingKey(b)))
    return {
      text: t('settings.channels.summaryPicked', {
        count: picked.length,
        names: names.join(t('common.listSep')),
      }),
      action: t('settings.channels.summaryAdjust'),
      own: false,
    }
  }
  if (probe.remoteModels.value.length)
    return {
      text: t('settings.channels.summaryUnmatched', { count: probe.remoteModels.value.length }),
      action: t('settings.channels.summaryGoPick'),
      own: false,
    }
  if (probe.loaded.value || listsNone.value)
    return {
      text: t('settings.channels.summaryUnread'),
      action: t('settings.channels.pickFromMyModels'),
      own: true,
    }
  return null
})
// The user's own models, picked on the models step's sheet.
const listEl = ref<InstanceType<typeof ChannelModelList> | null>(null)
const pickOwn = async () => {
  step.value = 1
  await nextTick()
  listEl.value?.pickOwn()
}

// What keeps it from being created, said where the disabled button is.
const blocker = computed(() => {
  const problem = draftProblem(draft.value)
  if (!problem) return ''
  return problem === t('settings.channels.draftNeedUrlOrName')
    ? t('settings.channels.blockerNeedUrlOrName')
    : problem
})
// A known channel needs its key, and is added from step 1 at once: the button never changes
// under the user as the check comes back; step 2 is reached by the summary line.
const needsKey = computed(() => !!preset.value && !draft.value.apiKey)
const direct = computed(() => step.value === 1 || !!preset.value)
const saving = ref(false)
const disabled = computed(() => saving.value || needsKey.value || (direct.value && !!blocker.value))
// No models is allowed (they can be checked later), so it is only said, never blocks.
const message = computed(() => {
  if (needsKey.value) return t('settings.channels.messageNeedKey')
  if (blocker.value) return blocker.value
  return direct.value && !bindings.value.length && !listState.value.loading
    ? t('settings.channels.messageNoModelsYet')
    : ''
})

// A step is done when nothing in it needs fixing; step 1 has a problem while it blocks adding.
type StepState = 'done' | 'problem' | ''
const stateLabel = (s: StepState) =>
  s === 'done'
    ? t('settings.channels.stepDone')
    : s === 'problem'
      ? t('settings.channels.stepProblem')
      : ''
const stateOf = (i: number): StepState => {
  if (i === 0) return blocker.value || needsKey.value ? 'problem' : 'done'
  return bindings.value.length ? 'done' : ''
}

// The channel once created: a retry after a model failed to save adds the rest to it
// instead of creating it again.
const created = ref<Provider | null>(null)
const error = ref('')
watch([draft, bindings], () => (error.value = ''), { deep: true })

const create = async () => {
  const d = draft.value
  error.value = ''
  saving.value = true
  try {
    created.value ??= await store.addProvider(
      channelName(d),
      d.formats,
      d.baseUrl,
      d.apiKey,
      { mode: d.executionMode, machineId: d.machineId, inlineImages: false },
      keptEndpoints(d.formats, d.endpoints),
      keptRoutingPolicy(d.routingPolicy),
      probe.result.value?.balanceAdapter
    )
  } catch (err) {
    saving.value = false
    return (error.value = errorText(t('settings.channels.createFailed'), err))
  }
  const id = created.value.id
  if (probe.result.value?.balance) store.seedBalance(id, probe.result.value.balance)
  // A retry skips the ones already saved.
  const saved = created.value.bindings
  const failed: string[] = []
  for (const b of bindings.value) {
    const apiId = bindingKey(b)
    if (saved.some((x) => bindingKey(x) === apiId)) continue
    const listed = probe.remoteModels.value.find((m) => m.id === apiId)
    const probed =
      listed && (listed.contextWindow || listed.maxOutput)
        ? { contextWindow: listed.contextWindow, maxOutput: listed.maxOutput }
        : undefined
    try {
      await store.attach(id, apiId, b.modelId, probed ? { probed } : undefined)
    } catch {
      failed.push(apiId)
    }
  }
  saving.value = false
  if (failed.length) {
    error.value = t('settings.channels.partialModelsFailed', { count: failed.length })
    return
  }
  done.value = true
  markCreated(id)
  const linked = bindings.value.filter((b) => b.modelId).length
  markAdded(
    id,
    linked
      ? tNamed('settings.channels.addedWithModels', created.value.name, { count: linked })
      : tNamed('settings.channels.addedSimple', created.value.name)
  )
  // The channel's page in this one's place: going back from it reaches the list.
  void router.replace(settingsLocation('channels', id))
}
</script>

<style scoped>
.ms-steps ol {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 8px;
  margin: 0 4px 16px;
}
.ms-steps li {
  display: flex;
  align-items: center;
  gap: 8px;
}
.ms-steps li + li::before {
  content: '';
  width: 24px;
  height: 1px;
  background: var(--line-strong);
}
.ms-step {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-height: 36px;
  padding: 0 12px 0 4px;
  border-radius: 999px;
  font-size: var(--text-sm);
  color: var(--ink-2);
  transition:
    background-color 150ms,
    color 150ms;
}
.ms-step:hover {
  background: var(--fill-1);
  color: var(--ink-2);
}
.ms-step[aria-current='step'] {
  font-weight: 500;
  color: var(--ink);
}
.ms-step:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: 2px;
}
.ms-step-dot {
  display: grid;
  place-items: center;
  width: 24px;
  height: 24px;
  border-radius: 999px;
  font-size: var(--text-xs);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  background: var(--fill-2);
  color: var(--ink-2);
  transition:
    background-color 150ms,
    color 150ms;
}
.ms-step[aria-current='step'] .ms-step-dot {
  background: hsl(var(--primary));
  color: hsl(var(--primary-foreground));
}
.ms-step[data-state='done']:not([aria-current]) .ms-step-dot {
  background: var(--accent-fill-1);
  color: hsl(var(--primary));
}
.ms-step[data-state='problem']:not([aria-current]) .ms-step-dot {
  background: color-mix(in oklch, var(--warn) 14%, transparent);
  color: var(--warn-ink);
}
/* The key's check: a line in the hint's size, its tone in the icon and the words. */
.ms-probe {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 6px;
  font-size: var(--text-xs);
  line-height: 18px;
  color: var(--ink-2);
}
.ms-probe[data-tone='ok'] .ms-probe-main > svg {
  color: var(--ok-ink);
}
.ms-probe[data-tone='warn'] {
  color: var(--warn-ink);
}
/* What step 2 holds, one line that opens it. */
.ms-picked {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 36px;
  padding: 0 12px;
  border-radius: 8px;
  font-size: var(--text-sm);
  text-align: left;
  color: var(--ink-2);
  background: var(--fill-1);
  transition: background-color 150ms;
}
.ms-picked:hover {
  background: var(--fill-2);
}
.ms-picked:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: 2px;
}
@media (pointer: coarse) {
  .ms-step {
    min-height: 44px;
  }
  .ms-picked {
    min-height: 44px;
  }
}
</style>
