import { computed, watch, type Component } from 'vue'
import { getActivePinia } from 'pinia'
import type { RouteLocationRaw, RouteRecordRaw, Router } from 'vue-router'
import type { RunTrouble } from '@/features/chat/types'
import {
  registerExtensionSettingsSection,
  subOfParam,
} from '@/shared/composables/useDestinationNav'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'

export interface DeploymentSettingsSection {
  section: string
  label: string | (() => string)
  icon: Component
  /** Optional short status note rendered with warning emphasis next to the row label. */
  note?: () => string
  ownHeader?: boolean
  component: Component<{ sub?: string[]; standalone?: boolean; fullBleed?: boolean }>
}

export interface DeploymentStandalonePage {
  /** Path segment nested under `/chat/` (e.g. 'console' -> '/chat/console/:sub*'). */
  path: string
  label: string | (() => string)
  icon: Component
  /** Optional calm trailing figure shown beside the external arrow in Settings. */
  meta?: () => string
  /** Optional warning note shown when attention is required. */
  note?: () => string
  /** Optional predicate hiding the navigation row while keeping the route directly reachable. */
  hidden?: () => boolean
  /** Route-level component (use `() => import(...)` for Vue Router lazy loading & error recovery). */
  component: Component | (() => Promise<Component | { default: Component }>)
}

/** Resolves a static or reactive extension label. */
export function resolveExtensionLabel(label: string | (() => string)): string {
  return typeof label === 'function' ? label() : label
}

export interface DeploymentUI {
  id: string
  layout?: Component<{ conversationId?: string }>
  runActions?: Component<{ trouble: RunTrouble }>
  balanceActions?: Component<{ channelId: string }>
  sandboxActions?: Component
  settingsSection?: DeploymentSettingsSection
  standalonePage?: DeploymentStandalonePage
  channelLinks?: Component<{ channelId: string }>
  /** Optional display formatter for a deployment channel's balance figure. */
  formatChannelBalance?: (channel: { id: string; balance: number; currency?: string }) => string
}

export const DEPLOYMENT_PAGE_ROUTE_NAME = 'deployment-page'

const RESERVED_CHAT_SEGMENTS = new Set([
  'c',
  'draft',
  'environments',
  'files',
  'settings',
  'models',
  'forbidden',
])

const VALID_SEGMENT_RE = /^[a-z0-9-]+$/

export function normalizeStandalonePath(raw: string): string {
  const slug = raw.trim().replace(/^\/+|\/+$/g, '')
  if (!slug || !VALID_SEGMENT_RE.test(slug) || RESERVED_CHAT_SEGMENTS.has(slug)) return ''
  return slug
}

/**
 * Resolves a validated standalone page descriptor so route registration, reactive
 * revocation, and Settings navigation always share the same validity gate.
 */
export function resolveStandalonePage(
  ui?: DeploymentUI | null
): { page: DeploymentStandalonePage; slug: string } | null {
  const page = ui?.standalonePage
  if (!page) return null
  const slug = normalizeStandalonePath(page.path)
  return slug ? { page, slug } : null
}

/** Named route target for the deployment standalone page (single source of truth for callers). */
export function deploymentPageLocation(...sub: string[]): RouteLocationRaw {
  return { name: DEPLOYMENT_PAGE_ROUTE_NAME, params: { sub } }
}

// One deployment entry, selected at build time. The server controls availability.
const entry = import.meta.glob<DeploymentUI>('./deployment/index.ts', {
  eager: true,
  import: 'default',
})['./deployment/index.ts']

/**
 * Registers build-time deployment UI navigation seams once Pinia is installed.
 * Availability remains gated reactively on the server's advertised capabilities.
 */
export function initDeploymentUI(router?: Router): void {
  if (!entry) return
  const id = entry.id
  if (resolveStandalonePage(entry)) {
    if (router && getActivePinia()) {
      const capabilities = useCapabilitiesStore()
      watch(
        [() => capabilities.loaded, () => capabilities.extensions],
        () => {
          if (
            router.currentRoute.value.name === DEPLOYMENT_PAGE_ROUTE_NAME &&
            capabilities.loaded &&
            !capabilities.extensions.includes(id)
          ) {
            void router.replace('/chat')
          }
        },
        { immediate: true }
      )
    }
    return
  }
  if (!entry.settingsSection?.section) return
  registerExtensionSettingsSection(entry.settingsSection.section, () =>
    getActivePinia() ? useCapabilitiesStore().extensions.includes(id) : false
  )
}

/**
 * Builds optional standalone routes nested under `/chat/` (preserving iOS PWA launch-path scope)
 * for a deployment UI descriptor. Returns [] when no valid standalone page is configured.
 */
export function deploymentRoutesFor(ui?: DeploymentUI | null): RouteRecordRaw[] {
  const resolved = resolveStandalonePage(ui)
  if (!ui || !resolved) return []
  const { page, slug } = resolved
  const id = ui.id
  return [
    {
      path: `/chat/${slug}/:sub*`,
      name: DEPLOYMENT_PAGE_ROUTE_NAME,
      component: page.component,
      props: (to) => ({ sub: subOfParam(to.params.sub) }),
      meta: { requiresAuth: true },
      beforeEnter: async () => {
        const capabilities = useCapabilitiesStore()
        // When warm-started with cached identity, global beforeEach skips load();
        // fetch capabilities once if this extension is not yet advertised.
        if (
          !capabilities.loaded &&
          capabilities.identity !== '' &&
          !capabilities.extensions.includes(id)
        ) {
          await capabilities.load()
        }
        return capabilities.extensions.includes(id) ? true : { path: '/chat', replace: true }
      },
    },
    {
      path: `/chat/settings/${slug}/:sub*`,
      redirect: (to) => ({
        name: DEPLOYMENT_PAGE_ROUTE_NAME,
        params: { sub: subOfParam(to.params.sub) },
        query: to.query,
        hash: to.hash,
      }),
    },
  ]
}

/**
 * Builds optional standalone routes for the build-time deployment entry.
 * Returns [] in open-source builds with no deployment entry.
 */
export function deploymentRoutes(): RouteRecordRaw[] {
  return deploymentRoutesFor(entry)
}

export function useDeploymentUI() {
  const capabilities = entry && useCapabilitiesStore()
  return computed(() => (entry && capabilities?.extensions?.includes(entry.id) ? entry : undefined))
}
