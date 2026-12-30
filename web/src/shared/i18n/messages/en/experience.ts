import type { ExactLocaleShape } from '../../types'
import { zhExperience } from '../zh-CN/experience'

const raw = {
  'lab.replay.missingAskUserCard': 'Question card not found during replay: {id}',
  'lab.replay.unanswerableAskUserCard': 'Question card is not answerable during replay: {id}',
} as const

export const enExperience: ExactLocaleShape<typeof zhExperience, typeof raw> = raw
