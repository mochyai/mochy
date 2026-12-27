import { zhAuth } from './auth'
import { zhCommon } from './common'
import { zhExperience } from './experience'
import { zhLayout } from './layout'
import { zhSettings } from './settings'

type Disjoint<A, B> = keyof A & keyof B extends never
  ? unknown
  : ['Duplicate translation key:', keyof A & keyof B]

type Base1 = typeof zhCommon & typeof zhAuth
type Base2 = Base1 & typeof zhLayout
type Base3 = Base2 & typeof zhExperience

const _checkAuthCommon: Disjoint<typeof zhCommon, typeof zhAuth> = {}
const _checkLayout: Disjoint<Base1, typeof zhLayout> = {}
const _checkExperience: Disjoint<Base2, typeof zhExperience> = {}
const _checkSettings: Disjoint<Base3, typeof zhSettings> = {}
void _checkAuthCommon
void _checkLayout
void _checkExperience
void _checkSettings

export const zhCN = {
  ...zhCommon,
  ...zhAuth,
  ...zhLayout,
  ...zhExperience,
  ...zhSettings,
} as const

export type ZhMessages = typeof zhCN
export type MessageKey = keyof ZhMessages
