import { zhAuth } from './auth'
import { zhChat } from './chat'
import { zhChatSession } from './chatSession'
import { zhChatUi } from './chatUi'
import { zhCommon } from './common'
import { zhExperience } from './experience'
import { zhLayout } from './layout'
import { zhSettings } from './settings'
import { zhSettingsAgents } from './settingsAgents'
import { zhSettingsChannels } from './settingsChannels'
import { zhSettingsModels } from './settingsModels'
import { zhTools } from './tools'
import { zhWorkspaces } from './workspaces'

type AssertDisjoint<
  T extends readonly Record<string, string>[],
  Seen extends string = never,
> = T extends readonly [
  infer Head extends Record<string, string>,
  ...infer Tail extends readonly Record<string, string>[],
]
  ? keyof Head & Seen extends never
    ? AssertDisjoint<Tail, Seen | (keyof Head & string)>
    : ['Duplicate translation key:', keyof Head & Seen]
  : true

const _assertUniqueKeys: AssertDisjoint<
  [
    typeof zhCommon,
    typeof zhAuth,
    typeof zhLayout,
    typeof zhExperience,
    typeof zhSettings,
    typeof zhSettingsChannels,
    typeof zhSettingsModels,
    typeof zhSettingsAgents,
    typeof zhChat,
    typeof zhChatSession,
    typeof zhChatUi,
    typeof zhTools,
    typeof zhWorkspaces,
  ]
> = true
void _assertUniqueKeys

export const zhCN = {
  ...zhCommon,
  ...zhAuth,
  ...zhLayout,
  ...zhExperience,
  ...zhSettings,
  ...zhSettingsChannels,
  ...zhSettingsModels,
  ...zhSettingsAgents,
  ...zhChat,
  ...zhChatSession,
  ...zhChatUi,
  ...zhTools,
  ...zhWorkspaces,
} as const

export type ZhMessages = typeof zhCN
export type MessageKey = keyof ZhMessages
