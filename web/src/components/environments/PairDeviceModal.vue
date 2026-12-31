<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { Check, Copy, Loader2, X } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import { getRuntimeApiOrigin } from '@/shared/api/base'
import BaseDialog from '@/shared/ui/BaseDialog.vue'
import { fetchDownloadURL } from '@/features/machines/api/machineApi'
import { useMachineStore } from '@/features/machines/stores/machineStore'
import { buildInstallCommand, normalizePairingUrl } from '@/features/machines/utils/installCommand'
import { platformLabel } from '@/features/machines/utils/platform'
import type { UserMachine } from '@/features/machines/types'

const props = defineProps<{
  isOpen: boolean
  initialToken?: string
}>()

const emit = defineEmits<{
  close: []
  paired: [machine: UserMachine]
}>()

const PAIR_POLL_MS = 3000
const PAIR_POLL_MAX = 60

const { t } = useI18n()
const store = useMachineStore()

type Step = 'code' | 'preview' | 'waiting'
const step = ref<Step>('code')
const code = ref('')
const pairName = ref('')
const downloadURL = ref('')
const downloadError = ref('')
const windowsInstall = ref(/Windows/i.test(navigator.userAgent))
const commandCopied = ref(false)

let pollTimer: ReturnType<typeof setInterval> | undefined
let copiedTimer: ReturnType<typeof setTimeout> | undefined
let knownIds = new Set<string>()
let openGeneration = 0

const server = getRuntimeApiOrigin() || window.location.origin

const installCommand = computed(
  () => buildInstallCommand(downloadURL.value, server, windowsInstall.value) ?? ''
)

const stopPolling = () => {
  clearInterval(pollTimer)
  pollTimer = undefined
}

const loadDownloadURL = async () => {
  if (downloadURL.value) return
  downloadError.value = ''
  try {
    const normalized = normalizePairingUrl(await fetchDownloadURL())
    if (!normalized) {
      downloadError.value = t('devices.loadCommandFailedRetry')
      return
    }
    downloadURL.value = normalized
  } catch {
    downloadError.value = t('devices.loadCommandFailedRetry')
  }
}

const copyCommand = async () => {
  if (!installCommand.value) return
  clearTimeout(copiedTimer)
  try {
    await navigator.clipboard.writeText(installCommand.value)
    commandCopied.value = true
    copiedTimer = setTimeout(() => {
      commandCopied.value = false
    }, 2000)
  } catch {
    // The command remains selectable manually.
  }
}

const resetState = () => {
  openGeneration += 1
  stopPolling()
  store.resetPair()
  code.value = ''
  pairName.value = ''
  step.value = 'code'
}

const handleClose = () => {
  resetState()
  emit('close')
}

watch(
  () => [props.isOpen, props.initialToken] as const,
  async ([open, token]) => {
    if (!open) {
      resetState()
      return
    }
    resetState()
    const gen = openGeneration
    void loadDownloadURL()
    if (token) {
      const ok = await store.previewPairLink(token)
      if (ok && props.isOpen && gen === openGeneration) {
        step.value = 'preview'
      }
    }
  },
  { immediate: true }
)

const backToCode = () => {
  store.resetPair()
  step.value = 'code'
}

const submitCode = async () => {
  const gen = openGeneration
  if ((await store.previewPair(code.value)) && props.isOpen && gen === openGeneration) {
    step.value = 'preview'
  }
}

const submitConfirm = async () => {
  const gen = openGeneration
  if (!store.loaded) await store.load()
  if (!props.isOpen || gen !== openGeneration) return
  knownIds = new Set(store.machines.map((m) => m.id))
  if (!(await store.confirmPair(pairName.value))) return
  if (!props.isOpen || gen !== openGeneration) return
  step.value = 'waiting'
  let polls = 0
  pollTimer = setInterval(async () => {
    if (!props.isOpen || gen !== openGeneration) {
      stopPolling()
      return
    }
    polls += 1
    await store.load()
    if (!props.isOpen || gen !== openGeneration) {
      stopPolling()
      return
    }
    const added = store.machines.find((m) => !knownIds.has(m.id))
    if (!added && polls < PAIR_POLL_MAX) return
    stopPolling()
    if (added) {
      void store.loadDefault()
      emit('paired', added)
    }
    handleClose()
  }, PAIR_POLL_MS)
}

onBeforeUnmount(() => {
  openGeneration += 1
  stopPolling()
  clearTimeout(copiedTimer)
})
</script>

<template>
  <BaseDialog :is-open="isOpen" max-width="md:max-w-md" @close="handleClose">
    <div class="px-5 pt-4 pb-5 space-y-4" data-testid="pair-device-modal">
      <div class="flex items-center justify-between gap-2">
        <h3 class="text-base font-medium text-ink">{{ t('devices.addDevice') }}</h3>
        <button
          type="button"
          class="grid h-11 w-11 md:h-8 md:w-8 shrink-0 place-items-center rounded-md text-ink-2 hover:bg-fill-1 hover:text-ink transition-colors duration-150"
          :aria-label="t('devices.closeAddAria')"
          @click="handleClose"
        >
          <X :size="16" />
        </button>
      </div>

      <!-- Step 1: Install command + manual fallback pairing code input -->
      <template v-if="step === 'code'">
        <div class="space-y-2 text-xs text-ink-2">
          <p>
            {{ t('devices.runInTerminalPrefix')
            }}{{ windowsInstall ? t('devices.shellPowerShell') : t('devices.shellTerminal')
            }}{{ t('devices.runInTerminalModalSuffix') }}
          </p>
          <p
            v-if="downloadError || (downloadURL && !installCommand)"
            class="text-danger-ink"
            role="alert"
          >
            {{ downloadError || t('devices.loadCommandFailedRetry') }}
          </p>
          <div v-else-if="!downloadURL" class="flex items-center gap-2 py-2" role="status">
            <Loader2 :size="14" class="animate-spin" />
            <span>{{ t('devices.loadingCommand') }}</span>
          </div>
          <div v-else class="flex items-center gap-1 rounded-lg bg-fill-1 pl-3 pr-1">
            <pre
              class="min-w-0 flex-1 overflow-x-auto py-2 font-mono text-xs text-ink select-all"
            ><code data-testid="install-command">{{ installCommand }}</code></pre>
            <button
              type="button"
              class="grid h-11 w-11 md:h-8 md:w-8 shrink-0 place-items-center rounded-md text-ink-2 hover:bg-fill-2 hover:text-ink transition-colors duration-150"
              :class="commandCopied ? 'text-ok-ink' : ''"
              :aria-label="commandCopied ? t('devices.copied') : t('devices.copyCommand')"
              :title="commandCopied ? t('devices.copied') : t('devices.copyCommand')"
              data-testid="copy-install-command"
              @click="copyCommand"
            >
              <Check v-if="commandCopied" :size="14" />
              <Copy v-else :size="14" />
            </button>
          </div>
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span
              >{{ t('devices.modalInstallHintPrefix') }}<code class="font-mono text-ink">mochy</code
              >{{ t('devices.modalInstallHintSuffix') }}</span
            >
            <button
              type="button"
              class="ms-link shrink-0"
              data-testid="install-os-toggle"
              @click="windowsInstall = !windowsInstall"
            >
              {{ windowsInstall ? 'macOS / Linux' : 'Windows' }}
            </button>
          </div>
        </div>

        <form class="space-y-2 pt-1" @submit.prevent="submitCode">
          <label for="env-pair-code" class="block text-xs text-ink-2">
            {{ t('devices.fallbackCodePrompt') }}
          </label>
          <div class="flex items-center gap-2">
            <input
              id="env-pair-code"
              v-model="code"
              type="text"
              autocomplete="off"
              autocapitalize="characters"
              spellcheck="false"
              maxlength="12"
              placeholder="XXXX-XXXX"
              class="surface-input min-h-11 md:min-h-9 min-w-0 flex-1 rounded-lg px-3 py-2 font-mono text-sm uppercase tracking-wider text-ink placeholder:text-ink-3"
              :aria-invalid="!!store.pairError || undefined"
            />
            <button
              type="submit"
              class="ms-btn ms-btn-primary shrink-0"
              :disabled="!code.trim() || store.pairBusy"
            >
              <Loader2 v-if="store.pairBusy" :size="14" class="animate-spin" />
              <span>{{ t('devices.nextStep') }}</span>
            </button>
          </div>
        </form>
      </template>

      <!-- Step 2: Verify real server preview fields & optionally name device -->
      <template v-else-if="step === 'preview' && store.pairPreview">
        <p class="text-xs text-ink-2">{{ t('devices.verifyPromptShort') }}</p>
        <p v-if="store.pairViaLink" class="text-xs text-ink" data-testid="pair-link-warning">
          {{ t('devices.linkWarningModal') }}
        </p>
        <p
          v-if="store.firstPairBecomesDefault"
          class="text-xs text-ink"
          data-testid="pair-no-sandbox"
        >
          {{ t('devices.noSandboxNoticeModal') }}
        </p>

        <dl
          class="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2 rounded-lg bg-fill-1 p-3 text-xs"
        >
          <dt class="text-ink-2">{{ t('devices.hostname') }}</dt>
          <dd class="truncate font-mono text-ink">{{ store.pairPreview.hostname }}</dd>
          <dt class="text-ink-2">{{ t('devices.systemArch') }}</dt>
          <dd class="text-ink">
            {{ platformLabel(store.pairPreview.os, store.pairPreview.arch) }}
          </dd>
          <dt class="text-ink-2">{{ t('devices.deviceFingerprint') }}</dt>
          <dd class="break-all font-mono text-ink">{{ store.pairPreview.fingerprint }}</dd>
        </dl>

        <form class="space-y-3" @submit.prevent="submitConfirm">
          <div class="space-y-1.5">
            <label for="env-pair-name" class="block text-xs text-ink-2">{{
              t('devices.deviceNameOptional')
            }}</label>
            <input
              id="env-pair-name"
              v-model="pairName"
              type="text"
              maxlength="64"
              :placeholder="store.pairPreview.hostname"
              class="surface-input min-h-11 md:min-h-9 w-full rounded-lg px-3 py-2 text-sm text-ink placeholder:text-ink-3"
            />
          </div>
          <div class="flex flex-col-reverse gap-2 md:flex-row md:justify-end">
            <button type="button" class="ms-btn ms-btn-quiet" @click="backToCode">
              {{ t('devices.prevStep') }}
            </button>
            <button type="submit" class="ms-btn ms-btn-primary" :disabled="store.pairBusy">
              <Loader2 v-if="store.pairBusy" :size="14" class="animate-spin" />
              <span>{{ t('devices.confirmAdd') }}</span>
            </button>
          </div>
        </form>
      </template>

      <!-- Step 3: Waiting for CLI confirmation / online registration -->
      <div v-else-if="step === 'waiting'" class="flex items-start gap-3 py-2" role="status">
        <Loader2 :size="18" class="mt-0.5 shrink-0 animate-spin text-accent-ink" />
        <div class="space-y-1">
          <template v-if="store.pairViaLink">
            <p class="text-sm font-medium text-ink">{{ t('devices.connecting') }}</p>
            <p class="text-xs text-ink-2">{{ t('devices.connectingHintModal') }}</p>
          </template>
          <template v-else>
            <p class="text-sm font-medium text-ink">{{ t('devices.confirmInTerminalModal') }}</p>
            <p class="text-xs text-ink-2">{{ t('devices.confirmInTerminalModalHint') }}</p>
          </template>
        </div>
      </div>

      <p v-if="store.pairError" class="text-xs text-danger-ink" role="alert">
        {{ store.pairError }}
      </p>
    </div>
  </BaseDialog>
</template>
