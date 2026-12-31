// Where the chat's settings entry leads: the page of what the user is looking at.
import type { SettingsSection } from '@/shared/composables/useDestinationNav'
import { t } from '@/shared/i18n'

/**
 * The entry: its text, the shorter one where a name does not fit (the session panel's
 * button), and the settings page it opens (a section and the path below it).
 */
export interface SettingsEntry {
  label: string
  short: string
  section: SettingsSection
  sub: string[]
}

/**
 * In Agent mode on a saved Agent, that Agent's page; otherwise (Chat mode, the temporary
 * Agent) the model in use. A model the list no longer has, or none chosen, leaves the
 * model list.
 */
export function settingsEntry(input: {
  mode: 'agent' | 'chat'
  /** The saved Agent in use, if any. */
  agent?: { id: string; name: string }
  model: string
  models: { id: string; name: string }[]
}): SettingsEntry {
  const { mode, agent, model, models } = input
  if (mode === 'agent' && agent)
    return {
      label: t('settings.entry.editAgent', { name: agent.name }),
      short: t('settings.entry.manageAgents'),
      section: 'agents',
      sub: [agent.id],
    }
  const chosen = models.find((m) => m.id === model)
  if (chosen)
    return {
      label: t('settings.entry.modelSettingsOf', { name: chosen.name }),
      short: t('settings.entry.manageModels'),
      section: 'models',
      sub: [chosen.id],
    }
  return {
    label: t('settings.entry.modelSettings'),
    short: t('settings.entry.manageModels'),
    section: 'models',
    sub: [],
  }
}
