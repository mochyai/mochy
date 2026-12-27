import type { MessageKey } from '../zh-CN'
import { enAuth } from './auth'
import { enCommon } from './common'
import { enExperience } from './experience'
import { enLayout } from './layout'
import { enSettings } from './settings'

export const en: Record<MessageKey, string> = {
  ...enCommon,
  ...enAuth,
  ...enLayout,
  ...enExperience,
  ...enSettings,
}
