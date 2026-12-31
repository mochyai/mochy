<template>
  <!-- Settings master list: account card on top, one-tap section rows below,
       version footer at the bottom. Mobile renders this embedded in the sidebar
       (no back button — leave via the bottom nav); desktop renders it as the left
       column of the master-detail shell with the active section highlighted. -->
  <div
    class="settings-list h-full min-h-0 flex flex-col overflow-hidden relative"
    :class="embedded || fullBleed ? '' : 'workspace-material rounded-2xl border'"
  >
    <!-- Header: back button only when standalone (mobile sidebar leaves via nav). -->
    <div
      class="shrink-0"
      :style="fullBleed || embedded ? { paddingTop: 'env(safe-area-inset-top)' } : undefined"
    >
      <div class="flex items-center gap-1 px-2 md:px-3 h-[52px]">
        <button
          v-if="!embedded"
          type="button"
          class="header-chip grid place-items-center w-11 h-11 rounded-full text-ink-2 hover:text-ink hover:bg-fill-1 transition-colors duration-150 shrink-0"
          :aria-label="t('common.back')"
          @click="emit('close')"
        >
          <ChevronLeft class="w-5 h-5" />
        </button>
        <h1 v-if="!collapsed" class="text-lg font-medium text-ink px-2">
          {{ t('settings.title') }}
        </h1>
        <Settings v-else :size="18" class="mx-auto text-ink-2" aria-hidden="true" />
      </div>
    </div>

    <!-- Scrollable list. Flat rows separated by spacing + hover — the same idiom
         as the conversation / cloud-space / container sidebars (no boxed groups,
         no divider lines). -->
    <div class="flex-1 min-h-0 overflow-y-auto">
      <div class="mx-auto w-full max-w-2xl px-2 md:px-3 py-2 space-y-2">
        <!-- Account row (avatar + identity, like a conversation row) -->
        <button
          v-if="isAuthEnabled"
          type="button"
          class="settings-navigation-row nav-row w-full rounded-md flex items-center gap-3 p-3 transition-colors duration-150 text-left"
          :class="{ 'nav-selected': activeSection === 'account', 'justify-center px-2': collapsed }"
          :aria-current="activeSection === 'account' ? 'page' : undefined"
          :title="collapsed ? userDisplayName || t('settings.section.account') : undefined"
          @click="emit('select', 'account')"
        >
          <div class="shrink-0">
            <img
              v-if="avatarUrl && !avatarFailed"
              :src="avatarUrl"
              :alt="userDisplayName"
              class="w-10 h-10 rounded-full object-cover border border-edge"
              @error="avatarFailed = true"
            />
            <div
              v-else
              class="w-10 h-10 rounded-full bg-accent-fill-1 flex items-center justify-center text-primary text-base font-semibold"
            >
              {{ userInitials }}
            </div>
          </div>
          <div v-if="!collapsed" class="min-w-0 flex-1">
            <div class="text-sm text-ink truncate">
              {{ user ? userDisplayName : t('settings.notLoggedIn') }}
            </div>
            <div v-if="user?.email" class="text-xs text-ink-2 truncate">
              {{ user.email }}
            </div>
            <div v-else-if="!user" class="text-xs text-ink-2">{{ t('settings.clickToLogin') }}</div>
          </div>
          <ChevronRight v-if="!collapsed" class="w-4 h-4 text-ink-3 shrink-0" />
        </button>

        <!-- Local-user row (auth disabled) — not actionable. -->
        <div
          v-else
          class="w-full flex items-center gap-3 p-3 rounded-xl"
          :class="{ 'justify-center px-2': collapsed }"
        >
          <div
            class="w-10 h-10 rounded-full bg-fill-1 flex items-center justify-center text-ink-3 shrink-0"
          >
            <User :size="20" />
          </div>
          <div v-if="!collapsed" class="min-w-0 flex-1">
            <div class="text-sm text-ink">{{ t('settings.localUser') }}</div>
            <div class="text-xs text-ink-2">{{ t('settings.multiUserAuthDisabled') }}</div>
          </div>
        </div>

        <!-- Section rows -->
        <button
          v-for="item in sectionItems"
          :key="item.section"
          type="button"
          class="settings-navigation-row nav-row w-full rounded-md flex items-center gap-3 p-3 transition-colors duration-150 text-left"
          :class="{
            'nav-selected': activeSection === item.section,
            'justify-center px-2': collapsed,
          }"
          :aria-current="activeSection === item.section ? 'page' : undefined"
          :title="collapsed ? item.label : undefined"
          @click="emit('select', item.section)"
        >
          <component :is="item.icon" :size="20" class="nav-icon w-5 h-5 text-ink-3 shrink-0" />
          <span v-if="!collapsed" class="flex-1 text-sm text-ink">{{ item.label }}</span>
          <span v-if="!collapsed && item.note" class="text-xs text-warn-ink">{{ item.note }}</span>
          <ChevronRight v-if="!collapsed" class="w-4 h-4 text-ink-3 shrink-0" />
        </button>

        <!-- Standalone deployment page: visually separated below core settings with an external-style arrow. -->
        <div v-if="standaloneEntry" class="pt-2 mt-2 border-t border-edge">
          <RouterLink
            :to="standaloneEntry.to"
            class="settings-navigation-row nav-row w-full rounded-md flex items-center gap-3 p-3 transition-colors duration-150 text-left"
          >
            <component
              :is="standaloneEntry.icon"
              :size="20"
              class="nav-icon w-5 h-5 text-ink-3 shrink-0"
            />
            <span class="flex-1 whitespace-nowrap text-sm text-ink">{{
              standaloneEntry.label
            }}</span>
            <span v-if="standaloneEntry.note" class="truncate text-xs text-warn-ink">{{
              standaloneEntry.note
            }}</span>
            <span v-else-if="standaloneEntry.meta" class="text-xs text-ink-2 tabular-nums">{{
              standaloneEntry.meta
            }}</span>
            <ArrowUpRight class="w-4 h-4 text-ink-3 shrink-0" />
          </RouterLink>
        </div>
      </div>
    </div>

    <!-- Version footer -->
    <div
      v-if="!collapsed"
      class="shrink-0 px-4 py-2 md:px-5 border-t border-edge flex items-center justify-center gap-1.5"
      :class="
        embedded
          ? 'pb-[calc(env(safe-area-inset-bottom)+var(--mobile-nav-footer-clearance))] md:pb-2'
          : ''
      "
    >
      <GitCommitHorizontal :size="10" class="text-ink-2" />
      <span class="text-xs font-mono text-ink-2 tracking-wide">
        {{ commitHash }}
      </span>
      <span class="text-xs text-ink-3">&middot;</span>
      <Server :size="10" class="text-ink-2" />
      <span class="text-xs font-mono text-ink-2 tracking-wide">
        <Loader2 v-if="backendLoading" :size="10" class="animate-spin" />
        <template v-else>{{ backendHash }}</template>
      </span>
      <!-- Force-refresh: unregister SWs + purge caches + reload. Lives next to the
           version so users who notice a stale build can pull the newest frontend on
           demand — the safety net for when autoUpdate has not landed yet (mobile/PWA). -->
      <button
        type="button"
        class="ml-1.5 grid place-items-center w-6 h-6 rounded-full text-ink-2 hover:text-ink hover:bg-fill-1 transition-colors duration-150 disabled:opacity-50"
        :disabled="refreshing"
        :aria-label="t('settings.forceRefresh')"
        :title="t('settings.forceRefresh')"
        @click="forceRefresh"
      >
        <Loader2 v-if="refreshing" :size="12" class="animate-spin" />
        <RotateCw v-else :size="12" />
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onMounted, type Component } from 'vue'
import { RouterLink } from 'vue-router'
import { useI18n } from '@/shared/i18n'
import {
  ArrowUpRight,
  ChevronLeft,
  ChevronRight,
  GitCommitHorizontal,
  Server,
  Settings,
  Loader2,
  User,
  SlidersHorizontal,
  Palette,
  Boxes,
  BarChart3,
  RotateCw,
  Globe,
} from '@/shared/icons'
import {
  deploymentPageLocation,
  resolveExtensionLabel,
  resolveStandalonePage,
  useDeploymentUI,
} from '@/extensions/ui'
import { fetchBackendVersion } from '@/shared/api/systemApi'
import { officialChannelExhausted, useOfficialChannelStore } from '@/features/provider'
import AgentSymbol from '@/shared/ui/AgentSymbol.vue'
import { useAuth } from '@/features/auth/composables/useAuth'
import { useUserProfile } from '@/features/auth/composables/useUserProfile'
import type { SettingsSection } from '@/shared/composables/useDestinationNav'

withDefaults(
  defineProps<{
    activeSection?: SettingsSection | ''
    embedded?: boolean
    fullBleed?: boolean
    collapsed?: boolean
  }>(),
  { activeSection: '', embedded: false, fullBleed: false, collapsed: false }
)

const emit = defineEmits<{
  (e: 'select', section: SettingsSection): void
  (e: 'close'): void
}>()

const commitHash = __COMMIT_HASH__
const backendHash = ref('')
const backendLoading = ref(false)
const refreshing = ref(false)

// Force the freshest frontend build. A plain reload is not enough: the precache
// service worker would still serve the old cached shell/assets. So we tear down every
// SW + Cache Storage entry first, guaranteeing the reload goes to the network.
async function forceRefresh() {
  if (refreshing.value) return
  refreshing.value = true
  try {
    if ('serviceWorker' in navigator) {
      const regs = await navigator.serviceWorker.getRegistrations()
      await Promise.all(regs.map((r) => r.unregister()))
    }
    if ('caches' in window) {
      const keys = await caches.keys()
      await Promise.all(keys.map((k) => caches.delete(k)))
    }
  } catch {
    // Even if teardown partially fails, fall through to a reload — best effort.
  }
  // SW + caches are gone, so this navigation goes to the network for a fresh shell.
  window.location.reload()
}

const { isAuthEnabled, isAdmin } = useAuth()
const { user, userDisplayName, userInitials, avatarUrl } = useUserProfile()
const avatarFailed = ref(false)

interface SectionItem {
  section: SettingsSection
  label: string
  icon: Component
  /** A warning beside the label: something in the section stops requests. */
  note?: string
}

// An official channel out of balance skips requests: said on 渠道 before it is opened.
const { t } = useI18n()
const ui = useDeploymentUI()
const officialChannels = useOfficialChannelStore()
const channelsNote = computed(() =>
  officialChannels.channels.some(officialChannelExhausted) ? t('settings.channelsExhausted') : ''
)

const sectionItems = computed<SectionItem[]>(() => {
  const items: SectionItem[] = [
    { section: 'features', label: t('settings.section.features'), icon: SlidersHorizontal },
    { section: 'display', label: t('settings.section.display'), icon: Palette },
    {
      section: 'channels',
      label: t('settings.section.channels'),
      icon: Server,
      note: channelsNote.value,
    },
    { section: 'models', label: t('settings.section.models'), icon: Boxes },
    { section: 'agents', label: t('settings.section.agents'), icon: AgentSymbol },
    { section: 'search', label: t('settings.section.search'), icon: Globe },
  ]
  // Usage statistics is admin-only (backend enforces 403; this just hides the entry).
  if (isAdmin.value) {
    items.push({ section: 'usage', label: t('settings.section.usage'), icon: BarChart3 })
  }
  const ext = !resolveStandalonePage(ui.value) ? ui.value?.settingsSection : undefined
  if (ext) {
    items.push({
      section: ext.section,
      label: resolveExtensionLabel(ext.label),
      icon: ext.icon,
      note: ext.note?.() || undefined,
    })
  }
  return items
})

const standaloneEntry = computed(() => {
  const resolved = resolveStandalonePage(ui.value)
  if (!resolved || resolved.page.hidden?.()) return undefined
  const { page } = resolved
  return {
    to: deploymentPageLocation(),
    label: resolveExtensionLabel(page.label),
    icon: page.icon,
    note: page.note?.() || '',
    meta: page.meta?.() || '',
  }
})

onMounted(() => {
  avatarFailed.value = false
  backendLoading.value = true
  backendHash.value = ''
  fetchBackendVersion()
    .then((v) => {
      backendHash.value = v
    })
    .finally(() => {
      backendLoading.value = false
    })
})
</script>

<style scoped>
.settings-navigation-row:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: -2px;
}
/* Forced colours outline the selected row inside, in the same colour and weight as this ring
 * (nav-selected.css), so a focused row and the selected one would look alike. The ring steps
 * outside there, where the global focus ring sits; the list's padding and row gap hold it. */
@media (forced-colors: active) {
  .settings-navigation-row:focus-visible {
    outline-offset: 2px;
  }
}
</style>
