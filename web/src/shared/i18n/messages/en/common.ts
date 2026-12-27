import type { ExactLocaleShape } from '../../types'
import { zhCommon } from '../zh-CN/common'

const raw = {
  'common.back': 'Back',
  'common.backTo': 'Back to {target}',
  'common.loading': 'Loading…',
  'common.actionFailedRetry': 'Action failed. Please try again.',
  'common.networkErrorRetry': '{action}: Network error, please try again',
  'common.errorWithReason': '{action}: {reason}',
  'theme.light': 'Light',
  'theme.dark': 'Dark',
  'theme.system': 'System',
  'accent.violet': 'Violet',
  'accent.indigo': 'Indigo',
  'accent.steel': 'Steel',
  'accent.pine': 'Pine',
  'accent.champagne': 'Champagne',
  'accent.rose': 'Rose',
  'accent.berry': 'Berry',
  'accent.iris': 'Iris',
  'accent.graphite': 'Graphite',
  'common.vendor.doubao': 'Doubao',
  'common.imageBackground.opaque': 'Opaque',
  'common.imageBackground.transparent': 'Transparent',
  'common.imageCount': '{count} images',
  'common.commaSep': ', ',
  'common.listSep': ', ',
  'common.colonSep': ': ',
} as const

export const enCommon: ExactLocaleShape<typeof zhCommon, typeof raw> = raw
