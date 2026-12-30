<template>
  <div class="ms-body">
    <p class="ms-lead">
      {{ t('settings.channels.listLead') }}
    </p>
    <p v-if="error" role="alert" class="ms-error mx-2 -mt-2 mb-4">{{ error }}</p>

    <div v-if="searchable" class="relative mb-3 px-2">
      <Search
        :size="14"
        class="pointer-events-none absolute left-5 top-1/2 -translate-y-1/2 text-ink-3"
      />
      <input
        v-model="query"
        class="ms-input surface-input !pl-9"
        type="search"
        :placeholder="t('settings.channels.searchChannels')"
        :aria-label="t('settings.channels.searchChannels')"
      />
    </div>

    <!-- Each row's name is its link, stretched over the row; the switch, the handle and a
         warning under the name are controls of their own above it. -->
    <section class="ms-group" aria-labelledby="ch-enabled">
      <div class="ms-group-head">
        <h3 id="ch-enabled" class="ms-group-title">{{ t('settings.channels.enabledInOrder') }}</h3>
      </div>
      <MotionList class="ms-rows" data-reorder-list>
        <div
          v-for="(entry, index) in enabled"
          :key="entry.id"
          :data-just-created="entry.id === fresh || undefined"
          data-drag-item
          class="ms-row ms-row-link"
          :class="!q && reorder.itemClass(index)"
        >
          <button
            v-if="!q"
            type="button"
            class="ms-handle"
            data-reorder-handle
            :aria-label="
              t('settings.channels.reorderAria', { name: nameOf(entry), index: index + 1 })
            "
            @pointerdown="reorder.onPointerDown($event, index)"
            @keydown="reorder.onHandleKey($event, index)"
          >
            <GripVertical :size="14" />
          </button>
          <ChannelAvatar
            :name="nameOf(entry)"
            :base-url="entry.provider?.baseUrl"
            :preset-id="entry.provider?.presetId"
            :official="!!entry.official"
          />
          <span class="ms-row-main">
            <span class="ms-row-title">
              <span
                ><button
                  type="button"
                  class="ms-row-hit ms-title-link"
                  @click="nav.open([entry.id])"
                >
                  {{ nameOf(entry) }}
                </button></span
              >
              <span v-if="entry.official?.label" class="ms-badge">{{ entry.official.label }}</span>
              <span
                v-else-if="officialOf(entry.provider)"
                class="ms-badge"
                :title="officialOf(entry.provider)"
                >{{ t('settings.channels.officialBadge') }}</span
              >
            </span>
            <span class="ms-row-sub" :class="status(entry).warn && 'ms-warn'">
              <RowWarn
                v-if="entry.provider && unlinked(entry.provider)"
                @click="openUnlinked(entry.provider)"
              >
                {{ t('settings.channels.unlinkedCount', { count: unlinked(entry.provider) }) }}
              </RowWarn>
              <span v-if="status(entry).lamp" class="ms-lamp" :class="status(entry).lamp" />
              <span>{{ status(entry).text }}</span>
            </span>
          </span>
          <!-- What is left, beside the switch: not in the status line, which a phone cuts short. -->
          <span
            v-if="status(entry).balance"
            class="ms-row-value ms-row-balance tabular-nums"
            :class="status(entry).balance?.low && 'ms-warn'"
            :title="status(entry).balance?.label"
            :aria-label="status(entry).balance?.label"
            >{{ status(entry).balance?.text }}</span
          >
          <button
            v-if="entry.provider"
            type="button"
            role="switch"
            class="ui-switch"
            :aria-checked="true"
            :aria-label="t('settings.channels.enableNamedAria', { name: entry.provider.name })"
            :disabled="switching.has(entry.id)"
            @click="setEnabled(entry.provider, false)"
          />
          <!-- The official channel has no switch: its place is kept so the columns align. -->
          <span v-else class="ui-switch invisible" aria-hidden="true" />
          <ChevronRight :size="16" class="ms-chevron" aria-hidden="true" />
        </div>
      </MotionList>
    </section>

    <section v-if="!providers.length" class="ms-group" aria-labelledby="ch-own-empty">
      <p id="ch-own-empty" class="ms-group-note !mt-0 mb-1">
        {{ t('settings.channels.ownEmptyNote') }}
      </p>
      <div class="ms-rows">
        <button type="button" class="ms-row ms-action ms-action-add" @click="nav.open(['new'])">
          <Plus :size="16" />{{ t('settings.channels.addChannel') }}
        </button>
      </div>
    </section>

    <section v-if="disabled.length" class="ms-group" aria-labelledby="ch-disabled">
      <div class="ms-group-head">
        <h3 id="ch-disabled" class="ms-group-title">{{ t('settings.channels.statusDisabled') }}</h3>
      </div>
      <MotionList class="ms-rows">
        <div
          v-for="provider in disabled"
          :key="provider.id"
          :data-just-created="provider.id === fresh || undefined"
          class="ms-row ms-row-link ms-row-dim"
        >
          <!-- The handle's place, so the avatars line up with the rows above. -->
          <span v-if="!q" class="ms-handle invisible" aria-hidden="true" />
          <ChannelAvatar
            :name="provider.name"
            :base-url="provider.baseUrl"
            :preset-id="provider.presetId"
          />
          <span class="ms-row-main">
            <span class="ms-row-title"
              ><span
                ><button
                  type="button"
                  class="ms-row-hit ms-title-link"
                  @click="nav.open([provider.id])"
                >
                  {{ provider.name }}
                </button></span
              ><span v-if="officialOf(provider)" class="ms-badge" :title="officialOf(provider)">{{
                t('settings.channels.officialBadge')
              }}</span></span
            >
            <span class="ms-row-sub">
              <RowWarn v-if="unlinked(provider)" @click="openUnlinked(provider)">
                {{ t('settings.channels.unlinkedCount', { count: unlinked(provider) }) }}
              </RowWarn>
              <span>{{ status({ id: provider.id, provider }).text }}</span>
            </span>
          </span>
          <button
            type="button"
            role="switch"
            class="ui-switch"
            :aria-checked="false"
            :aria-label="t('settings.channels.enableNamedAria', { name: provider.name })"
            :disabled="switching.has(provider.id)"
            @click="setEnabled(provider, true)"
          />
          <ChevronRight :size="16" class="ms-chevron" aria-hidden="true" />
        </div>
      </MotionList>
    </section>
    <p
      v-if="q && !enabled.length && !disabled.length"
      class="px-3 py-8 text-center text-xs text-ink-3"
    >
      {{ t('settings.channels.noMatchingChannels') }}
    </p>

    <section class="ms-group">
      <button type="button" class="ms-btn ms-btn-lg ms-btn-danger" @click="reset">
        <RotateCcw :size="16" />{{ t('settings.channels.resetChannels') }}
      </button>
      <p class="ms-group-note">{{ t('settings.channels.resetChannelsNote') }}</p>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { storeToRefs } from 'pinia'
import { useDeploymentUI } from '@/extensions/ui'
import { t } from '@/shared/i18n'
import { ChevronRight, GripVertical, Plus, RotateCcw, Search } from '@/shared/icons'
import MotionList from '@/shared/ui/MotionList.vue'
import {
  bindingKey,
  isUnlinked,
  useChannelOrder,
  useProviderStore,
  type ChannelEntry,
  type Provider,
} from '@/features/provider'
import { useMachineStore } from '@/features/machines'
import { useRefreshOnOpen } from '../ui/useRefreshOnOpen'
import { useReorder } from '../ui/useReorder'
import { useJustCreated } from '../ui/useJustCreated'
import { confirmAction } from '../ui/confirm'
import ChannelAvatar from '../ui/ChannelAvatar.vue'
import RowWarn from '../ui/RowWarn.vue'
import { useSettingsNav } from '../useSettingsNav'
import { errorText } from '../errorText'
import {
  channelBlocked,
  executionLabel,
  formatLabel,
  hostName,
  officialBalance,
  rowBalance,
  type RowBalance,
} from '@/features/settings/channels/channelRules'
import { presetDisplayName } from '@/features/settings/channels/presetDisplay'

const nav = useSettingsNav()
const ui = useDeploymentUI()
const providerStore = useProviderStore()
const { providers } = storeToRefs(providerStore)
const machineStore = useMachineStore()
const { entries, moveChannel } = useChannelOrder()

useRefreshOnOpen()

const nameOf = (e: ChannelEntry) => (e.official ? e.official.name : e.provider.name)

// Searchable past 8 channels, as the model list; dragging is off while filtered.
const searchable = computed(() => entries.value.length > 8)
const query = ref('')
const q = computed(() => (searchable.value ? query.value.trim().toLowerCase() : ''))
const hit = (e: ChannelEntry) =>
  !q.value ||
  [nameOf(e), hostName(e.provider?.baseUrl ?? '')].some((t) => t.toLowerCase().includes(q.value))

const enabled = computed(() =>
  entries.value.filter((e) => (e.official || e.provider.enabled) && hit(e))
)
const disabled = computed(() =>
  providers.value.filter((p) => !p.enabled && hit({ id: p.id, provider: p }))
)

// IDs the channel offers that no model is linked to: not selectable in chat until linked.
const unlinked = (p: Provider) => p.bindings.filter(isUnlinked).length
const openUnlinked = (p: Provider) => {
  const first = p.bindings.find(isUnlinked)
  if (first) nav.open([p.id, 'binding', bindingKey(first)])
}

// One line under the name: where it is, what it offers, where it sends from, and whether it can now.
const modelCountText = (count: number) =>
  count === 1
    ? t('settings.channels.modelCountOne')
    : t('settings.channels.modelCountLabel', { count })

const status = (
  e: ChannelEntry
): { text: string; lamp?: string; warn?: boolean; balance?: RowBalance } => {
  if (e.official) {
    const b = officialBalance(e.official)
    let balance = b ? rowBalance(b) : undefined
    if (balance && e.official.balance !== null) {
      const custom = ui.value?.formatChannelBalance?.({
        id: e.official.id,
        balance: e.official.balance,
        currency: e.official.currency,
      })
      if (custom) {
        balance = {
          text: custom,
          low: balance.low,
          label: balance.low
            ? t('settings.channels.balanceLowLabel', { amount: custom })
            : t('settings.channels.balanceAccountSeg', { amount: custom }),
        }
      }
    }
    return balance?.low
      ? { text: t('settings.channels.officialExhaustedSkipped'), warn: true, balance }
      : {
          text: modelCountText(e.official.models.length),
          balance,
        }
  }
  const p = e.provider
  const blocked = channelBlocked(p, machineStore.machines, machineStore.loaded)
  if (blocked && p.enabled)
    return {
      text: t('settings.channels.statusBlockedSkipped', { reason: blocked }),
      lamp: 'ms-lamp-off',
      warn: true,
    }
  const parts = [
    hostName(p.baseUrl),
    modelCountText(p.bindings.length),
    p.supportedFormats[0] ? formatLabel(p.supportedFormats[0]) : '',
  ].filter(Boolean)
  const balance = balanceOf(p)
  if (p.executionMode === 'server') return { text: parts.join(' · '), balance }
  parts.push(executionLabel(p, machineStore.machines))
  const ready = p.executionMode === 'machine' && p.enabled && machineStore.loaded
  return { text: parts.join(' · '), lamp: ready ? 'ms-lamp-ok' : undefined, balance }
}

// A known channel's balance sits beside its switch: read in the background for the enabled
// ones with a key, once both the channels and the known list have arrived (one read in the
// last few minutes is kept). While it is read, or when it cannot be, nothing is shown.
onMounted(() => void providerStore.loadPresets())
watch(
  () => providers.value.filter((p) => p.enabled && providerStore.reportsBalance(p)),
  (ps) => ps.forEach((p) => void providerStore.loadBalance(p)),
  { immediate: true }
)
// A known channel at its own address is marked 官方; its title says whose. One moved to
// another address (a proxy of the user's) is a plain channel, and unmarked.
const officialOf = (p: Provider | undefined) => {
  const known = p && providerStore.presetOf(p.presetId)
  return known
    ? t('settings.channels.officialAddressTitle', { name: presetDisplayName(known) })
    : ''
}
const balanceOf = (p: Provider) => {
  const b = p.enabled && providerStore.balances[p.id]?.value
  return b ? rowBalance(b) : undefined
}

const fresh = useJustCreated()

// Enabled rows are a view of the whole order: move within it by ids.
const reorder = useReorder(
  (from, to) => {
    const a = enabled.value[from]
    const b = enabled.value[to]
    if (a && b) moveChannel(a.id, b.id)
  },
  () => enabled.value.length
)

const error = ref('')
// A switch stays where it is until the server confirms.
const switching = reactive(new Set<string>())
const setEnabled = async (p: Provider, on: boolean) => {
  error.value = ''
  switching.add(p.id)
  try {
    await providerStore.setProviderEnabled(p.id, on)
  } catch (err) {
    error.value = errorText(
      on
        ? t('settings.channels.enableFailed', { name: p.name })
        : t('settings.channels.disableFailed', { name: p.name }),
      err
    )
  } finally {
    switching.delete(p.id)
  }
}

const reset = async () => {
  const n = providers.value.length
  const ok = await confirmAction({
    title: t('settings.channels.resetConfirmTitle'),
    body: n
      ? t('settings.channels.resetConfirmBodyCount', { count: n })
      : t('settings.channels.resetConfirmBodyEmpty'),
    confirm: n
      ? t('settings.channels.resetConfirmCountBtn', { count: n })
      : t('settings.channels.resetConfirmBtn'),
    danger: true,
  })
  if (!ok) return
  error.value = ''
  try {
    await providerStore.resetToDefaults()
  } catch (err) {
    error.value = errorText(t('settings.channels.resetFailed'), err)
  }
}
</script>
