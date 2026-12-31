<script setup lang="ts">
import { t } from '@/shared/i18n'
import { Folder, Laptop, Server } from '@/shared/icons'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'
import type { FriendlyEnvironmentInfo } from './environmentTools/environmentToolView'

defineProps<{
  info: FriendlyEnvironmentInfo
}>()
</script>

<template>
  <ToolCallPanel class="space-y-1">
    <div class="flex min-w-0 items-center gap-1.5 text-ink-3">
      <component
        :is="info.isMachine ? Laptop : Server"
        class="h-3 w-3 shrink-0 text-ink-3"
        aria-hidden="true"
      />
      <span class="shrink-0 text-ink-soft">
        {{ info.isMachine ? t('tools.env.myComputer') : t('tools.env.container') }}
      </span>
      <span v-if="info.platform" class="min-w-0 truncate font-mono" :title="info.platform">
        {{ info.platform }}
      </span>
    </div>
    <div v-if="info.workDir" class="flex min-w-0 items-center gap-1.5 font-mono text-ink-soft">
      <Folder class="h-3 w-3 shrink-0 text-ink-3" aria-hidden="true" />
      <span class="min-w-0 truncate" :title="info.workDir">
        {{ info.workDir }}
      </span>
    </div>
  </ToolCallPanel>
</template>
