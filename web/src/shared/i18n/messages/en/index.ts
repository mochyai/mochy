import type { MessageKey } from '../zh-CN'
import { enAuth } from './auth'
import { enChat } from './chat'
import { enChatSession } from './chatSession'
import { enChatUi } from './chatUi'
import { enCommon } from './common'
import { enExperience } from './experience'
import { enLayout } from './layout'
import { enSettings } from './settings'
import { enTools } from './tools'

export const en: Record<MessageKey, string> = {
  ...enCommon,
  ...enAuth,
  ...enLayout,
  ...enExperience,
  ...enSettings,
  ...enChat,
  ...enChatSession,
  ...enChatUi,
  ...enTools,
}
