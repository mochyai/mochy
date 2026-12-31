<template>
  <div class="ms-body">
    <p class="ms-lead">
      {{ t('settings.agents.lead') }}
    </p>
    <p v-if="loadFailed" role="alert" class="ms-error mx-2 -mt-2 mb-4">
      {{ t('settings.agents.loadFailed')
      }}<button type="button" class="ms-link" @click="load">
        {{ t('settings.agents.retry') }}
      </button>
    </p>

    <div v-if="searchable" class="relative mb-3 px-2">
      <Search
        :size="14"
        class="pointer-events-none absolute left-5 top-1/2 -translate-y-1/2 text-ink-3"
      />
      <input
        v-model="query"
        class="ms-input surface-input !pl-9"
        type="search"
        :placeholder="t('settings.agents.searchPlaceholder')"
        :aria-label="t('settings.agents.searchPlaceholder')"
      />
    </div>

    <!-- Each row's name is its link, stretched over the row; the handle and a warning under
         the name are controls of their own above it. Dragging is off while filtered. -->
    <MotionList v-if="agents.length" class="ms-rows" data-reorder-list>
      <div
        v-for="(agent, index) in shown"
        :key="agent.id"
        :data-just-created="agent.id === fresh || undefined"
        data-drag-item
        class="ms-row ms-row-link"
        :class="!q && reorder.itemClass(index)"
      >
        <button
          v-if="!q"
          type="button"
          class="ms-handle"
          data-reorder-handle
          :aria-label="t('settings.agents.reorderAria', { name: agent.name, position: index + 1 })"
          @pointerdown="reorder.onPointerDown($event, index)"
          @keydown="reorder.onHandleKey($event, index)"
        >
          <GripVertical :size="14" />
        </button>
        <AgentAvatar :model-id="agent.model || undefined" size="lg" />
        <span class="ms-row-main">
          <span class="ms-row-title"
            ><span
              ><button type="button" class="ms-row-hit ms-title-link" @click="nav.open([agent.id])">
                {{ agent.name }}
              </button></span
            ></span
          >
          <span class="ms-row-sub">
            <RowWarn v-if="warningOf(agent)" @click="nav.open([agent.id, 'model'])">
              {{ warningOf(agent) }}
            </RowWarn>
            <span v-else>{{ summaryOf(agent) }}</span>
          </span>
        </span>
        <ChevronRight :size="16" class="ms-chevron" aria-hidden="true" />
      </div>
    </MotionList>
    <p v-if="agents.length && !shown.length" class="px-3 py-8 text-center text-xs text-ink-3">
      {{ t('settings.agents.noMatching') }}
    </p>
    <div v-if="!agents.length && !isLoading" class="ms-rows">
      <button type="button" class="ms-row ms-action ms-action-add" @click="nav.open(['new'])">
        <Plus :size="16" />{{ t('settings.agents.addAgent') }}
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { ChevronRight, GripVertical, Plus, Search } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import MotionList from '@/shared/ui/MotionList.vue'
import AgentAvatar from '@/shared/ui/AgentAvatar.vue'
import { useAgentManagement, useAgentStore, type Agent } from '@/features/agent'
import { agentSummary, agentWarning, modelNameOf } from '@/features/settings/agents/agentRules'
import { useReorder } from '../ui/useReorder'
import { useJustCreated } from '../ui/useJustCreated'
import RowWarn from '../ui/RowWarn.vue'
import { useSettingsNav } from '../useSettingsNav'
import { useFreshModelWorld } from '../models/useFreshModelWorld'

const { t } = useI18n()
const nav = useSettingsNav()
const store = useAgentStore()
const { agents, isLoading, loadAgents } = useAgentManagement()
const world = useFreshModelWorld()

const loadFailed = ref(false)
const load = async () => {
  loadFailed.value = false
  loadFailed.value = !(await loadAgents())
}
onMounted(load)

const summaryOf = (a: Agent) =>
  agentSummary(world.value, { model: a.model ?? '', thinking: a.thinking, tools: a.tools ?? [] })
const warningOf = (a: Agent) => agentWarning(world.value, a.model ?? '')

// Searchable past 8 Agents, as the other lists.
const searchable = computed(() => agents.value.length > 8)
const query = ref('')
const q = computed(() => (searchable.value ? query.value.trim().toLowerCase() : ''))
const shown = computed(() =>
  agents.value.filter(
    (a) =>
      !q.value ||
      [a.name, a.description ?? '', modelNameOf(world.value, a.model ?? '')].some((t) =>
        t.toLowerCase().includes(q.value)
      )
  )
)

const fresh = useJustCreated()

const reorder = useReorder(
  (from, to) => store.reorderAgent(from, to),
  () => agents.value.length
)
</script>
