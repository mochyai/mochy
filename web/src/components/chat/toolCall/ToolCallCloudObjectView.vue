<script setup lang="ts">
import { computed } from 'vue'
import { locale, t } from '@/shared/i18n'
import { ArrowUpRight, Link } from '@/shared/icons'
import type { FriendlyCloudObjectView } from './toolCallFriendly'
import { formatBytes, formatDuration } from './toolCallFormat'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'

const props = defineProps<{
  object: FriendlyCloudObjectView
}>()

const expiry = computed(() => {
  if (props.object.expiresInSeconds > 0) {
    return t('tools.call.validWithin', {
      duration: formatDuration(props.object.expiresInSeconds * 1000),
    })
  }
  return props.object.permanent ? t('tools.call.permanent') : ''
})

function formatModTime(value: string): string {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return date.toLocaleString(locale.value, { dateStyle: 'medium', timeStyle: 'short' })
}

const infoLine = computed(() =>
  [
    formatBytes(props.object.size),
    props.object.contentType,
    props.object.modTime ? formatModTime(props.object.modTime) : '',
  ]
    .filter(Boolean)
    .join(' · ')
)
</script>

<template>
  <ToolCallPanel padding="bar">
    <div v-if="object.action === 'link'" class="flex min-w-0 items-center gap-1.5">
      <a
        :href="object.url"
        target="_blank"
        rel="noopener noreferrer"
        class="inline-flex min-w-0 items-center gap-1 rounded-sm text-ink-soft underline-offset-2 hover:underline"
      >
        <Link class="h-3 w-3 shrink-0 text-ink-3" aria-hidden="true" />
        <span class="min-w-0 truncate font-mono">{{ object.host }}</span>
        <ArrowUpRight class="h-3 w-3 shrink-0 text-ink-3" aria-hidden="true" />
        <span class="sr-only">{{ t('tools.call.opensNewTab') }}</span>
      </a>
      <span v-if="expiry" class="shrink-0 text-ink-3">· {{ expiry }}</span>
    </div>
    <div v-else class="text-meta text-ink-3">
      {{ infoLine }}
    </div>
  </ToolCallPanel>
</template>
