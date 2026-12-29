<template>
  <div v-if="official" class="ms-body">
    <div class="ms-hero">
      <ChannelAvatar :name="official.name" official size="lg" />
      <div class="min-w-0 flex-1">
        <div class="ms-row-title">
          <span>{{ official.name }}</span
          ><span v-if="official.label" class="ms-badge">{{ official.label }}</span>
        </div>
        <p class="ms-hint">由本站提供，不可编辑或删除；可在渠道列表中调整顺序。</p>
      </div>
    </div>

    <nav v-if="ui?.channelLinks" class="ms-links" aria-label="渠道链接">
      <component :is="ui.channelLinks" :channel-id="official.id" />
    </nav>

    <section v-if="official.balance !== null" class="ms-group">
      <BalanceCard title="渠道余额" :value="formatOfficialBalance(official)" :low="exhausted">
        <template v-if="ui?.balanceActions" #action>
          <component :is="ui.balanceActions" :channel-id="official.id" />
        </template>
        <p v-if="exhausted" class="ms-hint !text-warn-ink">
          余额已用尽，经此渠道的请求将被拒绝。可
          <button type="button" class="ms-link" @click="addOwn">添加自有渠道</button>。
        </p>
        <p v-else class="ms-hint">仅限本渠道的模型使用，按实际用量扣费。</p>
      </BalanceCard>
    </section>

    <section class="ms-group" aria-labelledby="official-models">
      <div class="ms-group-head">
        <h3 id="official-models" class="ms-group-title">模型 · {{ official.models.length }}</h3>
      </div>
      <!-- A model in the list opens its page; one that is not is only named. -->
      <div class="ms-rows">
        <component
          :is="catalog.getModelById(modelId) ? 'button' : 'div'"
          v-for="modelId in official.models"
          :key="modelId"
          :type="catalog.getModelById(modelId) ? 'button' : undefined"
          class="ms-row"
          @click="catalog.getModelById(modelId) && openModel(modelId)"
        >
          <AgentAvatar :model-id="modelId" size="md" :mark="false" />
          <span class="ms-row-main">
            <span class="ms-row-title"
              ><span>{{ modelId }}</span></span
            >
            <LinkedModel :name="modelName(modelId)" />
          </span>
          <ChevronRight
            v-if="catalog.getModelById(modelId)"
            :size="16"
            class="ms-chevron"
            aria-hidden="true"
          />
        </component>
      </div>
    </section>
  </div>

  <div v-else-if="provider" class="ms-body">
    <div class="ms-hero">
      <ChannelAvatar
        :name="provider.name"
        :base-url="provider.baseUrl"
        :preset-id="provider.presetId"
        size="lg"
      />
      <div class="min-w-0 flex-1">
        <div class="ms-row-title">
          <span>{{ provider.name }}</span
          ><span v-if="preset" class="ms-badge" :title="`${preset.name} 官方地址`">官方</span>
        </div>
        <div class="ms-row-sub" :class="blocked && provider.enabled && 'ms-warn'">
          <span
            v-if="provider.executionMode === 'machine' && machineStore.loaded"
            class="ms-lamp"
            :class="blocked ? 'ms-lamp-off' : 'ms-lamp-ok'"
          />
          <span>{{ heroStatus }}</span>
        </div>
      </div>
      <button
        type="button"
        role="switch"
        class="ui-switch"
        :aria-checked="provider.enabled"
        aria-label="启用此渠道"
        :disabled="switching"
        @click="toggle('enabled')"
      />
    </div>
    <p v-if="actionError" role="alert" class="ms-error mx-2 mt-3">{{ actionError }}</p>
    <p v-if="added" role="status" class="ms-added">
      <Check :size="14" class="shrink-0" /><span>{{ added }}</span>
    </p>

    <!-- A known channel's own pages: where its keys, its console and its docs are. -->
    <nav v-if="links.length" class="ms-links" aria-label="渠道链接">
      <template v-for="(l, i) in links" :key="l.url">
        <span v-if="i" aria-hidden="true">·</span>
        <a class="ms-link" :href="l.url" target="_blank" rel="noopener noreferrer"
          >{{ l.label }} ↗</a
        >
      </template>
    </nav>

    <section v-if="balanceShown" class="ms-group" aria-label="余额">
      <BalanceCard
        :title="balanceTitle(preset?.balance ?? provider.balanceAdapter, balance)"
        :value="balance ? money(balance.amount, balance.currency) : ''"
        :loading="balanceEntry?.loading"
        :low="!!balance && balanceLow(balance)"
      >
        <template #action>
          <button
            type="button"
            class="ms-btn ms-btn-ghost !min-h-7 !px-1.5"
            :disabled="balanceEntry?.loading"
            aria-label="刷新余额"
            title="刷新余额"
            @click="store.loadBalance(provider, true)"
          >
            <RefreshCw :size="14" :class="balanceEntry?.loading && 'animate-spin'" />
          </button>
        </template>
        <p v-if="balanceEntry?.failed && !balance" class="ms-hint flex items-center gap-2">
          <span>暂时读不到余额</span>
          <button type="button" class="ms-link" @click="store.loadBalance(provider, true)">
            重试
          </button>
        </p>
        <template v-else-if="balance">
          <p class="ms-hint" :class="balanceLow(balance) && '!text-warn-ink'">
            {{
              balanceNote(balance, preset?.name ?? provider.name, now - (balanceEntry?.at ?? now))
            }}
          </p>
          <p v-if="balance.freeRequestsLeft !== undefined" class="ms-hint">
            今天的免费模型请求还剩 {{ balance.freeRequestsLeft }} 次
          </p>
        </template>
      </BalanceCard>
    </section>

    <section class="ms-group" aria-labelledby="ch-models">
      <div class="ms-group-head">
        <h3 id="ch-models" class="ms-group-title">模型 · {{ provider.bindings.length }}</h3>
        <button
          v-if="provider.bindings.length"
          type="button"
          class="ms-link"
          @click="nav.open([provider.id, 'models'])"
        >
          添加或移除
        </button>
      </div>
      <MotionList class="ms-rows">
        <button
          v-for="b in provider.bindings"
          :key="bindingKey(b)"
          type="button"
          class="ms-row"
          @click="editingKey = bindingKey(b)"
        >
          <AgentAvatar :model-id="b.modelId || bindingKey(b)" size="md" :mark="false" />
          <span class="ms-row-main">
            <span class="ms-row-title"
              ><span>{{ bindingKey(b) }}</span></span
            >
            <span v-if="!b.modelId" class="ms-row-sub ms-warn">
              <AlertCircle :size="12" class="shrink-0" /><span>未关联模型，聊天中不可选</span>
            </span>
            <LinkedModel v-else :name="modelName(b.modelId)" />
          </span>
          <span
            v-if="provider.supportedFormats.length > 1 && b.supportedFormats[0]"
            class="ms-chip"
            >{{ formatLabel(b.supportedFormats[0]) }}</span
          >
          <ChevronRight :size="16" class="ms-chevron" aria-hidden="true" />
        </button>
      </MotionList>
      <div v-if="!provider.bindings.length" class="ms-rows">
        <button
          type="button"
          class="ms-row ms-action ms-action-add"
          @click="nav.open([provider.id, 'models'])"
        >
          <Plus :size="16" />选择此渠道提供的模型
        </button>
      </div>
    </section>

    <ChannelForm v-model="draft" :has-key="provider.hasApiKey" :sample-model="sampleModel">
      <!-- The connection is the user's once created; put back the known channel's on request. -->
      <template v-if="preset && differsFromPreset(draft, preset)" #conn-action>
        <button type="button" class="ms-link" @click="restorePreset">恢复推荐设置</button>
      </template>
    </ChannelForm>

    <section class="ms-group" aria-labelledby="ch-compat">
      <div class="ms-group-head"><h3 id="ch-compat" class="ms-group-title">兼容</h3></div>
      <div class="ms-rows">
        <div class="ms-row">
          <span class="ms-row-main">
            <span class="ms-row-title"><span>图片内联发送</span></span>
            <span :id="inlineHintId" class="ms-hint block"
              >模型无法读取图片时开启：图片以 base64 内联在请求中，请求体积会增大。</span
            >
          </span>
          <button
            type="button"
            role="switch"
            class="ui-switch"
            :aria-checked="provider.inlineImages"
            aria-label="图片内联发送"
            :aria-describedby="inlineHintId"
            :disabled="switching"
            @click="toggle('inlineImages')"
          />
        </div>
      </div>
    </section>

    <section class="ms-group">
      <button type="button" class="ms-btn ms-btn-lg ms-btn-danger" @click="remove">
        <Trash2 :size="16" />删除渠道
      </button>
    </section>

    <!-- The switches and the model list apply at once; the bar holds the form's fields. -->
    <SaveBar
      :shown="dirty"
      label="未保存的修改"
      message="连接、发送位置或路由策略有未保存的修改"
      :error="saveError || routingProblem"
      :disabled="saving || !!routingProblem"
      @save="save"
      @cancel="reset"
    />
    <BindingSheet :provider="provider" :binding="editing" @close="closeBinding" />
  </div>

  <ChannelMissing v-else />
</template>

<script setup lang="ts">
import { useDeploymentUI } from '@/extensions/ui'
import { computed, onMounted, onScopeDispose, ref, useId, watch } from 'vue'
import { useRouter } from 'vue-router'
import { AlertCircle, Check, ChevronRight, Plus, RefreshCw, Trash2 } from '@/shared/icons'
import MotionList from '@/shared/ui/MotionList.vue'
import AgentAvatar from '@/shared/ui/AgentAvatar.vue'
import {
  bindingKey,
  officialChannelExhausted,
  routingPolicyProblem,
  sameRoutingOverride,
  useModelCatalogStore,
  useOfficialChannelStore,
  useProviderStore,
  type OfficialChannel,
} from '@/features/provider'
import { useMachineStore } from '@/features/machines'
import { settingsLocation } from '@/shared/composables/useDestinationNav'
import { confirmAction } from '../ui/confirm'
import BalanceCard from '../ui/BalanceCard.vue'
import ChannelAvatar from '../ui/ChannelAvatar.vue'
import { useJustAdded } from '../ui/useJustCreated'
import { useSettingsDraft } from '@/features/settings/useSettingsDraft'
import SaveBar from '../ui/SaveBar.vue'
import { useSettingsNav } from '../useSettingsNav'
import { useUnsavedGuard } from '../useUnsavedGuard'
import { errorText } from '../errorText'
import ChannelForm from './ChannelForm.vue'
import ChannelMissing from './ChannelMissing.vue'
import BindingSheet from './BindingSheet.vue'
import LinkedModel from './LinkedModel.vue'
import {
  balanceLow,
  balanceNote,
  balanceTitle,
  channelBlocked,
  channelName,
  differsFromPreset,
  draftOf,
  draftProblem,
  executionLabel,
  formatLabel,
  keptEndpoints,
  keptRoutingPolicy,
  money,
  named,
  presetLinks,
  SAMPLE_GEMINI_MODEL,
  type ChannelDraft,
} from '@/features/settings/channels/channelRules'

const props = defineProps<{ id: string }>()

const nav = useSettingsNav()
const router = useRouter()
const store = useProviderStore()
const ui = useDeploymentUI()
const officialStore = useOfficialChannelStore()
const catalog = useModelCatalogStore()
const machineStore = useMachineStore()
const modelName = catalog.modelName

// --- The official channel: read-only ---
const official = computed(() => officialStore.channels.find((c) => c.id === props.id))
const exhausted = computed(() => !!official.value && officialChannelExhausted(official.value))
const formatOfficialBalance = (ch: OfficialChannel) => {
  if (ch.balance === null) return ''
  const custom = ui.value?.formatChannelBalance?.({
    id: ch.id,
    balance: ch.balance,
    currency: ch.currency,
  })
  return custom || money(ch.balance, ch.currency || 'CNY')
}
const addOwn = () => router.push(settingsLocation('channels', 'new'))
const openModel = (id: string) => router.push(settingsLocation('models', id))

// --- An own channel ---
const provider = computed(() => store.providers.find((p) => p.id === props.id))
const blocked = computed(() =>
  provider.value ? channelBlocked(provider.value, machineStore.machines, machineStore.loaded) : ''
)
const heroStatus = computed(() => {
  const p = provider.value
  if (!p) return ''
  if (!p.enabled) return '未启用'
  if (blocked.value) return `${blocked.value} · 将被跳过`
  if (p.executionMode === 'server') return '已启用 · 由服务器发送'
  if (p.executionMode === 'client') return '已启用 · 由当前浏览器发送'
  return `已启用 · 由 ${executionLabel(p, machineStore.machines)} 发送`
})

// --- What a known channel adds: its links, its balance, its recommended settings ---
void store.loadPresets()
void store.fetchRoutingPolicy()
const preset = computed(() => store.presetOf(provider.value?.presetId))
const links = computed(() => (preset.value ? presetLinks(preset.value) : []))
const added = useJustAdded(props.id)

const balanceShown = computed(() => !!provider.value && store.reportsBalance(provider.value))
const balanceEntry = computed(() =>
  provider.value ? store.balances[provider.value.id] : undefined
)
const balance = computed(() => balanceEntry.value?.value ?? null)
// Read when the page opens, and again once a key or address change is saved.
watch(
  [balanceShown, () => provider.value?.version],
  ([shown]) => {
    if (shown && provider.value) void store.loadBalance(provider.value)
  },
  { immediate: true }
)
// Silently probe legacy unprobed custom channels once to discover relay balance support.
watch(
  [() => provider.value?.id, () => provider.value?.version, () => provider.value?.hasApiKey],
  () => {
    if (provider.value) void store.detectCustomBalance(provider.value)
  },
  { immediate: true }
)
// "N 分钟前更新" moves on while the page is open.
const now = ref(Date.now())
let ticker: ReturnType<typeof setInterval> | undefined
onMounted(() => (ticker = setInterval(() => (now.value = Date.now()), 30_000)))
onScopeDispose(() => clearInterval(ticker))

// The form takes the known channel's address, formats and request addresses; saving keeps them.
const restorePreset = async () => {
  const p = preset.value
  if (!p) return
  const ok = await confirmAction({
    title: '恢复推荐设置？',
    body: named('将接口格式和请求地址恢复为{name}的推荐值，名称、Key 和已选模型不变。', p.name),
    confirm: '恢复',
  })
  if (!ok) return
  const d = draftOf(p, draft.value.name)
  draft.value = { ...draft.value, baseUrl: d.baseUrl, formats: d.formats, endpoints: d.endpoints }
}

// The model a Gemini address is previewed with: one this channel serves over Gemini.
const sampleModel = computed(() => {
  const b = provider.value?.bindings.find((x) => x.supportedFormats[0] === 'google')
  return b ? bindingKey(b) : SAMPLE_GEMINI_MODEL
})

// The model sheet. A link opens it by address (<id>/binding/<ID>), kept while it is open;
// closing it returns to the channel's own address.
const editingKey = ref<string | null>(null)
const editing = computed(
  () => provider.value?.bindings.find((b) => bindingKey(b) === editingKey.value) ?? null
)
watch(
  () => nav.sheet.value,
  ([kind, key]) => {
    if (kind === 'binding') editingKey.value = key ?? null
  },
  { immediate: true }
)
const closeBinding = () => {
  editingKey.value = null
  nav.closeSheet()
}

// --- The form: its fields wait for the save bar ---
// The channel loads late, or changes elsewhere: the form follows it while nothing is typed.
const {
  draft,
  dirty,
  error: saveError,
  done: gone,
  hasUnsavedChanges,
  reset,
} = useSettingsDraft<ChannelDraft>({
  initial: () => (provider.value ? draftOf(provider.value) : ({} as ChannelDraft)),
  canBeDirty: () => !!provider.value,
  syncWhen: provider,
  requireTruthySync: true,
})
const routingProblem = computed(() =>
  draft.value.routingPolicy ? routingPolicyProblem(draft.value.routingPolicy) : ''
)
useUnsavedGuard(() => hasUnsavedChanges.value)

const saving = ref(false)

const save = async () => {
  const p = provider.value
  if (!p) return
  const d = draft.value
  const problem = draftProblem(d)
  if (problem) return (saveError.value = problem)
  saving.value = true
  try {
    const nextRouting = keptRoutingPolicy(d.routingPolicy)
    const routingChanged = !sameRoutingOverride(p.routingPolicy, nextRouting)
    await store.updateProvider(
      p.id,
      channelName(d, p.name),
      d.formats,
      d.baseUrl,
      d.apiKey,
      { mode: d.executionMode, machineId: d.machineId, inlineImages: p.inlineImages },
      keptEndpoints(d.formats, d.endpoints),
      routingChanged ? nextRouting : undefined
    )
    // The server moves a model off a format the channel no longer speaks; the channel
    // comes back with its bindings as stored.
    reset()
  } catch (err) {
    saveError.value = errorText('未能保存', err)
  } finally {
    saving.value = false
  }
}

// --- What applies at once ---
const switching = ref(false)
const actionError = ref('')
const toggle = async (field: 'enabled' | 'inlineImages') => {
  const p = provider.value
  if (!p) return
  actionError.value = ''
  switching.value = true
  try {
    if (field === 'enabled') await store.setProviderEnabled(p.id, !p.enabled)
    else await store.setProviderInlineImages(p.id, !p.inlineImages)
  } catch (err) {
    actionError.value = errorText('未能保存', err)
  } finally {
    switching.value = false
  }
}

const remove = async () => {
  const p = provider.value
  if (!p) return
  const ok = await confirmAction({
    title: `删除「${p.name}」？`,
    body: `将同时删除其 API Key 及 ${p.bindings.length} 个模型配置，模型本身不受影响。`,
    confirm: '删除渠道',
    danger: true,
  })
  if (!ok) return
  actionError.value = ''
  try {
    gone.value = true
    await store.removeProvider(p.id)
    nav.up()
  } catch (err) {
    gone.value = false
    actionError.value = errorText('未能删除渠道', err)
  }
}

const inlineHintId = useId()
</script>

<style scoped>
.ms-added {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 12px 0 0;
  padding: 10px 12px;
  border-radius: 10px;
  font-size: var(--text-sm);
  line-height: 18px;
  color: var(--ink);
  background: var(--ok-soft);
}
.ms-added > svg {
  color: var(--ok-ink);
}
/* The group after the link row keeps the hero's distance. */
.ms-links + .ms-group,
.ms-added + .ms-group {
  margin-top: 20px;
}
.ms-links {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 8px;
  margin: 12px 8px 0;
  font-size: var(--text-xs);
  color: var(--ink-2);
}
.ms-links:empty {
  display: none;
}
</style>
