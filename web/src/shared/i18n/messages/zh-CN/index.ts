import { zhAuth } from './auth'
import { zhChat } from './chat'
import { zhChatSession } from './chatSession'
import { zhChatUi } from './chatUi'
import { zhCommon } from './common'
import { zhExperience } from './experience'
import { zhLayout } from './layout'
import { zhSettings } from './settings'
import { zhTools } from './tools'

type Disjoint<A, B> = keyof A & keyof B extends never
  ? unknown
  : ['Duplicate translation key:', keyof A & keyof B]

type Base1 = typeof zhCommon & typeof zhAuth
type Base2 = Base1 & typeof zhLayout
type Base3 = Base2 & typeof zhExperience
type Base4 = Base3 & typeof zhSettings
type Base5 = Base4 & typeof zhChat
type Base6 = Base5 & typeof zhChatSession
type Base7 = Base6 & typeof zhChatUi

const _checkAuthCommon: Disjoint<typeof zhCommon, typeof zhAuth> = {}
const _checkLayout: Disjoint<Base1, typeof zhLayout> = {}
const _checkExperience: Disjoint<Base2, typeof zhExperience> = {}
const _checkSettings: Disjoint<Base3, typeof zhSettings> = {}
const _checkChat: Disjoint<Base4, typeof zhChat> = {}
const _checkChatSession: Disjoint<Base5, typeof zhChatSession> = {}
const _checkChatUi: Disjoint<Base6, typeof zhChatUi> = {}
const _checkTools: Disjoint<Base7, typeof zhTools> = {}
void _checkAuthCommon
void _checkLayout
void _checkExperience
void _checkSettings
void _checkChat
void _checkChatSession
void _checkChatUi
void _checkTools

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
