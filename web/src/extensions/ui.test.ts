import { computed, ref } from 'vue'
import { describe, expect, it } from 'vitest'
import {
  DEPLOYMENT_PAGE_ROUTE_NAME,
  deploymentPageLocation,
  deploymentRoutesFor,
  normalizeStandalonePath,
  resolveExtensionLabel,
  resolveStandalonePage,
} from './ui'

describe('extensions/ui standalone page seam', () => {
  it('normalizes standalone page slugs and rejects reserved or malformed paths', () => {
    expect(normalizeStandalonePath('console')).toBe('console')
    expect(normalizeStandalonePath(' /my-console/ ')).toBe('my-console')
    expect(normalizeStandalonePath('')).toBe('')
    expect(normalizeStandalonePath('   ')).toBe('')
    expect(normalizeStandalonePath('settings')).toBe('')
    expect(normalizeStandalonePath('models')).toBe('')
    expect(normalizeStandalonePath('forbidden')).toBe('')
    expect(normalizeStandalonePath('environments')).toBe('')
    expect(normalizeStandalonePath('a/b')).toBe('')
    expect(normalizeStandalonePath('bad space')).toBe('')
    expect(normalizeStandalonePath('bad?q=1')).toBe('')
    expect(normalizeStandalonePath('bad#hash')).toBe('')
  })

  it('resolves standalone pages only when the slug is valid and non-reserved', () => {
    const stubComponent = { template: '<div />' }
    expect(resolveStandalonePage(undefined)).toBeNull()
    expect(
      resolveStandalonePage({
        id: 'ext',
        standalonePage: {
          path: 'settings',
          label: 'Bad',
          icon: stubComponent,
          component: stubComponent,
        },
      })
    ).toBeNull()
    const ok = resolveStandalonePage({
      id: 'ext',
      standalonePage: {
        path: ' /console/ ',
        label: 'Console',
        icon: stubComponent,
        component: stubComponent,
      },
    })
    expect(ok?.slug).toBe('console')
    expect(ok?.page.label).toBe('Console')
  })

  it('builds named route locations for the standalone page', () => {
    expect(deploymentPageLocation()).toEqual({
      name: DEPLOYMENT_PAGE_ROUTE_NAME,
      params: { sub: [] },
    })
    expect(deploymentPageLocation('usage')).toEqual({
      name: DEPLOYMENT_PAGE_ROUTE_NAME,
      params: { sub: ['usage'] },
    })
  })

  it('builds standalone and redirect routes only for valid deployment descriptors', () => {
    const stubComponent = { template: '<div />' }
    expect(deploymentRoutesFor(undefined)).toEqual([])
    expect(
      deploymentRoutesFor({
        id: 'ext',
        standalonePage: {
          path: 'settings',
          label: 'Bad',
          icon: stubComponent,
          component: stubComponent,
        },
      })
    ).toEqual([])
    const routes = deploymentRoutesFor({
      id: 'ext',
      standalonePage: {
        path: 'console',
        label: 'Console',
        icon: stubComponent,
        component: stubComponent,
      },
    })
    expect(routes.map((r) => r.path)).toEqual([
      '/chat/console/:sub*',
      '/chat/settings/console/:sub*',
    ])
  })

  it('keeps standalone routes reachable even when the navigation entry is hidden', () => {
    const stubComponent = { template: '<div />' }
    const routes = deploymentRoutesFor({
      id: 'ext',
      standalonePage: {
        path: 'console',
        label: 'Console',
        icon: stubComponent,
        hidden: () => true,
        component: stubComponent,
      },
    })
    expect(routes.map((r) => r.path)).toEqual([
      '/chat/console/:sub*',
      '/chat/settings/console/:sub*',
    ])
  })

  it('resolves static strings and reactive getter labels', () => {
    expect(resolveExtensionLabel('Console')).toBe('Console')

    const active = ref<'zh-CN' | 'en'>('zh-CN')
    const dynamicLabel = () => (active.value === 'zh-CN' ? '控制台' : 'Console')
    const resolved = computed(() => resolveExtensionLabel(dynamicLabel))
    expect(resolved.value).toBe('控制台')

    active.value = 'en'
    expect(resolved.value).toBe('Console')
  })
})
