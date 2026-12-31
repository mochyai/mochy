import { afterEach, describe, expect, it } from 'vitest'
import { setLocalePreference } from '@/shared/i18n'
import type { ContainerDetail } from '@/features/container-inspector'
import { nextWorkspacePlaceholder } from './envDisplay'

const workspace = (name: string, id = 'w1'): ContainerDetail => ({
  id,
  name,
  state: 'running',
  persistent: true,
  work_dir: '/workspace',
  network_mode: 'bridge',
  image: 'mochy/sandbox',
  status: 'Up',
  created: 1700000000,
})

describe('nextWorkspacePlaceholder', () => {
  afterEach(() => {
    setLocalePreference('zh-CN')
  })

  it('avoids colliding with the server default Chinese workspace name when UI is in English', () => {
    setLocalePreference('en')
    expect(nextWorkspacePlaceholder([])).toBe('Workspace')
    expect(nextWorkspacePlaceholder([workspace('工作区')])).toBe('Workspace 2')
    expect(nextWorkspacePlaceholder([workspace('工作区'), workspace('Workspace 2', 'w2')])).toBe(
      'Workspace 3'
    )
  })

  it('numbers workspaces sequentially in Chinese', () => {
    setLocalePreference('zh-CN')
    expect(nextWorkspacePlaceholder([])).toBe('工作区')
    expect(nextWorkspacePlaceholder([workspace('工作区')])).toBe('工作区 2')
  })
})
