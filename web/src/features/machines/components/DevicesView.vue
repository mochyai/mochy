<template>
  <!-- "我的设备" settings section. SettingsPanel owns the header + scroll. -->
  <!-- Blocks space themselves (pt-4 inside each), so a closed one takes no room. -->
  <div class="py-5 md:py-6 flex flex-col">
    <!-- As tall as its button (32px, 40px on touch), so the row keeps its height while the
         button is away. -->
    <div class="flex min-h-8 pointer-coarse:min-h-10 items-center justify-between gap-4">
      <p v-if="store.pairing !== null" class="text-xs text-ink-2">
        {{
          store.pairing
            ? '配对后的电脑会出现在环境列表中，仅在你挂载它的会话里供 Agent 使用。'
            : '本机可以在会话中挂载给 Agent 使用。这里只有本机能连接，不能配对其他电脑。'
        }}
      </p>
      <button
        v-if="step === 'idle' && store.pairing"
        type="button"
        class="ms-btn ms-btn-quiet shrink-0"
        @click="startPairing"
      >
        <Plus :size="14" aria-hidden="true" />添加设备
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
              <h3 id="pair-title" class="text-sm font-medium text-ink">添加设备</h3>
              <button
                type="button"
                class="grid place-items-center w-8 h-8 rounded-md text-ink-2 hover:text-ink hover:bg-fill-1 transition-colors duration-150"
                aria-label="取消添加设备"
                @click="cancelPairing"
              >
                <X :size="16" />
              </button>
            </div>

            <!-- 1. One command installs and pairs; the code box is the fallback -->
            <template v-if="held.step === 'code'">
              <div class="space-y-1.5 text-xs text-ink-2">
                <p>在要添加的电脑上打开{{ windowsInstall ? ' PowerShell' : '终端' }}，运行：</p>
                <p
                  v-if="downloadError || (downloadURL && !installCommand)"
                  class="text-danger-ink"
                  role="alert"
                >
                  {{ downloadError || '读取安装命令失败，请重新打开“添加设备”' }}
                </p>
                <div v-else-if="!downloadURL" class="flex items-center gap-2 py-2" role="status">
                  <Loader2 :size="14" class="animate-spin" />读取安装命令…
                </div>
                <div v-else class="flex items-center gap-1 rounded-lg bg-fill-1 pl-3 pr-1">
                  <pre
                    class="min-w-0 flex-1 py-2 font-mono text-xs text-ink overflow-x-auto select-all"
                  ><code data-testid="install-command">{{ installCommand }}</code></pre>
                  <button
                    type="button"
                    class="grid h-8 w-8 shrink-0 place-items-center rounded-md text-ink-2 hover:bg-fill-1 hover:text-ink transition-colors duration-150"
                    :class="commandCopied ? 'text-ok-ink' : ''"
                    :aria-label="commandCopied ? '已复制' : '复制命令'"
                    :title="commandCopied ? '已复制' : '复制命令'"
                    data-testid="copy-install-command"
                    @click="copyCommand"
                  >
                    <Check v-if="commandCopied" :size="14" />
                    <Copy v-else :size="14" />
                  </button>
                </div>
                <p>
                  它会安装 <code class="font-mono whitespace-nowrap">mochy</code>
                  并在浏览器中打开确认页。已安装过的，直接运行
                  <code class="font-mono whitespace-nowrap">mochy</code>。
                </p>
                <button
                  type="button"
                  class="text-accent-ink underline underline-offset-2 hover:text-accent-ink/80"
                  data-testid="install-os-toggle"
                  @click="windowsInstall = !windowsInstall"
                >
                  {{ windowsInstall ? '改用 macOS / Linux 命令' : '改用 Windows 命令' }}
                </button>
              </div>
              <p class="text-xs text-ink-2">浏览器没有打开？在下方输入终端显示的配对码：</p>
              <form class="flex items-center gap-2" @submit.prevent="submitCode">
                <label for="pair-code" class="sr-only">配对码</label>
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
                  <Loader2 v-if="store.pairBusy" :size="14" class="animate-spin" />下一步
                </button>
              </form>
            </template>

            <!-- 2. Verify the device the code belongs to, optionally name it -->
            <template v-else-if="held.step === 'preview' && held.preview">
              <p class="text-xs text-ink-2">请核对以下信息与你电脑终端里显示的一致，再确认添加。</p>
              <p v-if="held.viaLink" class="text-xs text-ink" data-testid="pair-link-warning">
                只有你刚刚在这台电脑上运行了 mochy，才确认添加。确认后，你挂载它的会话里的 Agent
                可以在这台电脑上运行命令。
              </p>
              <!-- Without a sandbox the only computer is where commands run by default; said when this one will be it. -->
              <p
                v-if="store.firstPairBecomesDefault"
                class="text-xs text-ink"
                data-testid="pair-no-sandbox"
              >
                这台服务端没有沙箱，Agent 默认在这台电脑上执行命令。
              </p>
              <dl class="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2 text-xs">
                <dt class="text-ink-2">主机名</dt>
                <dd class="text-ink truncate">{{ held.preview.hostname }}</dd>
                <dt class="text-ink-2">系统</dt>
                <dd class="text-ink">
                  {{ platformLabel(held.preview.os, held.preview.arch) }}
                </dd>
                <dt class="text-ink-2">指纹</dt>
                <dd class="font-mono text-ink break-all">
                  {{ held.preview.fingerprint }}
                </dd>
              </dl>
              <form class="space-y-3" @submit.prevent="submitConfirm">
                <div class="space-y-1.5">
                  <label for="pair-name" class="text-xs text-ink-2">设备名称（可选）</label>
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
                    上一步
                  </button>
                  <button
                    type="submit"
                    class="inline-flex items-center gap-1.5 px-4 py-2 text-xs font-medium rounded-md bg-primary text-primary-foreground hover:bg-primary/90 disabled:opacity-50 transition-colors duration-200"
                    :disabled="store.pairBusy"
                  >
                    <Loader2 v-if="store.pairBusy" :size="14" class="animate-spin" />确认添加
                  </button>
                </div>
              </form>
            </template>

            <!-- 3. Server confirmed; the CLI finalizes (after its own prompt for a typed code) -->
            <div v-else-if="held.step === 'waiting'" class="flex items-start gap-3" role="status">
              <Loader2 :size="16" class="mt-0.5 shrink-0 animate-spin text-accent-ink" />
              <div class="space-y-1">
                <template v-if="held.viaLink">
                  <p class="text-sm text-ink">正在连接…</p>
                  <p class="text-xs text-ink-2">连接后设备会自动出现在下方列表。</p>
                </template>
                <template v-else>
                  <p class="text-sm text-ink">请在电脑终端中确认配对</p>
                  <p class="text-xs text-ink-2">在终端输入 y 确认后，设备会自动出现在下方列表。</p>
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
        <Check :size="14" class="text-ok-ink" aria-hidden="true" />已添加 {{ held }}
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
              <span class="ms-chip">本机</span>
              <span
                class="shrink-0 text-xs"
                :class="store.host.online ? 'text-ok-ink' : 'text-ink-2'"
                >{{ store.host.online ? '在线' : '离线' }}</span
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

      <MotionList tag="ul" class="pt-4 flex flex-col gap-0.5" role="list" aria-label="已配对设备">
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
                <label :for="`rename-${machine.id}`" class="sr-only">设备名称</label>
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
                  aria-label="保存名称"
                  :disabled="!editingName.trim()"
                >
                  <Check :size="16" />
                </button>
                <button
                  type="button"
                  class="grid place-items-center w-8 h-8 rounded-md text-ink-2 hover:bg-fill-1"
                  aria-label="取消重命名"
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
                    >{{ machine.online ? '在线' : '离线' }}</span
                  >
                </div>
                <div class="flex min-w-0 items-center gap-2 text-xs text-ink-2">
                  <DeviceOsTag :os="machine.os" :arch="machine.arch" /><span class="truncate"
                    >{{ machine.hostname }} ·
                    {{
                      machine.online ? '当前在线' : `最后在线 ${lastSeen(machine.last_seen_at)}`
                    }}</span
                  >
                </div>
              </template>
            </div>
            <template v-if="editingId !== machine.id && revokingId !== machine.id">
              <button
                type="button"
                class="grid place-items-center w-8 h-8 rounded-md text-ink-2 hover:text-ink hover:bg-fill-1 transition-colors duration-150"
                :aria-label="`重命名 ${machine.name || machine.hostname}`"
                title="重命名"
                @click="startRename(machine)"
              >
                <Pencil :size="14" />
              </button>
              <button
                type="button"
                class="grid place-items-center w-8 h-8 rounded-md text-ink-2 hover:text-danger-ink hover:bg-danger-soft transition-colors duration-150"
                :aria-label="`撤销 ${machine.name || machine.hostname}`"
                title="撤销设备"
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
                <span class="text-xs text-danger-ink"
                  >撤销后该设备会立即断开，需重新配对才能使用。</span
                >
                <div class="flex gap-2">
                  <button type="button" class="ms-btn ms-btn-ghost" @click="revokingId = null">
                    取消
                  </button>
                  <button
                    type="button"
                    data-testid="confirm-revoke"
                    class="ms-btn ms-btn-danger-solid"
                    :disabled="revokeBusy"
                    @click="confirmRevoke(machine.id)"
                  >
                    <Loader2 v-if="revokeBusy" :size="14" class="animate-spin" />确认撤销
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
          <p class="text-sm font-medium">还没有配对的设备</p>
          <p class="text-xs mt-1">添加你的电脑后，可以在会话中挂载给 Agent 使用。</p>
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
      downloadError.value = '读取安装命令失败，请重新打开“添加设备”'
      return
    }
    downloadURL.value = normalized
  } catch {
    downloadError.value = '读取安装命令失败，请重新打开“添加设备”'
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
  if (!value) return '未知'
  const time = new Date(value).getTime()
  if (Number.isNaN(time)) return '未知'
  const minutes = Math.floor((Date.now() - time) / 60000)
  if (minutes < 1) return '刚刚'
  if (minutes < 60) return `${minutes} 分钟前`
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return `${hours} 小时前`
  const days = Math.floor(hours / 24)
  if (days < 30) return `${days} 天前`
  return new Date(time).toLocaleDateString()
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
