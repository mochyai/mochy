<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/shared/i18n'
import { useInnerFold, useToolInnerFoldForceOpen } from './useToolAutoDisclosure'
import ToolInnerFold from './toolFold/ToolInnerFold.vue'
import ToolCallFavicon from './ToolCallFavicon.vue'
import ToolCallFileListTransition from './ToolCallFileListTransition.vue'
import ToolCallDivider from './toolShell/ToolCallDivider.vue'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'
import type { FriendlyWebSearchView } from './toolCallFriendly'
import { useToolCallFileListAnimation } from './useToolCallFileListAnimation'
import ToolStreamText from '../toolStream/ToolStreamText.vue'

const props = defineProps<{
  webSearch: FriendlyWebSearchView
  isRunning?: boolean
  argsStreaming?: boolean
  animateInitialFileList?: boolean
}>()

// Every result the client has, folded to four whole rows plus an optical half-peek of the
// fifth: a snippetless row is 1.625rem (mt-1.5 + py-0.5 + leading-4) and a 2-line row with
// snippet is 2.75rem, so sum the actual first four rows plus 1.125rem peek into the fifth.
const FOLDED_ROWS = 4
const foldedHeight = computed(() => {
  const firstFourRem = props.webSearch.results
    .slice(0, FOLDED_ROWS)
    .reduce((sum, r) => sum + (r.snippet ? 2.75 : 1.625), 0)
  return `${firstFourRem + 1.125}rem`
})
const open = useInnerFold('websearch')
const forceOpen = useToolInnerFoldForceOpen()
const foldable = computed(() => props.webSearch.results.length > FOLDED_ROWS)
const shownResults = (restingFolded: boolean) =>
  restingFolded ? props.webSearch.results.slice(0, FOLDED_ROWS + 1) : props.webSearch.results
// What the summary counts as more: the rows not shown whole.
const hiddenResultCount = computed(() =>
  Math.max(
    0,
    props.webSearch.resultCount -
      (foldable.value && !open.value && !forceOpen.value
        ? FOLDED_ROWS
        : props.webSearch.results.length)
  )
)
const resultListAnimation = useToolCallFileListAnimation({
  itemCount: computed(() => props.webSearch.results.length),
  isRunning: computed(() => props.isRunning),
  appear: computed(() => props.animateInitialFileList),
})

const resultSummary = computed(() => {
  if (props.isRunning && !props.webSearch.query) return t('tools.webSearch.readingQuery')
  if (props.isRunning && props.webSearch.results.length === 0) return t('tools.grep.searching')
  if (props.webSearch.noResults) return t('tools.webSearch.noResults')
  // No result data, nothing to summarize.
  if (props.webSearch.resultCount === 0) return ''
  return t('tools.webSearch.foundCount', { count: props.webSearch.resultCount })
})

const hasHeaderMeta = computed(
  () =>
    !!(
      props.webSearch.allowedDomains.length ||
      props.webSearch.blockedDomains.length ||
      resultSummary.value
    )
)

function escapeDomainPattern(domain: string): string {
  return domain.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}
</script>

<template>
  <ToolCallPanel class="space-y-1">
    <div
      v-if="webSearch.allowedDomains.length || webSearch.blockedDomains.length"
      class="flex min-w-0 flex-wrap items-center gap-1 text-meta text-ink-3"
    >
      <template v-if="webSearch.allowedDomains.length">
        <span
          v-for="(domain, di) in webSearch.allowedDomains"
          :key="`allow-${di}`"
          class="rounded-sm bg-fill-1 px-1 py-0.5 font-mono text-ink-3"
          >/<ToolStreamText :text="escapeDomainPattern(domain)" :streaming="argsStreaming" />/</span
        >
      </template>
      <template v-if="webSearch.blockedDomains.length">
        <span
          v-for="(domain, di) in webSearch.blockedDomains"
          :key="`block-${di}`"
          class="rounded-sm bg-fill-1 px-1 py-0.5 font-mono text-ink-3"
          >!/<ToolStreamText
            :text="escapeDomainPattern(domain)"
            :streaming="argsStreaming"
          />/</span
        >
      </template>
    </div>

    <div v-if="resultSummary" class="flex min-w-0 items-center gap-1.5 text-meta text-ink-3">
      <span>{{ resultSummary }}</span>
      <span v-if="hiddenResultCount > 0" class="text-ink-3"> · +{{ hiddenResultCount }} </span>
    </div>

    <ToolCallDivider
      v-if="hasHeaderMeta && (webSearch.noResults || webSearch.results.length > 0)"
      tight
    />

    <div v-if="webSearch.noResults" class="text-meta text-ink-3">
      {{ t('tools.webSearch.noResultsDetail') }}
    </div>

    <ToolInnerFold
      v-else
      v-slot="{ restingFolded }"
      v-model:open="open"
      :collapsible="foldable"
      :folded-height="foldedHeight"
      toggle="below"
    >
      <ToolCallFileListTransition
        class="space-y-1.5"
        :is-running="isRunning"
        :animate="resultListAnimation.shouldAnimate.value"
        :appear="resultListAnimation.shouldAppear.value"
        @settled="resultListAnimation.settled"
      >
        <a
          v-for="result in shownResults(restingFolded)"
          :key="result.id"
          :href="result.url"
          target="_blank"
          rel="noreferrer"
          class="-mx-1 flex min-w-0 items-start gap-1.5 rounded-sm px-1 py-0.5 text-xs leading-4 transition-colors hover:bg-fill-1"
        >
          <ToolCallFavicon
            :host="result.host"
            icon-class="mt-0.5 h-3.5 w-3.5 shrink-0 rounded-sm object-contain"
            fallback-class="mt-0.5 h-3.5 w-3.5 shrink-0 text-ink-3"
          />
          <span class="min-w-0 flex-1">
            <span class="block truncate text-ink-soft">{{ result.title }}</span>
            <span
              v-if="result.snippet"
              class="mt-0.5 block truncate text-meta leading-4 text-ink-3"
            >
              {{ result.snippet }}
            </span>
          </span>
        </a>
      </ToolCallFileListTransition>
    </ToolInnerFold>
  </ToolCallPanel>
</template>
