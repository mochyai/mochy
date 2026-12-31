<script setup lang="ts">
import SandboxAccessNotice from '@/components/environments/SandboxAccessNotice.vue'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ChevronRight, Laptop, Loader2, Plus, Server } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import Collapse from '@/shared/ui/Collapse.vue'
import { takeLoginPair } from '@/shared/lib/loginReturn'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import {
  environmentDisplayName,
  environmentTargetId,
  useContainerInspectorStore,
} from '@/features/container-inspector'
import { useMachineStore } from '@/features/machines/stores/machineStore'
import DeviceOsTag from '@/features/machines/components/DeviceOsTag.vue'
import type { UserMachine } from '@/features/machines/types'
import EnvironmentMasterRow from './EnvironmentMasterRow.vue'
import PairDeviceModal from './PairDeviceModal.vue'
import { VIRTUAL_EMPTY_ID, environmentStatus, isEnvMatch } from './envDisplay'
import { useEnvironmentSelection } from './useEnvironmentSelection'

const props = withDefaults(
  defineProps<{
    activeId?: string
    collapsed?: boolean
    detailVisible?: boolean
    embedded?: boolean
    fullBleed?: boolean
  }>(),
  {
    activeId: '',
    collapsed: false,
    embedded: false,
    fullBleed: false,
  }
)

const emit = defineEmits<{
  select: [id: string]
}>()

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const capabilities = useCapabilitiesStore()
const containerStore = useContainerInspectorStore()
const machineStore = useMachineStore()

const nowMs = ref(Date.now())
const tempExpanded = ref(false)
const pairModalOpen = ref(false)
const pendingPairToken = ref(takeLoginPair())

let refreshTimer: ReturnType<typeof setInterval> | undefined
let clockTimer: ReturnType<typeof setInterval> | undefined
let releaseContainerView: (() => void) | undefined

onMounted(() => {
  releaseContainerView = containerStore.retainEnvironmentView()
  // Devices are only asked for once the deployment has said whether it has any,
  // so a server without them never sees the requests.
  void (capabilities.loaded ? Promise.resolve() : capabilities.load()).then(() => {
    void machineStore.load()
    void machineStore.ensureHostLoaded(true)
  })
  void containerStore.loadContainers()
  void machineStore.ensureDefaultLoaded(true)
  refreshTimer = setInterval(() => void containerStore.loadContainers(), 15000)
  clockTimer = setInterval(() => {
    nowMs.value = Date.now()
  }, 30000)
})

onBeforeUnmount(() => {
  releaseContainerView?.()
  releaseContainerView = undefined
  clearInterval(refreshTimer)
  clearInterval(clockTimer)
})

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
  [pendingPairToken, () => machineStore.pairing],
  ([token, pairing]) => {
    if (pairing === false) {
      pendingPairToken.value = ''
      pairModalOpen.value = false
      return
    }
    if (!token || pairing !== true) return
    pairModalOpen.value = true
  },
  { immediate: true }
)

const canPair = computed(
  () => machineStore.pairing === true && capabilities.machinesEnabled !== false
)
const { sandboxesEnabled, workspaces, ephemerals, defaultId } = useEnvironmentSelection()

const computers = computed(() => {
  const list: Array<{ machine: UserMachine; isHost: boolean }> = []
  if (machineStore.host) list.push({ machine: machineStore.host, isHost: true })
  for (const m of machineStore.machines) {
    if (machineStore.host && m.id === machineStore.host.id) continue
    list.push({ machine: m, isHost: false })
  }
  return list
})

const showVirtualSection = computed(
  () => !machineStore.sandboxLocked && (sandboxesEnabled.value || workspaces.value.length > 0)
)

const effectiveActiveId = computed(() => props.activeId || defaultId.value || '')

// A wide layout already explains the restriction in the empty detail pane.
const showAccessNotice = computed(
  () =>
    !props.collapsed &&
    machineStore.sandboxLocked &&
    (!props.detailVisible ||
      computers.value.some(({ machine }) => machine.id === effectiveActiveId.value))
)

watch(
  [() => props.activeId, ephemerals],
  ([id, list]) => {
    if (id && list.some((env) => isEnvMatch(env, id))) {
      tempExpanded.value = true
    }
  },
  { immediate: true }
)

const isSelected = (id: string) => effectiveActiveId.value === id

const openPairModal = () => {
  pendingPairToken.value = ''
  pairModalOpen.value = true
}

const closePairModal = () => {
  pairModalOpen.value = false
  pendingPairToken.value = ''
}
</script>

<template>
  <div
    class="flex h-full min-h-0 flex-col overflow-hidden"
    :class="{ 'items-center': collapsed }"
    data-testid="environments-master-list"
  >
    <div
      class="shrink-0 md:pt-2"
      :style="fullBleed ? { paddingTop: 'env(safe-area-inset-top)' } : undefined"
    >
      <div class="flex h-[52px] items-center justify-between px-3 md:px-2">
        <h1 v-if="!collapsed" class="text-lg font-medium text-ink">{{ t('env.title') }}</h1>
        <Server v-else :size="18" class="mx-auto text-ink-2" aria-hidden="true" />
      </div>
    </div>

    <div
      class="master-scroll min-h-0 flex-1 overflow-y-auto px-2 md:px-0 pb-[calc(env(safe-area-inset-bottom)+var(--mobile-nav-clearance))] md:pb-4"
    >
      <div
        v-if="
          containerStore.isLoading &&
          !workspaces.length &&
          !computers.length &&
          !machineStore.loaded
        "
        class="flex justify-center py-10"
        role="status"
      >
        <Loader2 :size="18" class="animate-spin text-ink-3" aria-hidden="true" />
      </div>

      <template v-else>
        <div v-if="showAccessNotice" class="px-2.5 pb-3">
          <SandboxAccessNotice />
        </div>
        <!-- Section 1: 我的电脑 (shown first; hidden when 0 personal machines) -->
        <section
          v-if="computers.length > 0"
          class="master-section"
          :aria-label="t('env.sectionComputers')"
          data-testid="env-section-computers"
        >
          <div v-if="!collapsed" class="px-2.5 pb-1.5 text-xs text-ink-3">
            {{ t('env.sectionComputers') }}
          </div>
          <div class="flex flex-col gap-0.5">
            <EnvironmentMasterRow
              v-for="item in computers"
              :key="item.machine.id"
              :icon="Laptop"
              :name="item.machine.name || item.machine.hostname"
              :chip="
                item.isHost
                  ? t('devices.thisDevice')
                  : machineStore.defaultMachineId === item.machine.id
                    ? t('env.defaultChip')
                    : undefined
              "
              :lamp-class="item.machine.online ? 'ms-lamp-ok' : 'ms-lamp-off'"
              :selected="isSelected(item.machine.id)"
              :collapsed="collapsed"
              @select="emit('select', item.machine.id)"
            >
              <template #sub>
                <DeviceOsTag :os="item.machine.os" :arch="item.machine.arch" />
              </template>
            </EnvironmentMasterRow>

            <button
              v-if="canPair && !collapsed"
              type="button"
              class="add-row-btn"
              data-testid="add-device-btn"
              @click="openPairModal"
            >
              <Plus :size="15" aria-hidden="true" />
              <span>{{ t('devices.addDevice') }}</span>
            </button>
          </div>
        </section>

        <!-- Section 2: Virtual environments (no top + New; 0-VM smooth invite; 1-VM no Default badge) -->
        <section
          v-if="showVirtualSection"
          class="master-section"
          :aria-label="t('env.sectionVirtual')"
          data-testid="env-section-workspaces"
        >
          <div v-if="!collapsed" class="px-2.5 pb-1.5 text-xs text-ink-3">
            {{ t('env.sectionVirtual') }}
          </div>
          <div class="flex flex-col gap-0.5">
            <button
              v-if="workspaces.length === 0"
              type="button"
              class="venv-sidebar-invite"
              :class="{ 'nav-selected': isSelected(VIRTUAL_EMPTY_ID), 'justify-center': collapsed }"
              data-testid="sidebar-create-workspace-invite"
              @click="emit('select', VIRTUAL_EMPTY_ID)"
            >
              <span class="grid h-5 w-5 shrink-0 place-items-center text-accent-ink">
                <Plus :size="16" aria-hidden="true" />
              </span>
              <span v-if="!collapsed" class="truncate text-sm font-medium text-ink">{{
                t('env.newWorkspace')
              }}</span>
            </button>

            <EnvironmentMasterRow
              v-for="env in workspaces"
              v-else
              :key="environmentTargetId(env)"
              :icon="Server"
              :name="environmentDisplayName(env)"
              :chip="workspaces.length > 1 && env.is_default ? t('env.defaultChip') : undefined"
              :lamp-class="environmentStatus(env, nowMs).lamp"
              :subline="environmentStatus(env, nowMs).text"
              :selected="isSelected(environmentTargetId(env))"
              :collapsed="collapsed"
              @select="emit('select', environmentTargetId(env))"
            />
          </div>
        </section>

        <!-- Section 3: Temporary environments (hidden when 0; collapsed by default via Collapse.vue) -->
        <section
          v-if="ephemerals.length > 0 && !collapsed"
          class="temp-collapse-wrap"
          :aria-label="t('env.sectionEphemeral')"
          data-testid="env-section-ephemeral"
        >
          <button
            type="button"
            class="temp-collapse-btn"
            :aria-expanded="tempExpanded"
            data-testid="toggle-ephemeral-btn"
            @click="tempExpanded = !tempExpanded"
          >
            <span class="temp-collapse-chevron" :class="{ 'is-open': tempExpanded }">
              <ChevronRight :size="14" aria-hidden="true" />
            </span>
            <span>{{ t('env.ephemeralCount', { count: ephemerals.length }) }}</span>
          </button>

          <Collapse :open="tempExpanded">
            <div class="flex flex-col gap-0.5 pt-1">
              <EnvironmentMasterRow
                v-for="tmp in ephemerals"
                :key="environmentTargetId(tmp)"
                :icon="Server"
                :icon-size="17"
                :name="environmentDisplayName(tmp)"
                :lamp-class="environmentStatus(tmp, nowMs).lamp"
                :subline="environmentStatus(tmp, nowMs).text"
                :selected="isSelected(environmentTargetId(tmp))"
                @select="emit('select', environmentTargetId(tmp))"
              />
            </div>
          </Collapse>
        </section>
      </template>
    </div>

    <div
      v-if="computers.length === 0 && canPair && !collapsed"
      class="shrink-0 border-t border-line px-2 pt-2 md:px-0 pb-[calc(env(safe-area-inset-bottom)+var(--mobile-nav-footer-clearance))] md:pb-2"
    >
      <button
        type="button"
        class="add-row-btn"
        data-testid="add-device-bottom-btn"
        @click="openPairModal"
      >
        <Plus :size="15" aria-hidden="true" />
        <span>{{ t('devices.addDevice') }}</span>
      </button>
    </div>

    <PairDeviceModal
      :is-open="pairModalOpen"
      :initial-token="pendingPairToken"
      @close="closePairModal"
      @paired="(m) => emit('select', m.id)"
    />
  </div>
</template>

<style scoped>
.master-scroll {
  scrollbar-width: none;
}

.master-scroll::-webkit-scrollbar {
  display: none;
}

.master-section + .master-section {
  margin-top: 20px;
}

.add-row-btn {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  min-height: 44px;
  padding: 6px 10px;
  margin-top: 4px;
  border-radius: var(--radius-md);
  font-size: var(--text-xs);
  font-weight: 500;
  color: var(--accent-ink);
  transition: background-color 140ms;
}

@media (min-width: 768px) {
  .add-row-btn {
    min-height: 36px;
  }
}

.add-row-btn:hover {
  background: var(--fill-1);
}

.venv-sidebar-invite {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  min-height: 44px;
  padding: 10px;
  border-radius: var(--radius-md);
  border: 1px dashed var(--line-strong);
  text-align: left;
  transition:
    background-color 150ms,
    border-color 150ms,
    box-shadow 150ms;
}

.venv-sidebar-invite:hover {
  background: var(--accent-fill-1);
  border-color: var(--accent-color);
}

.venv-sidebar-invite.nav-selected {
  background: var(--selected-surface);
  border-style: solid;
  border-color: var(--line-strong);
  box-shadow: var(--elev-0);
}

.temp-collapse-wrap {
  margin-top: 20px;
  padding-top: 12px;
  position: relative;
}

.temp-collapse-wrap::before {
  content: '';
  position: absolute;
  left: 8px;
  right: 8px;
  top: 0;
  height: 1px;
  background: linear-gradient(
    90deg,
    transparent 0%,
    var(--line) 15%,
    var(--line) 85%,
    transparent 100%
  );
  pointer-events: none;
}

.temp-collapse-btn {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  min-height: 44px;
  padding: 6px 10px;
  border-radius: var(--radius-md);
  font-size: var(--text-xs);
  color: var(--ink-3);
  text-align: left;
  transition:
    background-color 140ms,
    color 140ms;
}

@media (min-width: 768px) {
  .temp-collapse-btn {
    min-height: 32px;
  }
}

.temp-collapse-btn:hover {
  background: var(--fill-1);
  color: var(--ink-2);
}

.temp-collapse-chevron {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 14px;
  height: 14px;
  transition: transform var(--motion-layout-duration) var(--motion-layout);
}

.temp-collapse-chevron.is-open {
  transform: rotate(90deg);
}
</style>
