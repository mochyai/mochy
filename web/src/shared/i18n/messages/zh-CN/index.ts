import { zhAuth } from './auth'
import { zhChat } from './chat'
import { zhChatSession } from './chatSession'
import { zhChatUi } from './chatUi'
import { zhCommon } from './common'
import { zhFileSpace } from './fileSpace'
import { zhLayout } from './layout'
import { zhSettings } from './settings'
import { zhSettingsAgents } from './settingsAgents'
import { zhSettingsChannels } from './settingsChannels'
import { zhSettingsModels } from './settingsModels'
import { zhSettingsRouting } from './settingsRouting'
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
    typeof zhSettings,
    typeof zhSettingsRouting,
    typeof zhSettingsChannels,
    typeof zhSettingsModels,
    typeof zhSettingsAgents,
    typeof zhChat,
    typeof zhChatSession,
    typeof zhChatUi,
    typeof zhTools,
    typeof zhWorkspaces,
    typeof zhFileSpace,
  ]
> = true
void _assertUniqueKeys

export const zhCN = {
  ...zhCommon,
  ...zhAuth,
  ...zhLayout,
  ...zhSettings,
  ...zhSettingsRouting,
  ...zhSettingsChannels,
  ...zhSettingsModels,
  ...zhSettingsAgents,
  ...zhChat,
  ...zhChatSession,
  ...zhChatUi,
  ...zhTools,
  ...zhWorkspaces,
  ...zhFileSpace,
} as const

export type ZhMessages = typeof zhCN
export type MessageKey = keyof ZhMessages
