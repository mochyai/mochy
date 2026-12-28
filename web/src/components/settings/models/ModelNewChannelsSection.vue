<template>
  <!-- A new model's channels, added with it: each checked one takes an ID of its own, the
       channel's closest to the model's ID first. The row toggles it; 更改 above the row's
       hit area picks another ID. -->
  <section class="ms-group" aria-labelledby="model-new-channels">
    <div class="ms-group-head">
      <h3 id="model-new-channels" class="ms-group-title tabular-nums">
        渠道 · 已选 {{ Object.keys(picks).length }}/{{ owned.length }}
      </h3>
    </div>
    <div class="ms-rows" role="group" aria-labelledby="model-new-channels">
      <div
        v-for="p in owned"
        :key="p.id"
        class="ms-row ms-row-link ms-row-single"
        :class="!p.enabled && 'ms-row-dim'"
      >
        <button
          type="button"
          role="checkbox"
          class="ms-row-hit"
          :aria-checked="p.id in picks"
          @click="emit('toggle', p)"
        >
          <span class="ms-check" :data-on="p.id in picks" aria-hidden="true"
            ><Check v-if="p.id in picks" :size="12"
          /></span>
          <ChannelAvatar :name="p.name" :base-url="p.baseUrl" :preset-id="p.presetId" size="sm" />
          <span class="ms-row-main">
            <span class="ms-row-title">
              <span>{{ p.name }}</span>
              <span v-if="!p.enabled" class="text-xs text-ink-2">未启用</span>
            </span>
            <template v-if="p.id in picks">
              <span v-if="apiIdOf(p)" class="ms-row-sub">
                <span class="shrink-0">渠道内 ID</span>
                <AgentAvatar :model-id="apiIdOf(p)" size="xs" :mark="false" class="shrink-0" />
                <span class="font-mono text-ink-2">{{ apiIdOf(p) }}</span>
              </span>
              <span v-if="channelIdProblem(p, apiIdOf(p))" class="ms-row-sub pick-problem">
                <AlertCircle :size="12" class="shrink-0" /><span>{{
                  channelIdProblem(p, apiIdOf(p))
                }}</span>
              </span>
            </template>
          </span>
        </button>
        <button
          v-if="p.id in picks"
          type="button"
          class="ms-btn ms-btn-quiet pick-change"
          aria-haspopup="dialog"
          :aria-label="`更改 ${p.name} 的渠道内 ID`"
          @click="openSheet(p)"
        >
          更改
        </button>
      </div>
    </div>
    <p class="ms-group-note">
      勾选的渠道与模型一并添加；渠道内 ID 默认取渠道中与模型 ID 对应的一个，可点「更改」修改。
    </p>
    <ChannelIdSheet
      v-if="changing"
      :open="sheetOpen"
      :channel="changing"
      :model="target"
      :model-value="apiIdOf(changing)"
      :list="listed[changing.id]"
      @update:model-value="setPick"
      @retry="emit('retryList', changing)"
      @close="sheetOpen = false"
    />
  </section>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { AlertCircle, Check } from '@/shared/icons'
import AgentAvatar from '@/shared/ui/AgentAvatar.vue'
import { channelIdProblem, type Provider } from '@/features/provider'
import type { Named } from '@/features/settings/channels/modelMatch'
import ChannelAvatar from '../ui/ChannelAvatar.vue'
import ChannelIdSheet, { type ChannelList } from './ChannelIdSheet.vue'

defineProps<{
  owned: Provider[]
  picks: Record<string, string | null>
  target: Named
  listed: Record<string, ChannelList>
  apiIdOf: (p: Provider) => string
}>()

const emit = defineEmits<{
  (e: 'toggle', provider: Provider): void
  (e: 'setPick', providerId: string, apiId: string): void
  (e: 'retryList', provider: Provider): void
}>()

// The channel whose ID the sheet changes; kept once it closes, so it can close as it opened.
const changing = ref<Provider | null>(null)
const sheetOpen = ref(false)
const openSheet = (p: Provider) => {
  changing.value = p
  sheetOpen.value = true
}
const setPick = (id: string) => {
  if (changing.value) emit('setPick', changing.value.id, id)
}
</script>

<style scoped>
/* 更改 sits above the row's hit area, as a row's switch does. */
.pick-change {
  position: relative;
  z-index: 1;
  flex-shrink: 0;
  min-height: 28px;
  padding: 0 12px;
  font-size: var(--text-xs);
}
.pick-problem {
  color: var(--danger-ink);
}
</style>
