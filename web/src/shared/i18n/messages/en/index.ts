import type { MessageKey } from '../zh-CN'
import { enAuth } from './auth'
import { enChat } from './chat'
import { enChatSession } from './chatSession'
import { enChatUi } from './chatUi'
import { enCommon } from './common'
import { enExperience } from './experience'
import { enLayout } from './layout'
import { enSettings } from './settings'
import { enSettingsAgents } from './settingsAgents'
import { enSettingsChannels } from './settingsChannels'
import { enSettingsModels } from './settingsModels'
import { enTools } from './tools'
import { enWorkspaces } from './workspaces'

export const en: Record<MessageKey, string> = {
  ...enCommon,
  ...enAuth,
  ...enLayout,
  ...enExperience,
  ...enSettings,
  ...enSettingsChannels,
  ...enSettingsModels,
  ...enSettingsAgents,
  ...enChat,
  ...enChatSession,
  ...enChatUi,
  ...enTools,
  ...enWorkspaces,
}
