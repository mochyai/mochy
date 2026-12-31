<template>
  <!-- 网页搜索: how WebSearch searches and WebFetch fetches for this user, each chosen on its
       own. A choice saves at once; the controls a chosen method does not use stay where they
       are, disabled, so nothing jumps. -->
  <div class="@container py-5 md:py-6">
    <div v-if="!settings" class="flex justify-center py-8">
      <p v-if="loadError" role="alert" class="ms-error">{{ loadError }}</p>
      <span v-else role="status">
        <Loader2 :size="24" class="animate-spin text-ink-3" />
        <span class="sr-only">{{ t('settings.search.loading') }}</span>
      </span>
    </div>

    <template v-else>
      <section class="ms-group" aria-labelledby="ws-method">
        <div class="ms-group-head">
          <h3 id="ws-method" class="ms-group-title">{{ t('settings.search.methodTitle') }}</h3>
        </div>
        <div class="ms-rows" role="radiogroup" aria-labelledby="ws-method" @keydown="rovingKey">
          <button
            v-for="m in methods"
            :key="m.value"
            type="button"
            role="radio"
            class="ms-row"
            :aria-checked="method === m.value"
            :tabindex="method === m.value ? 0 : -1"
            :disabled="busy"
            @click="chooseMethod(m.value)"
          >
            <span class="ms-row-main">
              <span class="ms-row-title"
                ><span>{{ m.label }}</span></span
              >
              <span class="ms-row-sub"
                ><span class="!whitespace-normal">{{ m.hint }}</span></span
              >
            </span>
            <Check
              :size="16"
              class="shrink-0 text-primary transition-opacity"
              :class="method === m.value ? 'opacity-100' : 'opacity-0'"
              aria-hidden="true"
            />
          </button>
        </div>
        <p class="ms-group-note">{{ deploymentNote }}</p>
      </section>

      <section class="ms-group" aria-labelledby="ws-model">
        <div class="ms-group-head">
          <h3 id="ws-model" class="ms-group-title">{{ t('settings.search.modelTitle') }}</h3>
        </div>
        <fieldset
          class="min-w-0 transition-opacity"
          :class="method !== 'model' && 'opacity-50'"
          :disabled="busy || method !== 'model'"
        >
          <div
            class="ms-rows max-h-60 overflow-y-auto"
            role="radiogroup"
            aria-labelledby="ws-model"
            @keydown="rovingKey"
          >
            <button
              v-for="c in modelChoices"
              :key="c.id"
              type="button"
              role="radio"
              class="ms-row ms-row-single"
              :aria-checked="settings.model === c.id"
              :tabindex="c.id === modelTabStop ? 0 : -1"
              @click="chooseModel(c.id)"
            >
              <AgentAvatar :model-id="c.id" size="md" :mark="false" aria-hidden="true" />
              <span class="ms-row-main text-sm">{{ c.name }}</span>
              <Check
                :size="16"
                class="shrink-0 text-primary transition-opacity"
                :class="settings.model === c.id ? 'opacity-100' : 'opacity-0'"
                aria-hidden="true"
              />
            </button>
          </div>
          <p v-if="modelGone" class="ms-error mx-2 pt-2">
            {{ t('settings.search.modelDeleted') }}
          </p>
        </fieldset>
      </section>

      <ProviderKeyGroup
        :title="t('settings.search.providerTitle')"
        :providers="settings.providers"
        :chosen="settings.provider"
        :keys="settings.keys"
        :active="method === 'provider'"
        :busy="busy"
        :save-key="saveKey"
        @choose="chooseProvider"
      />

      <section class="ms-group" aria-labelledby="ws-fetch">
        <div class="ms-group-head">
          <h3 id="ws-fetch" class="ms-group-title">{{ t('settings.search.fetchMethodTitle') }}</h3>
        </div>
        <div class="ms-rows" role="radiogroup" aria-labelledby="ws-fetch" @keydown="rovingKey">
          <button
            v-for="m in fetchMethods"
            :key="m.value"
            type="button"
            role="radio"
            class="ms-row"
            :aria-checked="fetchMethod === m.value"
            :tabindex="fetchMethod === m.value ? 0 : -1"
            :disabled="busy"
            @click="chooseFetchMethod(m.value)"
          >
            <span class="ms-row-main">
              <span class="ms-row-title"
                ><span>{{ m.label }}</span></span
              >
              <span class="ms-row-sub"
                ><span class="!whitespace-normal">{{ m.hint }}</span></span
              >
            </span>
            <Check
              :size="16"
              class="shrink-0 text-primary transition-opacity"
              :class="fetchMethod === m.value ? 'opacity-100' : 'opacity-0'"
              aria-hidden="true"
            />
          </button>
        </div>
        <p class="ms-group-note">{{ fetchDeploymentNote }}</p>
      </section>

      <ProviderKeyGroup
        :title="t('settings.search.fetchProvider')"
        :providers="settings.fetch_providers"
        :chosen="settings.fetch_provider"
        :keys="settings.keys"
        :active="fetchMethod === 'provider'"
        :busy="busy"
        :save-key="saveKey"
        @choose="chooseFetchProvider"
      />

      <p v-if="error" role="alert" class="ms-error mx-2 mt-4">{{ error }}</p>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { Check, Loader2 } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import AgentAvatar from '@/shared/ui/AgentAvatar.vue'
import { useModelCatalogStore } from '@/features/provider'
import {
  fetchSearchSettings,
  updateSearchSettings,
  type FetchMethod,
  type SearchMethod,
  type SearchSettings,
} from '@/features/settings/search/searchSettingsApi'
import { errorText } from '../errorText'
import { rovingKey } from '../ui/roving'
import ProviderKeyGroup from './ProviderKeyGroup.vue'
import { providerName } from './providers'
import '../ui/settings.css'

const { t } = useI18n()

const methods = computed<{ value: SearchMethod; label: string; hint: string }[]>(() => [
  {
    value: 'auto',
    label: t('settings.search.methodAuto'),
    hint: t('settings.search.methodAutoHint'),
  },
  {
    value: 'model',
    label: t('settings.search.methodModel'),
    hint: t('settings.search.methodModelHint'),
  },
  {
    value: 'provider',
    label: t('settings.search.methodProvider'),
    hint: t('settings.search.methodProviderHint'),
  },
])
const fetchMethods = computed<{ value: FetchMethod; label: string; hint: string }[]>(() => [
  {
    value: 'auto',
    label: t('settings.search.methodAuto'),
    hint: t('settings.search.fetchAutoHint'),
  },
  {
    value: 'direct',
    label: t('settings.search.fetchDirect'),
    hint: t('settings.search.fetchDirectHint'),
  },
  {
    value: 'provider',
    label: t('settings.search.fetchProvider'),
    hint: t('settings.search.fetchProviderHint'),
  },
])

const catalog = useModelCatalogStore()
const settings = ref<SearchSettings | null>(null)
const loadError = ref('')
const error = ref('')
const busy = ref(false)
// A provider method picked while no provider is chosen: the server takes it only with a
// provider, so it is saved once one is picked.
const pickingProvider = ref(false)
const pickingFetchProvider = ref(false)
const method = computed(() => (pickingProvider.value ? 'provider' : settings.value?.method))
const fetchMethod = computed(() =>
  pickingFetchProvider.value ? 'provider' : settings.value?.fetch_method
)

const modelChoices = computed(() => [
  { id: '', name: t('settings.search.currentChatModel') },
  ...catalog.models.map(({ id, name }) => ({ id, name })),
])
const modelTabStop = computed(() =>
  modelChoices.value.some((c) => c.id === settings.value?.model) ? settings.value?.model : ''
)
const modelGone = computed(
  () =>
    !!settings.value?.model &&
    !catalog.syncing &&
    !catalog.loadFailed &&
    !catalog.models.some((m) => m.id === settings.value?.model)
)
const deploymentNote = computed(() =>
  settings.value?.deployment
    ? t('settings.search.deploymentDefault', {
        provider: providerName(settings.value.deployment),
      })
    : t('settings.search.deploymentSearchNone')
)
const fetchDeploymentNote = computed(() =>
  settings.value?.deployment_fetch
    ? t('settings.search.deploymentDefault', {
        provider: providerName(settings.value.deployment_fetch),
      })
    : t('settings.search.deploymentFetchNone')
)

// One save at a time, each sending the whole choice: a choice moves once the server
// confirms it; a failure leaves it as it was and says so.
async function save(
  change: Partial<
    Pick<SearchSettings, 'method' | 'model' | 'provider' | 'fetch_method' | 'fetch_provider'>
  >,
  keys?: Record<string, string>
) {
  const current = settings.value
  if (!current || busy.value) return false
  busy.value = true
  error.value = ''
  try {
    settings.value = await updateSearchSettings({
      method: current.method,
      model: current.model,
      provider: current.provider,
      fetch_method: current.fetch_method,
      fetch_provider: current.fetch_provider,
      ...change,
      ...(keys && { keys }),
    })
    return true
  } catch (err) {
    error.value = errorText(t('settings.search.saveFailed'), err)
    return false
  } finally {
    busy.value = false
  }
}

const chooseMethod = (m: SearchMethod) => {
  if (m === method.value || busy.value) return
  pickingProvider.value = m === 'provider' && !settings.value?.provider
  if (!pickingProvider.value && m !== settings.value?.method) void save({ method: m })
}
const chooseModel = (id: string) => {
  if (id !== settings.value?.model) void save({ model: id })
}
const chooseProvider = async (p: string) => {
  if (await save({ method: 'provider', provider: p })) pickingProvider.value = false
}
const chooseFetchMethod = (m: FetchMethod) => {
  if (m === fetchMethod.value || busy.value) return
  pickingFetchProvider.value = m === 'provider' && !settings.value?.fetch_provider
  if (!pickingFetchProvider.value && m !== settings.value?.fetch_method)
    void save({ fetch_method: m })
}
const chooseFetchProvider = async (p: string) => {
  if (await save({ fetch_method: 'provider', fetch_provider: p }))
    pickingFetchProvider.value = false
}
// One key per provider, whichever choice it was typed under.
const saveKey = (provider: string, key: string) => save({}, { [provider]: key })

onMounted(async () => {
  try {
    settings.value = await fetchSearchSettings()
  } catch (err) {
    loadError.value = errorText(t('settings.search.loadFailed'), err)
  }
})
</script>
