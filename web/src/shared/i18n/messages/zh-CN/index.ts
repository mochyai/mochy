import { zhAuth } from './auth'
import { zhChat } from './chat'
import { zhChatSession } from './chatSession'
import { zhChatUi } from './chatUi'
import { zhCommon } from './common'
import { zhExperience } from './experience'
import { zhLayout } from './layout'
import { zhSettings } from './settings'
import { zhTools } from './tools'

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
    typeof zhChat,
    typeof zhChatSession,
    typeof zhChatUi,
    typeof zhTools,
  ]
> = true
void _assertUniqueKeys

export const zhCN = {
  ...zhCommon,
  ...zhAuth,
  ...zhLayout,
  ...zhExperience,
  ...zhSettings,
  ...zhChat,
  ...zhChatSession,
  ...zhChatUi,
  ...zhTools,
} as const

export type ZhMessages = typeof zhCN
export type MessageKey = keyof ZhMessages
