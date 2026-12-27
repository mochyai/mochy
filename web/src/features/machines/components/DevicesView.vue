<template>
  <!-- "我的设备" settings section. SettingsPanel owns the header + scroll. -->
  <!-- Blocks space themselves (pt-4 inside each), so a closed one takes no room. -->
  <div class="py-5 md:py-6 flex flex-col">
    <!-- As tall as its button (32px, 40px on touch), so the row keeps its height while the
         button is away. -->
    <div class="flex min-h-8 pointer-coarse:min-h-10 items-center justify-between gap-4">
      <p v-if="store.pairing !== null" class="text-xs text-ink-2">
        {{ store.pairing ? t('devices.leadPairing') : t('devices.leadLocalOnly') }}
      </p>
      <button
        v-if="step === 'idle' && store.pairing"
        type="button"
        class="ms-btn ms-btn-quiet shrink-0"
        @click="startPairing"
      >
        <Plus :size="14" aria-hidden="true" />{{ t('devices.addDevice') }}
      </button>
    </div>

    <!-- Pairing flow: opens and closes, and follows its steps, on the layout spring.
         While it closes it keeps showing the step it was on. -->
    <Collapse
      v-slot="{ held }"
      :open="step !== 'idle' && store.pairing === true"
      :hold="pairView"
      lazy
    >
      <div class="pt-4">
        <div ref="pairBox">
          <section
            ref="pairSection"
            class="rounded-xl border border-edge p-4 space-y-4"
            aria-labelledby="pair-title"
          >
            <div class="flex items-center justify-between">
              <h3 id="pair-title" class="text-sm font-medium text-ink">
                {{ t('devices.addDevice') }}
              </h3>
              <button
                type="button"
                class="grid place-items-center w-8 h-8 rounded-md text-ink-2 hover:text-ink hover:bg-fill-1 transition-colors duration-150"
                :aria-label="t('devices.cancelAddAria')"
                @click="cancelPairing"
              >
                <X :size="16" />
              </button>
            </div>

            <!-- 1. One command installs and pairs; the code box is the fallback -->
            <template v-if="held.step === 'code'">
              <div class="space-y-1.5 text-xs text-ink-2">
                <p>
                  {{ t('devices.runInTerminalPrefix')
                  }}{{ windowsInstall ? t('devices.shellPowerShell') : t('devices.shellTerminal')
                  }}{{ t('devices.runInTerminalSuffix') }}
                </p>
                <p
                  v-if="downloadError || (downloadURL && !installCommand)"
                  class="text-danger-ink"
                  role="alert"
                >
                  {{ downloadError || t('devices.loadCommandFailedReopen') }}
                </p>
                <div v-else-if="!downloadURL" class="flex items-center gap-2 py-2" role="status">
                  <Loader2 :size="14" class="animate-spin" />{{ t('devices.loadingCommand') }}
                </div>
                <div v-else class="flex items-center gap-1 rounded-lg bg-fill-1 pl-3 pr-1">
                  <pre
                    class="min-w-0 flex-1 py-2 font-mono text-xs text-ink overflow-x-auto select-all"
                  ><code data-testid="install-command">{{ installCommand }}</code></pre>
                  <button
                    type="button"
                    class="grid h-8 w-8 shrink-0 place-items-center rounded-md text-ink-2 hover:bg-fill-1 hover:text-ink transition-colors duration-150"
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
                <p>
                  {{ t('devices.installHintPrefix')
                  }}<code class="font-mono whitespace-nowrap">mochy</code
                  >{{ t('devices.installHintMid')
                  }}<code class="font-mono whitespace-nowrap">mochy</code
                  >{{ t('devices.installHintSuffix') }}
                </p>
                <button
                  type="button"
                  class="text-accent-ink underline underline-offset-2 hover:text-accent-ink/80"
                  data-testid="install-os-toggle"
                  @click="windowsInstall = !windowsInstall"
                >
                  {{ windowsInstall ? t('devices.useMacLinux') : t('devices.useWindows') }}
                </button>
              </div>
              <p class="text-xs text-ink-2">{{ t('devices.fallbackCodePrompt') }}</p>
              <form class="flex items-center gap-2" @submit.prevent="submitCode">
                <label for="pair-code" class="sr-only">{{ t('devices.pairCodeLabel') }}</label>
                <input
                  id="pair-code"
                  v-model="code"
                  type="text"
                  autocomplete="off"
                  autocapitalize="characters"
                  spellcheck="false"
                  maxlength="12"
                  placeholder="XXXX-XXXX"
                  class="flex-1 min-w-0 rounded-lg surface-input px-3 py-2 font-mono text-sm uppercase tracking-wider text-ink placeholder:text-ink-3"
                  :aria-invalid="!!store.pairError || undefined"
                  aria-describedby="pair-error"
                />
                <button
                  type="submit"
                  class="shrink-0 inline-flex items-center gap-1.5 px-4 py-2 text-xs font-medium rounded-md bg-primary text-primary-foreground hover:bg-primary/90 disabled:opacity-50 transition-colors duration-200"
                  :disabled="!code.trim() || store.pairBusy"
                >
                  <Loader2 v-if="store.pairBusy" :size="14" class="animate-spin" />{{
                    t('devices.nextStep')
                  }}
                </button>
              </form>
            </template>

            <!-- 2. Verify the device the code belongs to, optionally name it -->
            <template v-else-if="held.step === 'preview' && held.preview">
              <p class="text-xs text-ink-2">{{ t('devices.verifyPrompt') }}</p>
              <p v-if="held.viaLink" class="text-xs text-ink" data-testid="pair-link-warning">
                {{ t('devices.linkWarning') }}
              </p>
              <!-- Without a sandbox the only computer is where commands run by default; said when this one will be it. -->
              <p
                v-if="store.firstPairBecomesDefault"
                class="text-xs text-ink"
                data-testid="pair-no-sandbox"
              >
                {{ t('devices.noSandboxNotice') }}
              </p>
              <dl class="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2 text-xs">
                <dt class="text-ink-2">{{ t('devices.hostname') }}</dt>
                <dd class="text-ink truncate">{{ held.preview.hostname }}</dd>
                <dt class="text-ink-2">{{ t('devices.system') }}</dt>
                <dd class="text-ink">
                  {{ platformLabel(held.preview.os, held.preview.arch) }}
                </dd>
                <dt class="text-ink-2">{{ t('devices.fingerprint') }}</dt>
                <dd class="font-mono text-ink break-all">
                  {{ held.preview.fingerprint }}
                </dd>
              </dl>
              <form class="space-y-3" @submit.prevent="submitConfirm">
                <div class="space-y-1.5">
                  <label for="pair-name" class="text-xs text-ink-2">{{
                    t('devices.deviceNameOptional')
                  }}</label>
                  <input
                    id="pair-name"
                    v-model="pairName"
                    type="text"
                    maxlength="64"
                    :placeholder="held.preview.hostname"
                    class="w-full rounded-lg surface-input px-3 py-2 text-sm text-ink placeholder:text-ink-3"
                  />
                </div>
                <div class="flex justify-end gap-2">
                  <button
                    type="button"
                    class="px-4 py-2 text-xs font-medium rounded-md text-ink hover:bg-fill-1 transition-colors duration-200"
                    @click="backToCode"
                  >
                    {{ t('devices.prevStep') }}
                  </button>
                  <button
                    type="submit"
                    class="inline-flex items-center gap-1.5 px-4 py-2 text-xs font-medium rounded-md bg-primary text-primary-foreground hover:bg-primary/90 disabled:opacity-50 transition-colors duration-200"
                    :disabled="store.pairBusy"
                  >
                    <Loader2 v-if="store.pairBusy" :size="14" class="animate-spin" />{{
                      t('devices.confirmAdd')
                    }}
                  </button>
                </div>
              </form>
            </template>

            <!-- 3. Server confirmed; the CLI finalizes (after its own prompt for a typed code) -->
            <div v-else-if="held.step === 'waiting'" class="flex items-start gap-3" role="status">
              <Loader2 :size="16" class="mt-0.5 shrink-0 animate-spin text-accent-ink" />
              <div class="space-y-1">
                <template v-if="held.viaLink">
                  <p class="text-sm text-ink">{{ t('devices.connecting') }}</p>
                  <p class="text-xs text-ink-2">{{ t('devices.connectingHint') }}</p>
                </template>
                <template v-else>
                  <p class="text-sm text-ink">{{ t('devices.confirmInTerminal') }}</p>
                  <p class="text-xs text-ink-2">{{ t('devices.confirmInTerminalHint') }}</p>
                </template>
              </div>
            </div>

            <p v-if="held.error" id="pair-error" class="text-xs text-danger-ink" role="alert">
              {{ held.error }}
            </p>
          </section>
        </div>
      </div>
    </Collapse>

    <Collapse v-slot="{ held }" :open="!!addedName" :hold="addedName" lazy>
      <p
        class="pt-4 flex items-center gap-1.5 text-xs text-ink"
        role="status"
        data-testid="pair-added"
      >
        <Check :size="14" class="text-ok-ink" aria-hidden="true" />{{
          t('devices.addedDevice', { name: held })
        }}
      </p>
    </Collapse>

    <p v-if="store.hostError" class="pt-4 text-xs text-danger-ink" role="alert">
      {{ store.hostError }}
    </p>
    <p v-if="store.error" class="pt-4 text-xs text-danger-ink" role="alert">{{ store.error }}</p>

    <!-- Device list: rows come and go on the springs; the empty state opens as the
         last row leaves. Both appear as they are once loaded. -->
    <template v-if="store.loaded">
      <!-- This server's own host: always here, so it is neither renamed nor revoked. -->
      <div v-if="store.host" class="pt-4" data-testid="host-device">
        <div class="flex items-center gap-3 rounded-md p-2">
          <span
            class="ms-lamp ms-lamp-lg"
            :class="store.host.online ? 'ms-lamp-ok' : 'ms-lamp-off'"
            aria-hidden="true"
          />
          <div class="min-w-0 flex-1">
            <div class="flex items-center gap-2">
              <span class="truncate text-sm text-ink">{{
                store.host.name || store.host.hostname
              }}</span>
              <span class="ms-chip">{{ t('devices.thisDevice') }}</span>
              <span
                class="shrink-0 text-xs"
                :class="store.host.online ? 'text-ok-ink' : 'text-ink-2'"
                >{{ store.host.online ? t('devices.online') : t('devices.offline') }}</span
              >
            </div>
            <div class="flex min-w-0 items-center gap-2 text-xs text-ink-2">
              <DeviceOsTag :os="store.host.os" :arch="store.host.arch" /><span class="truncate">{{
                store.host.hostname
              }}</span>
            </div>
          </div>
        </div>
      </div>

      <MotionList
        tag="ul"
        class="pt-4 flex flex-col gap-0.5"
        role="list"
        :aria-label="t('devices.pairedListAria')"
      >
        <li
          v-for="machine in store.machines"
          :key="machine.id"
          :data-machine-id="machine.id"
          class="rounded-md p-2 hover:bg-fill-1 transition-colors duration-150"
        >
          <div class="flex items-center gap-3">
            <span
              class="ms-lamp ms-lamp-lg"
              :class="machine.online ? 'ms-lamp-ok' : 'ms-lamp-off'"
              aria-hidden="true"
            />
            <div class="min-w-0 flex-1">
              <form
                v-if="editingId === machine.id"
                class="flex items-center gap-2"
                @submit.prevent="submitRename(machine.id)"
              >
                <label :for="`rename-${machine.id}`" class="sr-only">{{
                  t('devices.deviceNameLabel')
                }}</label>
                <input
                  :id="`rename-${machine.id}`"
                  ref="renameInput"
                  v-model="editingName"
                  type="text"
                  maxlength="64"
                  class="flex-1 min-w-0 rounded-md surface-input px-2 py-1 text-sm text-ink"
                  @keydown.esc.prevent="cancelRename"
                />
                <button
                  type="submit"
                  class="grid place-items-center w-8 h-8 rounded-md text-accent-ink hover:bg-fill-1 disabled:opacity-50"
                  :aria-label="t('devices.saveNameAria')"
                  :disabled="!editingName.trim()"
                >
                  <Check :size="16" />
                </button>
                <button
                  type="button"
                  class="grid place-items-center w-8 h-8 rounded-md text-ink-2 hover:bg-fill-1"
                  :aria-label="t('devices.cancelRenameAria')"
                  @click="cancelRename"
                >
                  <X :size="16" />
                </button>
              </form>
              <template v-else>
                <div class="flex items-center gap-2">
                  <span class="truncate text-sm text-ink">{{
                    machine.name || machine.hostname
                  }}</span>
                  <span
                    class="shrink-0 text-xs"
                    :class="machine.online ? 'text-ok-ink' : 'text-ink-2'"
                    >{{ machine.online ? t('devices.online') : t('devices.offline') }}</span
                  >
                </div>
                <div class="flex min-w-0 items-center gap-2 text-xs text-ink-2">
                  <DeviceOsTag :os="machine.os" :arch="machine.arch" /><span class="truncate"
                    >{{ machine.hostname }} ·
                    {{
                      machine.online
                        ? t('devices.currentlyOnline')
                        : t('devices.lastSeenAt', { time: lastSeen(machine.last_seen_at) })
                    }}</span
                  >
                </div>
              </template>
            </div>
            <template v-if="editingId !== machine.id && revokingId !== machine.id">
              <button
                type="button"
                class="grid place-items-center w-8 h-8 rounded-md text-ink-2 hover:text-ink hover:bg-fill-1 transition-colors duration-150"
                :aria-label="t('devices.renameAria', { name: machine.name || machine.hostname })"
                :title="t('devices.renameTitle')"
                @click="startRename(machine)"
              >
                <Pencil :size="14" />
              </button>
              <button
                type="button"
                class="grid place-items-center w-8 h-8 rounded-md text-ink-2 hover:text-danger-ink hover:bg-danger-soft transition-colors duration-150"
                :aria-label="t('devices.revokeAria', { name: machine.name || machine.hostname })"
                :title="t('devices.revokeTitle')"
                @click="revokingId = machine.id"
              >
                <Trash2 :size="14" />
              </button>
            </template>
          </div>

          <!-- Inline revoke confirmation -->
          <Collapse :open="revokingId === machine.id" lazy>
            <div class="pt-3">
              <div
                class="flex flex-wrap items-center justify-between gap-2 rounded-md bg-danger-soft px-3 py-2"
                role="alert"
              >
                <span class="text-xs text-danger-ink">{{ t('devices.revokeWarning') }}</span>
                <div class="flex gap-2">
                  <button type="button" class="ms-btn ms-btn-ghost" @click="revokingId = null">
                    {{ t('devices.cancel') }}
                  </button>
                  <button
                    type="button"
                    data-testid="confirm-revoke"
                    class="ms-btn ms-btn-danger-solid"
                    :disabled="revokeBusy"
                    @click="confirmRevoke(machine.id)"
                  >
                    <Loader2 v-if="revokeBusy" :size="14" class="animate-spin" />{{
                      t('devices.confirmRevoke')
                    }}
                  </button>
                </div>
              </div>
            </div>
          </Collapse>
        </li>
      </MotionList>

      <!-- Empty -->
      <Collapse :open="!store.machines.length && store.pairing === true" lazy>
        <div
          data-testid="devices-empty"
          class="py-10 flex flex-col items-center text-center text-ink-2"
        >
          <Laptop :size="32" class="mb-3 text-ink-3" aria-hidden="true" />
          <p class="text-sm font-medium">{{ t('devices.emptyTitle') }}</p>
          <p class="text-xs mt-1">{{ t('devices.emptyDesc') }}</p>
        </div>
      </Collapse>
    </template>

    <!-- Loading (first load only) -->
    <div v-else-if="store.loading" class="py-10 flex justify-center" role="status">
      <Loader2 :size="22" class="animate-spin text-ink-3" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Check, Copy, Laptop, Loader2, Pencil, Plus, Trash2, X } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import { takeLoginPair } from '@/shared/lib/loginReturn'
import { getRuntimeApiOrigin } from '@/shared/api/base'
import Collapse from '@/shared/ui/Collapse.vue'
import MotionList from '@/shared/ui/MotionList.vue'
import { useFollowHeight } from '@/shared/ui/useFollowHeight'
import { fetchDownloadURL } from '../api/machineApi'
import { useMachineStore } from '../stores/machineStore'
import type { UserMachine } from '../types'
import { buildInstallCommand, normalizePairingUrl } from '../utils/installCommand'
import { platformLabel } from '../utils/platform'
import DeviceOsTag from './DeviceOsTag.vue'

// While waiting for the local CLI confirmation, poll the list until the device
// appears. Capped so an abandoned pairing does not poll forever.
const PAIR_POLL_MS = 3000
const PAIR_POLL_MAX = 60

const { t, locale } = useI18n()
const store = useMachineStore()
const route = useRoute()
const router = useRouter()

type Step = 'idle' | 'code' | 'preview' | 'waiting'
const step = ref<Step>('idle')
// What the pairing card shows; held by the card while it closes.
const pairView = computed(() => ({
  step: step.value,
  preview: store.pairPreview,
  viaLink: store.pairViaLink,
  error: store.pairError,
}))
// The card's height follows its steps on the layout spring.
const pairBox = ref<HTMLElement>()
const pairSection = ref<HTMLElement>()
useFollowHeight(pairBox, () => pairSection.value)
const code = ref('')
const pairName = ref('')
let pollTimer: ReturnType<typeof setInterval> | undefined
let knownIds = new Set<string>()

// The client comes from the deployment's download URL (a release folder);
// the command tells it which server to pair with, the one this page is on.
const server = getRuntimeApiOrigin() || window.location.origin
const downloadURL = ref('')
const downloadError = ref('')
const loadDownloadURL = async () => {
  if (downloadURL.value) return
  downloadError.value = ''
  try {
    const normalized = normalizePairingUrl(await fetchDownloadURL())
    if (!normalized) {
      downloadError.value = t('devices.loadCommandFailedReopen')
      return
    }
    downloadURL.value = normalized
  } catch {
    downloadError.value = t('devices.loadCommandFailedReopen')
  }
}
const windowsInstall = ref(/Windows/i.test(navigator.userAgent))
const installCommand = computed(
  () => buildInstallCommand(downloadURL.value, server, windowsInstall.value) ?? ''
)

const commandCopied = ref(false)
let copiedTimer: ReturnType<typeof setTimeout> | undefined
const copyCommand = async () => {
  if (!installCommand.value) return
  clearTimeout(copiedTimer)
  try {
    await navigator.clipboard.writeText(installCommand.value)
    commandCopied.value = true
    copiedTimer = setTimeout(() => (commandCopied.value = false), 2000)
  } catch {
    // The command stays selectable by hand.
  }
}

// Shown after a pairing finished, until the next one starts.
const addedName = ref('')

const lastSeen = (value: string | null): string => {
  if (!value) return t('devices.lastSeenUnknown')
  const time = new Date(value).getTime()
  if (Number.isNaN(time)) return t('devices.lastSeenUnknown')
  const minutes = Math.floor((Date.now() - time) / 60000)
  if (minutes < 1) return t('devices.lastSeenJustNow')
  if (minutes < 60) return t('devices.lastSeenMinutesAgo', { count: minutes })
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return t('devices.lastSeenHoursAgo', { count: hours })
  const days = Math.floor(hours / 24)
  if (days < 30) return t('devices.lastSeenDaysAgo', { count: days })
  return new Date(time).toLocaleDateString(locale.value)
}

const stopPolling = () => {
  clearInterval(pollTimer)
  pollTimer = undefined
}

const startPairing = () => {
  if (store.pairing !== true) return
  stopPolling()
  store.resetPair()
  code.value = ''
  pairName.value = ''
  addedName.value = ''
  step.value = 'code'
  void loadDownloadURL()
}

const cancelPairing = () => {
  stopPolling()
  store.resetPair()
  step.value = 'idle'
}

// mochy opens <devices page>?pair=<token>. Drop the token from the URL
// at once, so a reload or a shared screenshot does not carry it, and hold it
// in memory until host capabilities confirm pairing is enabled.
const pendingPairToken = ref(takeLoginPair())
const consumePairLink = async (token: string) => {
  startPairing()
  if ((await store.previewPairLink(token)) && step.value !== 'idle' && store.pairing === true) {
    step.value = 'preview'
  }
}

watch(
  () => route.query.pair,
  (token) => {
    if (typeof token !== 'string' || !token) return
    const { pair: _, ...rest } = route.query
    void router.replace({ query: rest })
    pendingPairToken.value = token
  },
  { immediate: true }
)

watch(
  [pendingPairToken, () => store.pairing],
  ([token, pairing]) => {
    if (pairing === false) {
      pendingPairToken.value = ''
      if (step.value !== 'idle') cancelPairing()
      return
    }
    if (!token || pairing !== true) return
    pendingPairToken.value = ''
    void consumePairLink(token)
  },
  { immediate: true }
)

const backToCode = () => {
  store.resetPair()
  step.value = 'code'
}

const submitCode = async () => {
  if (await store.previewPair(code.value)) step.value = 'preview'
}

const submitConfirm = async () => {
  if (!store.loaded) await store.load()
  knownIds = new Set(store.machines.map((m) => m.id))
  if (!(await store.confirmPair(pairName.value))) return
  step.value = 'waiting'
  let polls = 0
  pollTimer = setInterval(async () => {
    polls += 1
    await store.load()
    const added = store.machines.find((m) => !knownIds.has(m.id))
    if (!added && polls < PAIR_POLL_MAX) return
    cancelPairing()
    if (!added) return
    addedName.value = added.name || added.hostname
    // A new device can change the effective default (a server's only one).
    void store.loadDefault()
  }, PAIR_POLL_MS)
}

// --- rename ---
const editingId = ref<string | null>(null)
const editingName = ref('')
const renameInput = ref<HTMLInputElement[]>([])

const startRename = (machine: UserMachine) => {
  revokingId.value = null
  editingId.value = machine.id
  editingName.value = machine.name || machine.hostname
  nextTick(() => renameInput.value[0]?.select())
}

const cancelRename = () => {
  editingId.value = null
  editingName.value = ''
}

const submitRename = async (id: string) => {
  if (await store.rename(id, editingName.value)) cancelRename()
}

// --- revoke ---
const revokingId = ref<string | null>(null)
const revokeBusy = ref(false)

const confirmRevoke = async (id: string) => {
  revokeBusy.value = true
  try {
    if (await store.revoke(id)) revokingId.value = null
  } finally {
    revokeBusy.value = false
  }
}

onMounted(() => {
  void store.load()
  void store.ensureHostLoaded(true)
  void store.ensureDefaultLoaded(true)
})

onBeforeUnmount(() => {
  stopPolling()
  clearTimeout(copiedTimer)
})
</script>
