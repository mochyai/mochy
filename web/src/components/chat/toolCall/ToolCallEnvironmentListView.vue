<script setup lang="ts">
import { computed } from 'vue'
import { t, type PlainMessageKey } from '@/shared/i18n'
import { Laptop, Server } from '@/shared/icons'
import { useInnerFold, useToolInnerFoldForceOpen } from './useToolAutoDisclosure'
import ToolInnerFold from './toolFold/ToolInnerFold.vue'
import ToolCallDivider from './toolShell/ToolCallDivider.vue'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'
import type {
  FriendlyEnvironmentListView,
  FriendlyEnvironmentState,
} from './environmentTools/environmentToolView'

const props = defineProps<{
  list: FriendlyEnvironmentListView
}>()

const FOLDED_ROWS = 4
const FOLDED_HEIGHT = 'calc(4 * 1.25rem + 0.625rem)'
const open = useInnerFold('env-list')
const forceOpen = useToolInnerFoldForceOpen()

const STATE_LABEL_KEYS: Record<Exclude<FriendlyEnvironmentState, ''>, PlainMessageKey> = {
  offline: 'tools.env.stateOffline',
  mounted: 'tools.env.stateMounted',
  unmounted: 'tools.env.stateUnmounted',
}

// Keep the active environment in the first four rows so a folded list never hides it.
const ordered = computed(() => {
  const { environments, currentId } = props.list
  if (!currentId) return environments
  const idx = environments.findIndex((env) => env.id === currentId)
  const current = environments[idx]
  if (idx < FOLDED_ROWS || !current) return environments
  return [current, ...environments.slice(0, idx), ...environments.slice(idx + 1)]
})
const foldable = computed(() => ordered.value.length > FOLDED_ROWS)
const shownRows = (restingFolded: boolean) =>
  restingFolded ? ordered.value.slice(0, FOLDED_ROWS + 1) : ordered.value
const hiddenCount = computed(() =>
  Math.max(
    0,
    ordered.value.length -
      (foldable.value && !open.value && !forceOpen.value ? FOLDED_ROWS : ordered.value.length)
  )
)
</script>

<template>
  <ToolCallPanel class="space-y-1">
    <div v-if="list.environments.length === 0" class="text-ink-3">
      {{ list.allSessions ? t('tools.env.emptyAll') : t('tools.env.emptySession') }}
    </div>
    <template v-else>
      <div class="text-meta text-ink-3">
        {{ t('tools.env.totalCount', { count: list.environments.length })
        }}<template v-if="hiddenCount > 0"> · +{{ hiddenCount }}</template>
      </div>
      <ToolCallDivider tight />
      <ToolInnerFold
        v-slot="{ restingFolded }"
        v-model:open="open"
        :collapsible="foldable"
        :folded-height="FOLDED_HEIGHT"
        toggle="below"
      >
        <ul class="space-y-0.5">
          <li
            v-for="env in shownRows(restingFolded)"
            :key="env.id"
            class="flex min-w-0 items-center gap-1.5 text-ink-3"
          >
            <component
              :is="env.isMachine ? Laptop : Server"
              class="h-3 w-3 shrink-0 text-ink-3"
              aria-hidden="true"
            />
            <span class="min-w-0 shrink truncate text-ink-soft" :title="env.id">
              {{ env.name || env.id }}
            </span>
            <span
              v-if="list.currentId && list.currentId === env.id"
              class="shrink-0 text-accent-ink"
              >{{ t('tools.env.current') }}</span
            >
            <span v-if="env.platform" class="min-w-0 truncate font-mono" :title="env.platform">
              {{ env.platform }}
            </span>
            <span
              v-if="env.state"
              class="ml-auto shrink-0 rounded-sm bg-fill-1 px-1 py-0.5 text-xs leading-none"
              :class="env.state === 'mounted' ? 'text-ink-soft' : 'text-ink-2'"
            >
              {{ t(STATE_LABEL_KEYS[env.state]) }}
            </span>
          </li>
        </ul>
      </ToolInnerFold>
    </template>
  </ToolCallPanel>
</template>
