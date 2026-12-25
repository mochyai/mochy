<script setup lang="ts">
import ToolInnerFold from './toolFold/ToolInnerFold.vue'
import { useInnerFold } from './useToolAutoDisclosure'
import ToolStreamText from '../toolStream/ToolStreamText.vue'

const props = defineProps<{
  text: string
  collapsible: boolean
  contentClass?: string
  /** Unique among its siblings in the tool call; keeps the reader's fold across remounts. */
  retainName: string
  streaming?: boolean
}>()

// A remount renders the restored fold through the classes alone: no inline animation styles.
const expanded = useInnerFold(`fold:${props.retainName}`)
</script>

<template>
  <ToolInnerFold
    v-model:open="expanded"
    :collapsible="collapsible"
    folded-height="calc(2.6 * 1.25rem)"
    toggle="below"
  >
    <div :class="contentClass">
      <ToolStreamText :text="text" :streaming="streaming" :pace="!!streaming" />
    </div>
  </ToolInnerFold>
</template>
