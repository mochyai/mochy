<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/shared/i18n'
import ToolCallFavicon from './ToolCallFavicon.vue'
import ToolCallDivider from './toolShell/ToolCallDivider.vue'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'
import type { FriendlyWebFetchView } from './toolCallFriendly'
import ToolStreamText from '../toolStream/ToolStreamText.vue'

const props = defineProps<{
  webFetch: FriendlyWebFetchView
  isRunning?: boolean
  argsStreaming?: boolean
}>()

const hasPageName = computed(
  () => !!(props.webFetch.title || props.webFetch.host || props.webFetch.url)
)
const pageName = computed(
  () =>
    props.webFetch.title || props.webFetch.host || props.webFetch.url || t('tools.webFetch.reading')
)
</script>

<template>
  <ToolCallPanel>
    <div class="flex min-w-0 items-center gap-1.5">
      <ToolCallFavicon :host="webFetch.host" :favicon="webFetch.favicon" />
      <a
        v-if="webFetch.url"
        :href="webFetch.url"
        target="_blank"
        rel="noreferrer"
        class="truncate text-ink-soft underline-offset-2 hover:underline"
        :class="webFetch.prompt ? 'max-w-[60%] shrink-0' : 'min-w-0'"
      >
        <ToolStreamText :text="pageName" :streaming="argsStreaming" />
      </a>
      <span
        v-else
        class="truncate text-ink-3"
        :class="webFetch.prompt ? 'max-w-[60%] shrink-0' : 'min-w-0'"
      >
        <ToolStreamText v-if="hasPageName" :text="pageName" :streaming="argsStreaming" />
        <template v-else>{{ pageName }}</template>
      </span>
      <template v-if="webFetch.prompt">
        <span class="shrink-0 text-ink-3" aria-hidden="true">·</span>
        <span class="min-w-0 flex-1 truncate text-ink-3" :title="webFetch.prompt">
          <ToolStreamText :text="webFetch.prompt" :streaming="argsStreaming" />
        </span>
      </template>
    </div>

    <ToolCallDivider v-if="webFetch.noContent || webFetch.excerpt" />

    <div v-if="webFetch.noContent" class="text-meta text-ink-3">
      {{ t('tools.webFetch.noContent') }}
    </div>

    <p
      v-else-if="webFetch.excerpt"
      class="line-clamp-4 whitespace-pre-wrap text-xs leading-5 text-ink-soft"
    >
      {{ webFetch.excerpt }}
    </p>
  </ToolCallPanel>
</template>
