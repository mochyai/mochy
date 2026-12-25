<script setup lang="ts">
import { computed } from 'vue'
import type { ToolCallState } from '@/features/chat/types'
import type { ToolCallIndicatorStatus } from '@/features/chat/utils/toolCallDisplayStatus'
import CollapsibleContent from './CollapsibleContent.vue'
import ToolCallSection from './ToolCallSection.vue'
import ToolCallDivider from './toolShell/ToolCallDivider.vue'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'
import { cachedFormatValue, isCollapsible, isPlainObject } from './toolCallFormat'
import { provideRetainedScope } from '../retainedState'
import { useDisplaySequence } from '../messageBubble/useDisplaySequence'
import { useRawToolStream } from '../toolStream/useRawToolStream'

const props = defineProps<{
  toolCall: ToolCallState
  framed?: boolean
  hideHeader?: boolean
  toolCallCompact: boolean
  status: ToolCallIndicatorStatus
  parsedArgs?: unknown
  parsedResult?: unknown
  hasArgs?: boolean
  hasResult?: boolean
  blockArgs?: Array<[string, unknown]> | null
  displayInlineArgs?: string
  displayOutput?: string
  argsComplete?: boolean
  argsStreaming?: boolean
}>()

// A group bubble shows one raw view per call: each keeps its own folds.
provideRetainedScope(`raw:${props.toolCall.id}`)

const sequence = useDisplaySequence()
const fastForward = () => sequence?.tool(props.toolCall.id).fastForward === true
const ownStream =
  props.displayInlineArgs === undefined
    ? useRawToolStream(() => props.toolCall, { fastForward })
    : undefined

const resolvedParsedArgs = computed(() =>
  ownStream ? ownStream.parsedArgs.value : props.parsedArgs
)
const resolvedParsedResult = computed(() =>
  ownStream ? ownStream.parsedResult.value : props.parsedResult
)
const resolvedHasArgs = computed(() =>
  ownStream ? ownStream.hasArgs.value : Boolean(props.hasArgs)
)
const resolvedHasResult = computed(() =>
  ownStream ? ownStream.hasResult.value : Boolean(props.hasResult)
)
const resolvedBlockArgs = computed(() =>
  ownStream ? ownStream.blockArgs.value : (props.blockArgs ?? null)
)
const resolvedDisplayInlineArgs = computed(() =>
  ownStream ? ownStream.displayInlineArgs.value : (props.displayInlineArgs ?? '')
)
const resolvedDisplayOutput = computed(() =>
  ownStream ? ownStream.displayOutput.value : (props.displayOutput ?? '')
)
const resolvedArgsComplete = computed(() =>
  ownStream ? ownStream.argsComplete.value : (props.argsComplete ?? true)
)
const resolvedArgsStreaming = computed(() =>
  ownStream ? ownStream.argsStreaming.value : props.argsStreaming
)

const isNestedContainer = (val: unknown): boolean =>
  (isPlainObject(val) && Object.keys(val).length > 0) || (Array.isArray(val) && val.length > 0)

const statusDotClass = computed(() => {
  switch (props.status) {
    case 'running':
      return 'bg-lamp-run tool-status-running'
    case 'waiting':
      return 'bg-primary'
    case 'done':
      return 'bg-lamp-ok'
    case 'error':
      return 'bg-lamp-err'
    default:
      return ''
  }
})
</script>

<template>
  <!-- Compact mode (E1 terminal block): brand left-rail + mono, args demoted
       to a faint subtitle line under the tool name, output below a divider. -->
  <template v-if="toolCallCompact">
    <component
      :is="framed ? 'div' : ToolCallPanel"
      :mono="!framed || undefined"
      :class="framed ? 'font-mono tool-term' : undefined"
    >
      <!-- Title row (inline flow so the args continue on the same line after
           the name and wrap full-width if long): status dot + prompt + tool
           name + faint inline scalar args. When hosted under ToolCallHeader
           (hideHeader), omit the duplicate dot and tool name. -->
      <div
        v-if="!hideHeader || resolvedDisplayInlineArgs"
        class="text-xs leading-5 [overflow-wrap:anywhere]"
      >
        <template v-if="!hideHeader">
          <span
            :class="['inline-block w-1.5 h-1.5 rounded-full align-middle mr-1.5', statusDotClass]"
          />
          <span class="text-ink-3">›</span>
          <span class="text-ink-2 ml-1">{{ toolCall.name }}</span>
        </template>
        <!-- Args subtitle, typewriter-smoothed. inlineArgsText uses real spaces
             and " · " separators (no margin-only gaps) so the line can break
             BETWEEN args instead of gluing the whole run into one unbreakable
             block. -->
        <span
          v-if="resolvedDisplayInlineArgs"
          class="text-meta text-ink-3 whitespace-pre-wrap"
          :class="hideHeader ? '' : 'ml-3.5'"
          >{{ resolvedDisplayInlineArgs
          }}<span v-if="!resolvedArgsComplete" class="tool-args-cursor" aria-hidden="true"
        /></span>
      </div>

      <!-- Complex args: each as a labelled collapsible block under the subtitle -->
      <div
        v-if="resolvedBlockArgs?.length"
        class="space-y-1"
        :class="[
          hideHeader ? '' : 'ml-[14px]',
          !hideHeader || resolvedDisplayInlineArgs ? 'mt-1' : '',
        ]"
      >
        <div v-for="[key, val] in resolvedBlockArgs" :key="'blk-' + key" class="text-xs">
          <div class="text-meta text-ink-3 mb-0.5">{{ key }}</div>
          <ToolCallSection
            v-if="isNestedContainer(val)"
            nested
            :retain-prefix="`args:${key}`"
            :data="val"
            :streaming="resolvedArgsStreaming"
          />
          <CollapsibleContent
            v-else
            :retain-name="`args:${key}`"
            :text="cachedFormatValue(val)"
            :collapsible="isCollapsible(val)"
            :streaming="resolvedArgsStreaming"
            content-class="text-ink-soft whitespace-pre-wrap [overflow-wrap:anywhere]"
          />
        </div>
      </div>

      <!-- Output: plain text below a hairline divider. Rule 4: stays hidden
           until the input typewriter is view-complete (argsComplete); then it
           appears and types in via the budget-mode channel (displayOutput). -->
      <ToolCallDivider
        v-if="
          resolvedHasResult &&
          resolvedArgsComplete &&
          (!hideHeader || resolvedDisplayInlineArgs || resolvedBlockArgs?.length)
        "
      />
      <CollapsibleContent
        v-if="resolvedHasResult && resolvedArgsComplete"
        retain-name="result"
        :text="resolvedDisplayOutput"
        :collapsible="isCollapsible(resolvedParsedResult)"
        :streaming="false"
        content-class="text-xs leading-5 text-ink-soft whitespace-pre-wrap [overflow-wrap:anywhere]"
      />
    </component>
  </template>

  <!-- Classic mode: tool name header + card sections -->
  <template v-else>
    <div v-if="!hideHeader" class="flex items-center gap-1.5 mb-1.5 ml-0.5">
      <span :class="['inline-block w-1.5 h-1.5 rounded-full shrink-0', statusDotClass]" />
      <span class="font-mono text-xs text-ink-2">{{ toolCall.name }}</span>
    </div>
    <div v-if="resolvedHasArgs || resolvedHasResult" class="space-y-1">
      <ToolCallSection
        v-if="resolvedHasArgs"
        label="Input"
        :data="resolvedParsedArgs"
        :streaming="resolvedArgsStreaming"
      />
      <ToolCallSection
        v-if="resolvedHasResult"
        label="Output"
        :data="resolvedParsedResult"
        :streaming="false"
      />
    </div>
  </template>
</template>
