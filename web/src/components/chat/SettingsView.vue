<template>
  <!-- The detail instance survives desktop/mobile transitions to retain drafts. -->
  <div
    class="h-full min-h-0 flex overflow-hidden relative"
    :class="
      mobile
        ? ''
        : ['workspace-material', fullBleed ? 'workspace-material-flat' : 'rounded-2xl border']
    "
  >
    <div class="flex-1 min-w-0 min-h-0">
      <SettingsPanel
        :section="activeSection"
        :sub="activeSub"
        :standalone="mobile"
        :full-bleed="fullBleed"
        @back="emit('back')"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import { useAuth } from '@/features/auth/composables/useAuth'
import {
  sectionOfParam,
  subOfParam,
  type SettingsSection,
} from '@/shared/composables/useDestinationNav'
import SettingsPanel from './SettingsPanel.vue'

const props = withDefaults(
  defineProps<{
    fullBleed?: boolean
    mobile?: boolean
    retainedSection?: SettingsSection
    retainedSub?: string[]
  }>(),
  { fullBleed: false }
)

const emit = defineEmits<{ (e: 'back'): void }>()

const route = useRoute()
const { isAuthEnabled } = useAuth()

// Desktop always shows a detail pane: fall back to a sensible default section when
// the URL is the bare /chat/settings (account if auth is on, else features). This
// is a view-only default — it does not rewrite the URL or add a history entry.
const activeSection = computed<SettingsSection>(() => {
  if (props.retainedSection) return props.retainedSection
  return sectionOfParam(route.params.section) || (isAuthEnabled.value ? 'account' : 'features')
})

// The page within the section (a channel, its models); [] at the section's own page.
const activeSub = computed<string[]>(() => {
  if (props.retainedSection) return props.retainedSub ?? []
  return subOfParam(route.params.sub)
})
</script>
