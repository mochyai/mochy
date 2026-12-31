import { locale, t } from '@/shared/i18n'

const WORKSPACE_NUM_RE = /^工作区 (\d+)$/ // i18n-match
const EPHEMERAL_TITLE_RE = /^临时沙箱 · (.+)$/ // i18n-match

/**
 * Localizes server-assigned default world names ("工作区", "工作区 N", "临时沙箱",
 * "临时沙箱 · <title>") at the display boundary while leaving user-customized names untouched.
 */
export function formatWorldDisplayName(name: string): string {
  if (locale.value === 'zh-CN' || !name) return name
  if (name === '工作区') return t('session.panel.workspace') // i18n-match
  const wsMatch = WORKSPACE_NUM_RE.exec(name)
  if (wsMatch?.[1]) return t('session.panel.workspaceNumbered', { n: wsMatch[1] })
  if (name === '临时沙箱') return t('session.panel.ephemeralSandbox') // i18n-match
  const ephMatch = EPHEMERAL_TITLE_RE.exec(name)
  if (ephMatch?.[1]) return t('session.panel.ephemeralSandboxNamed', { title: ephMatch[1] })
  return name
}
