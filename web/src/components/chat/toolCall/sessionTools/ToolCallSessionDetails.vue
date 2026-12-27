<script setup lang="ts">
import { computed, useId } from 'vue'
import { t } from '@/shared/i18n'
import { ChevronRight, Pin, User } from '@/shared/icons'
import AgentSymbol from '@/shared/ui/AgentSymbol.vue'
import ToolCallDetailsTransition from '../ToolCallDetailsTransition.vue'
import ToolInnerFold from '../toolFold/ToolInnerFold.vue'
import ToolCallKvRow from '../toolShell/ToolCallKvRow.vue'
import ToolCallPanel from '../toolShell/ToolCallPanel.vue'
import { useInnerFold } from '../useToolAutoDisclosure'
import type { SessionToolView } from './sessionToolView'
import ToolStreamText from '../../toolStream/ToolStreamText.vue'

const props = defineProps<{ view: SessionToolView; argsStreaming?: boolean }>()
const hasSummary = computed(() => props.view.rows.some((row) => row.field === 'summary'))
const bodyOpen = useInnerFold('session-message-open', () => false)
const plainBodyOpen = useInnerFold('session-message-body')
const bodyId = useId()
const isLongBody = (text: string) => text.split(/\r?\n/).length > 3 || text.length > 300
</script>

<template>
  <ToolCallPanel>
    <ul class="space-y-1.5">
      <li v-for="(row, index) in view.rows" :key="index">
        <div v-if="view.tool === 'ListSessions'" class="flex items-center gap-2">
          <span class="min-w-0 flex-1 truncate text-ink-soft" :title="row.value">{{
            row.value
          }}</span>
          <Pin
            v-if="row.pinned"
            class="h-2.5 w-2.5 shrink-0 text-ink-3"
            :aria-label="t('tools.session.pinAria')"
          />
        </div>
        <template v-else-if="row.field === 'message' && hasSummary">
          <button
            type="button"
            class="flex cursor-pointer items-center gap-1.5 text-ink-3 hover:text-ink"
            :aria-expanded="bodyOpen"
            :aria-controls="bodyId"
            @click="bodyOpen = !bodyOpen"
          >
            <ChevronRight
              class="h-3 w-3 shrink-0 transition-transform duration-150"
              :class="bodyOpen && 'rotate-90'"
              aria-hidden="true"
            />
            <span>{{ t('tools.session.body') }}</span>
          </button>
          <ToolCallDetailsTransition flow>
            <div v-show="bodyOpen" :id="bodyId" class="flow-root">
              <p
                class="mt-1 whitespace-pre-wrap pl-4.5 leading-5 text-ink-2 [overflow-wrap:anywhere]"
              >
                <ToolStreamText :text="row.value" :streaming="argsStreaming" />
              </p>
            </div>
          </ToolCallDetailsTransition>
        </template>
        <ToolCallKvRow
          v-else-if="view.tool === 'SendMessage' && row.field === 'message'"
          :label="row.label"
        >
          <ToolInnerFold
            v-model:open="plainBodyOpen"
            :collapsible="isLongBody(row.value)"
            folded-height="calc(2.6 * 1.25rem)"
            class="min-w-0 flex-1"
          >
            <span
              class="block min-w-0 whitespace-pre-wrap break-words pr-[var(--fold-reserve,0px)] text-ink-soft"
              ><ToolStreamText :text="row.value" :streaming="argsStreaming"
            /></span>
          </ToolInnerFold>
        </ToolCallKvRow>
        <ToolCallKvRow v-else :label="row.role ? undefined : row.label">
          <template v-if="row.role" #label>
            <span class="flex shrink-0 items-center text-ink-3" :aria-label="row.label">
              <AgentSymbol v-if="row.role === 'assistant'" :size="12" paused aria-hidden="true" />
              <User v-else class="h-3 w-3" :stroke-width="1.8" aria-hidden="true" />
              {{ t('common.colonSep') }}
            </span>
          </template>
          <span
            :class="view.tool === 'ReadSession' && 'line-clamp-2'"
            class="min-w-0 whitespace-pre-wrap break-words text-ink-soft"
            ><ToolStreamText
              v-if="view.tool === 'SendMessage' && row.field"
              :text="row.value"
              :streaming="argsStreaming"
            /><template v-else>{{ row.value }}</template></span
          >
        </ToolCallKvRow>
      </li>
    </ul>
  </ToolCallPanel>
</template>
