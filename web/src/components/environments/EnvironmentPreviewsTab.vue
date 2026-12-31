<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ArrowUpRight, Check, Copy, Globe, Loader2, Plus, Trash2 } from '@/shared/icons'
import { localizeApiErrorMessage } from '@/shared/api/errorMessage'
import { useI18n } from '@/shared/i18n'
import Collapse from '@/shared/ui/Collapse.vue'
import {
  environmentTargetId,
  mintPreviewOpenTicket,
  useContainerInspectorStore,
  type ContainerDetail,
  type PreviewGrant,
} from '@/features/container-inspector'

const props = defineProps<{
  env: ContainerDetail
  previewAvailable: boolean
}>()

const { t } = useI18n()
const store = useContainerInspectorStore()
const envKey = computed(() => environmentTargetId(props.env))
const previews = computed(() => store.previewsByEnv[envKey.value] ?? [])
const loading = computed(() => !!store.previewsLoading[envKey.value])
const errorText = computed(() => store.previewErrors[envKey.value] || '')

const now = ref(Date.now())
let ticker: ReturnType<typeof setInterval> | undefined
let copyTimer: ReturnType<typeof setTimeout> | undefined

onMounted(() => {
  void store.loadPreviews(props.env)
  ticker = setInterval(() => {
    now.value = Date.now()
  }, 30000)
})

watch(envKey, () => {
  void store.loadPreviews(props.env)
})

onBeforeUnmount(() => {
  clearInterval(ticker)
  clearTimeout(copyTimer)
})

const showForm = ref(false)
const portInput = ref('')
const pathInput = ref('/')
const titleInput = ref('')
const submitting = ref(false)
const formError = ref('')
const actionError = ref('')
const copiedId = ref<string | null>(null)

const isExpired = (iso: string): boolean => {
  const ts = Date.parse(iso)
  return Number.isFinite(ts) && ts <= now.value
}

const formatRemaining = (iso: string): string => {
  const ts = Date.parse(iso)
  if (!Number.isFinite(ts)) return ''
  const diffMs = ts - now.value
  if (diffMs <= 0) return t('env.previewExpired')
  const diffMin = Math.ceil(diffMs / 60000)
  if (diffMin < 60) return t('env.previewRemainingMins', { mins: diffMin })
  const hours = Math.floor(diffMin / 60)
  const mins = diffMin % 60
  return mins
    ? t('env.previewRemainingHoursMins', { hours, mins })
    : t('env.previewRemainingHours', { hours })
}

const handleCreate = async () => {
  formError.value = ''
  const port = Number(portInput.value)
  if (!Number.isInteger(port) || port < 1 || port > 65535) {
    formError.value = t('env.previewInvalidPort')
    return
  }
  const initialPath = pathInput.value.trim() || '/'
  if (!initialPath.startsWith('/')) {
    formError.value = t('env.previewPathMustStartSlash')
    return
  }
  submitting.value = true
  try {
    const created = await store.createPreview(props.env, {
      target_kind: props.env.kind === 'user_machine' ? 'local_host' : 'sandbox',
      port,
      initial_path: initialPath,
      ...(titleInput.value.trim() ? { title: titleInput.value.trim() } : {}),
    })
    if (created) {
      portInput.value = ''
      pathInput.value = '/'
      titleInput.value = ''
      showForm.value = false
    }
  } finally {
    submitting.value = false
  }
}

const handleOpen = async (previewId: string) => {
  actionError.value = ''
  const res = await store.openPreview(previewId, envKey.value)
  if (!res.ok && res.error) actionError.value = res.error
}

const handleCopy = async (grant: PreviewGrant) => {
  actionError.value = ''
  try {
    const ticket = await mintPreviewOpenTicket(grant.id)
    await navigator.clipboard.writeText(ticket.url)
    clearTimeout(copyTimer)
    copiedId.value = grant.id
    copyTimer = setTimeout(() => {
      if (copiedId.value === grant.id) copiedId.value = null
    }, 2000)
  } catch (error) {
    actionError.value = localizeApiErrorMessage(error, t('env.previewCopyFailed'))
  }
}

const handleRevoke = async (previewId: string) => {
  actionError.value = ''
  const res = await store.revokePreviewById(previewId, envKey.value)
  if (!res.ok && res.error) actionError.value = res.error
}
</script>

<template>
  <div
    class="previews-wrap flex-1 min-h-0 overflow-y-auto px-4 md:px-7 py-4 pb-8"
    data-testid="env-previews-tab"
  >
    <div class="mb-4 flex items-center justify-end gap-2">
      <button
        type="button"
        data-testid="toggle-preview-form-btn"
        class="ms-btn ms-btn-quiet"
        :disabled="!previewAvailable"
        :title="previewAvailable ? t('env.previewExposePortTitle') : t('env.previewProxyDisabled')"
        @click="showForm = !showForm"
      >
        <Plus :size="15" aria-hidden="true" />
        <span>{{ t('env.previewExposePort') }}</span>
      </button>
    </div>

    <Collapse :open="showForm && previewAvailable" lazy>
      <form
        class="mb-4 space-y-3 rounded-xl bg-fill-1 p-4"
        data-testid="create-preview-form"
        @submit.prevent="handleCreate"
      >
        <div class="grid grid-cols-1 gap-2 sm:grid-cols-[7rem_minmax(0,1fr)_minmax(0,1fr)]">
          <input
            v-model="portInput"
            type="number"
            min="1"
            max="65535"
            :placeholder="t('env.previewPortPlaceholder')"
            :aria-label="t('env.previewPortAria')"
            class="surface-input min-h-11 md:min-h-9 rounded-lg px-3 py-1.5 font-mono text-sm text-ink placeholder:text-ink-3"
          />
          <input
            v-model="pathInput"
            type="text"
            placeholder="/"
            :aria-label="t('env.previewPathAria')"
            class="surface-input min-h-11 md:min-h-9 rounded-lg px-3 py-1.5 font-mono text-sm text-ink placeholder:text-ink-3"
          />
          <input
            v-model="titleInput"
            type="text"
            :placeholder="t('env.previewTitlePlaceholder')"
            :aria-label="t('env.previewTitleAria')"
            class="surface-input min-h-11 md:min-h-9 rounded-lg px-3 py-1.5 text-sm text-ink placeholder:text-ink-3"
          />
        </div>
        <div class="flex items-center justify-between gap-2">
          <p v-if="formError" role="alert" class="text-xs text-danger-ink">{{ formError }}</p>
          <div class="ml-auto flex items-center gap-2">
            <button type="button" class="ms-btn ms-btn-ghost ms-btn-sm" @click="showForm = false">
              {{ t('devices.cancel') }}
            </button>
            <button type="submit" class="ms-btn ms-btn-primary ms-btn-sm" :disabled="submitting">
              <Loader2 v-if="submitting" :size="14" class="animate-spin" aria-hidden="true" />
              <span>{{ t('env.previewCreate') }}</span>
            </button>
          </div>
        </div>
      </form>
    </Collapse>

    <p
      v-if="errorText || actionError"
      role="alert"
      class="mb-3 rounded-lg bg-danger-soft px-3 py-2 text-xs text-danger-ink"
    >
      {{ actionError || errorText }}
    </p>

    <div
      v-if="loading && !previews.length"
      class="flex items-center justify-center py-12 text-ink-3"
      role="status"
    >
      <Loader2 :size="20" class="animate-spin" aria-hidden="true" />
    </div>

    <div
      v-else-if="!previews.length"
      class="flex flex-col items-center justify-center gap-2 py-12 text-center"
    >
      <div class="grid h-10 w-10 place-items-center rounded-xl bg-fill-1 text-ink-3">
        <Globe :size="20" aria-hidden="true" />
      </div>
      <p class="text-sm font-medium text-ink">
        {{ previewAvailable ? t('env.previewEmpty') : t('env.previewProxyDisabled') }}
      </p>
    </div>

    <ul v-else class="flex flex-col gap-2" role="list">
      <li
        v-for="grant in previews"
        :key="grant.id"
        :data-preview-id="grant.id"
        :data-state="isExpired(grant.expires_at) ? 'expired' : 'active'"
        class="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3 rounded-lg px-4 py-3 transition-colors duration-150"
        :class="
          isExpired(grant.expires_at)
            ? 'border border-line opacity-70 hover:bg-fill-1'
            : 'bg-fill-1 hover:bg-fill-2'
        "
      >
        <div class="flex min-w-0 flex-1 flex-wrap items-center gap-2.5">
          <span
            class="ms-lamp"
            :class="isExpired(grant.expires_at) ? 'ms-lamp-off' : 'ms-lamp-ok'"
            aria-hidden="true"
          />
          <span class="truncate text-sm font-medium text-ink">
            {{ grant.title || t('env.previewPortLabel', { port: grant.port }) }}
          </span>
          <span class="ms-chip max-w-full truncate font-mono">
            :{{ grant.port }}{{ grant.initial_path !== '/' ? grant.initial_path : '' }}
          </span>
          <span v-if="isExpired(grant.expires_at)" class="ms-chip">{{
            t('env.previewExpired')
          }}</span>
          <span v-else class="text-xs text-ink-2">{{ formatRemaining(grant.expires_at) }}</span>
        </div>

        <div class="flex shrink-0 items-center gap-1.5">
          <button
            type="button"
            class="ms-btn ms-btn-quiet ms-btn-sm"
            :disabled="isExpired(grant.expires_at) || store.openingPreviewId === grant.id"
            :aria-label="t('env.previewOpenAria', { target: grant.title || grant.port })"
            @click="handleOpen(grant.id)"
          >
            <Loader2
              v-if="store.openingPreviewId === grant.id"
              :size="14"
              class="animate-spin"
              aria-hidden="true"
            />
            <ArrowUpRight v-else :size="14" aria-hidden="true" />
            <span>{{ t('env.previewOpen') }}</span>
          </button>
          <button
            v-if="!isExpired(grant.expires_at)"
            type="button"
            class="ms-btn ms-btn-ghost ms-btn-sm"
            :title="copiedId === grant.id ? t('devices.copied') : t('env.previewCopyLinkTitle')"
            :aria-label="t('env.previewCopyLinkAria', { target: grant.title || grant.port })"
            @click="handleCopy(grant)"
          >
            <Check v-if="copiedId === grant.id" :size="14" class="text-ok-ink" aria-hidden="true" />
            <Copy v-else :size="14" aria-hidden="true" />
            <span class="hidden sm:inline">{{
              copiedId === grant.id ? t('devices.copied') : t('env.previewCopy')
            }}</span>
          </button>
          <button
            type="button"
            class="ms-btn ms-btn-ghost-danger ms-btn-sm"
            :disabled="store.revokingPreviewId === grant.id"
            :aria-label="t('env.previewStopAria', { target: grant.title || grant.port })"
            @click="handleRevoke(grant.id)"
          >
            <Trash2 :size="14" aria-hidden="true" />
            <span>{{ t('env.previewStop') }}</span>
          </button>
        </div>
      </li>
    </ul>
  </div>
</template>
