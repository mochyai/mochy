<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { t } from '@/shared/i18n'
import { ArrowUpRight, Globe, Loader2, Trash2 } from '@/shared/icons'
import { useContainerInspectorStore } from '@/features/container-inspector/stores/containerInspectorStore'
import ToolCallPanel from '../toolShell/ToolCallPanel.vue'
import type { FriendlyPreviewView } from './previewToolView'

const props = defineProps<{
  preview: FriendlyPreviewView
}>()

const store = useContainerInspectorStore()
watch(
  () => props.preview.closedId,
  (id) => {
    if (id) store.removePreviewFromState(id)
  },
  { immediate: true }
)
const actionError = ref('')
const now = ref(Date.now())
let ticker: ReturnType<typeof setInterval> | undefined

onMounted(() => {
  if (!props.preview.previewId) return
  ticker = setInterval(() => {
    now.value = Date.now()
  }, 30000)
})
onBeforeUnmount(() => clearInterval(ticker))

const revoked = computed(() => Boolean(store.revokedPreviewIds[props.preview.previewId]))
const expired = computed(() => {
  if (!props.preview.expiresAt) return false
  const ts = Date.parse(props.preview.expiresAt)
  return Number.isFinite(ts) && ts <= now.value
})
const cardState = computed(() => (revoked.value ? 'revoked' : expired.value ? 'expired' : 'active'))
const opening = computed(() => store.openingPreviewId === props.preview.previewId)
const revoking = computed(() => store.revokingPreviewId === props.preview.previewId)

const titleText = computed(
  () =>
    props.preview.title ||
    (props.preview.port
      ? t('tools.preview.portTitle', { port: props.preview.port })
      : t('tools.preview.defaultTitle'))
)

const portLabel = computed(() => {
  if (!props.preview.port) return ''
  const path =
    props.preview.initialPath && props.preview.initialPath !== '/' ? props.preview.initialPath : ''
  return `:${props.preview.port}${path}`
})

const expiryLabel = computed(() => {
  if (!props.preview.expiresAt) return ''
  const ts = Date.parse(props.preview.expiresAt)
  if (!Number.isFinite(ts)) return ''
  const diffMs = ts - now.value
  if (diffMs <= 0) return t('tools.preview.expired')
  const diffMin = Math.ceil(diffMs / 60000)
  if (diffMin < 60) return t('tools.preview.expiresMin', { minutes: diffMin })
  const hours = Math.floor(diffMin / 60)
  const mins = diffMin % 60
  return mins
    ? t('tools.preview.expiresHourMin', { hours, minutes: mins })
    : t('tools.preview.expiresHour', { hours })
})

const openTitle = computed(() => {
  if (revoked.value) return t('tools.preview.revokedTitle')
  if (expired.value) return t('tools.preview.expiredTitle')
  return t('tools.preview.openTitle')
})

const handleOpen = async () => {
  if (revoked.value || expired.value) return
  actionError.value = ''
  const res = await store.openPreview(props.preview.previewId)
  if (!res.ok && res.error) actionError.value = res.error
}

const handleRevoke = async () => {
  if (revoked.value) return
  actionError.value = ''
  const res = await store.revokePreviewById(props.preview.previewId)
  if (!res.ok && res.error) actionError.value = res.error
}
</script>

<template>
  <div v-if="preview.previews?.length" class="space-y-1">
    <ToolCallPreviewView v-for="item in preview.previews" :key="item.previewId" :preview="item" />
  </div>
  <ToolCallPanel
    v-if="preview.previewId"
    padding="bar"
    data-testid="tool-preview-card"
    :data-state="cardState"
    :data-preview-id="preview.previewId"
  >
    <div class="flex flex-wrap items-center gap-2">
      <Globe class="h-3.5 w-3.5 shrink-0 text-ink-3" aria-hidden="true" />
      <span class="min-w-0 flex-1 truncate font-medium text-ink">{{ titleText }}</span>
      <span v-if="portLabel" class="shrink-0 font-mono text-meta text-ink-2">{{ portLabel }}</span>
      <span
        v-if="revoked"
        data-testid="preview-revoked-badge"
        data-state="revoked"
        class="shrink-0 rounded-sm bg-fill-2 px-2 py-1 text-meta text-ink-3"
        >{{ t('tools.preview.revoked') }}</span
      >
      <span
        v-else-if="expired"
        data-testid="preview-expired-badge"
        data-state="expired"
        class="shrink-0 rounded-sm bg-warn-soft px-2 py-1 text-meta font-medium text-warn-ink"
        >{{ t('tools.preview.expired') }}</span
      >
      <span v-else-if="expiryLabel" class="shrink-0 text-meta text-ink-3">{{ expiryLabel }}</span>
      <div class="flex shrink-0 items-center gap-1">
        <button
          type="button"
          data-testid="preview-open-btn"
          :disabled="revoked || expired || opening || revoking"
          :title="openTitle"
          class="inline-flex items-center gap-1 rounded-md bg-accent-fill-1 px-2 py-1 text-xs font-medium text-accent-ink hover:opacity-90 disabled:opacity-50"
          @click.stop="handleOpen"
        >
          <Loader2 v-if="opening" class="h-3 w-3 animate-spin" aria-hidden="true" />
          <ArrowUpRight v-else class="h-3 w-3" aria-hidden="true" />
          <span>{{ t('tools.preview.open') }}</span>
        </button>
        <button
          type="button"
          data-testid="preview-revoke-btn"
          :disabled="revoked || opening || revoking"
          :title="revoked ? t('tools.preview.revokedTitle') : t('tools.preview.revokeTitle')"
          class="inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs text-ink-2 hover:bg-danger-soft hover:text-danger-ink disabled:opacity-50"
          @click.stop="handleRevoke"
        >
          <Loader2 v-if="revoking" class="h-3 w-3 animate-spin" aria-hidden="true" />
          <Trash2 v-else class="h-3 w-3" aria-hidden="true" />
          <span>{{ t('tools.preview.revoke') }}</span>
        </button>
      </div>
    </div>
    <p v-if="actionError" role="alert" class="mt-1 text-xs text-danger-ink">
      {{ actionError }}
    </p>
  </ToolCallPanel>
</template>
