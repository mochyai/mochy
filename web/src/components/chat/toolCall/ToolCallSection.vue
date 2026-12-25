<script setup lang="ts">
import { computed } from 'vue'
import CollapsibleContent from './CollapsibleContent.vue'
import ToolCallDivider from './toolShell/ToolCallDivider.vue'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'
import { cachedFormatValue, isMultiline, isPlainObject, isCollapsible } from './toolCallFormat'
import ToolStreamText from '../toolStream/ToolStreamText.vue'

const props = defineProps<{
  label?: string
  data: unknown
  streaming?: boolean
  nested?: boolean
  retainPrefix?: string
  depth?: number
}>()

const MAX_NESTED_DEPTH = 8
const currentDepth = computed(() => props.depth ?? 0)
const scopePrefix = computed(() => props.retainPrefix || props.label || 'section')

const entries = computed<[string, unknown][] | null>(() => {
  if (isPlainObject(props.data)) {
    const items = Object.entries(props.data)
    return items.length ? items : null
  }
  if (Array.isArray(props.data) && props.data.length > 0) {
    return props.data.map((item, idx) => [`[${idx}]`, item])
  }
  return null
})

const isNestedContainer = (val: unknown): boolean =>
  currentDepth.value < MAX_NESTED_DEPTH &&
  ((isPlainObject(val) && Object.keys(val).length > 0) || (Array.isArray(val) && val.length > 0))
</script>

<template>
  <!-- Nested containers omit the outer card chrome and recurse to leaf fields. -->
  <div :class="nested ? undefined : 'min-w-0'">
    <div v-if="!nested && label" class="px-1 pt-0.5 pb-1">
      <span class="text-meta font-medium uppercase tracking-wider text-ink-3">{{ label }}</span>
    </div>
    <component
      :is="nested ? 'div' : ToolCallPanel"
      :class="nested ? 'border-l border-line pl-2.5' : 'mb-1 last:mb-0'"
    >
      <template v-if="entries">
        <template v-for="([key, val], idx) in entries" :key="key">
          <div
            :class="[
              'text-xs leading-5',
              idx > 0 ? 'pt-1.5' : '',
              idx < entries.length - 1 ? 'pb-1.5' : '',
            ]"
          >
            <template v-if="isNestedContainer(val)">
              <div class="mb-0.5 font-mono text-meta text-ink-3">{{ key }}</div>
              <ToolCallSection
                nested
                :retain-prefix="`${scopePrefix}:${key}`"
                :data="val"
                :streaming="streaming"
                :depth="currentDepth + 1"
              />
            </template>
            <template v-else-if="isMultiline(val)">
              <div class="mb-0.5 font-mono text-meta text-ink-3">{{ key }}</div>
              <CollapsibleContent
                :retain-name="`${scopePrefix}:${key}`"
                :text="cachedFormatValue(val)"
                :collapsible="isCollapsible(val)"
                :streaming="streaming"
                :content-class="`leading-5 text-ink-soft whitespace-pre-wrap [overflow-wrap:anywhere]${typeof val !== 'string' ? ' font-mono' : ''}`"
              />
            </template>
            <template v-else>
              <div v-if="isCollapsible(val)" class="min-w-0">
                <div class="flex min-w-0 gap-3">
                  <span class="shrink-0 font-mono text-meta text-ink-3">{{ key }}</span>
                </div>
                <CollapsibleContent
                  class="mt-0.5"
                  :retain-name="`${scopePrefix}:${key}`"
                  :text="cachedFormatValue(val)"
                  :collapsible="true"
                  :streaming="streaming"
                  content-class="text-xs leading-5 text-ink-soft [overflow-wrap:anywhere]"
                />
              </div>
              <div v-else class="flex min-w-0 items-baseline gap-3">
                <span class="shrink-0 font-mono text-meta text-ink-3">{{ key }}</span>
                <span class="min-w-0 text-ink-soft [overflow-wrap:anywhere]"
                  ><ToolStreamText :text="cachedFormatValue(val)" :streaming="streaming"
                /></span>
              </div>
            </template>
          </div>
          <ToolCallDivider v-if="idx < entries.length - 1" tight />
        </template>
      </template>
      <template v-else>
        <CollapsibleContent
          :retain-name="scopePrefix"
          :text="cachedFormatValue(data)"
          :collapsible="isCollapsible(data)"
          :streaming="streaming"
          content-class="text-xs leading-5 text-ink-soft whitespace-pre-wrap [overflow-wrap:anywhere]"
        />
      </template>
    </component>
  </div>
</template>
