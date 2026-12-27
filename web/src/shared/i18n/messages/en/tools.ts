import type { ExactLocaleShape } from '../../types'
import { zhTools } from '../zh-CN/tools'

const raw = {
  'tools.unexecuted': 'Not executed',
  'tools.unexecutedIncompleteArgs': 'Not executed · Incomplete arguments',
  'tools.mount.header': 'Use Computer',
  'tools.mount.question': 'Allow this conversation to use your computer "{machine}"?',
  'tools.mount.allow': 'Allow',
  'tools.mount.deny': 'Deny',
  'tools.mount.allowDesc':
    'The agent can run commands and read or write files on this computer as you until you unmount it in the panel',
  'tools.mount.allowDescKeepCurrent':
    'The agent can run commands and read or write files on this computer as you until you unmount it in the panel; mounted "{current}" will also remain available',
  'tools.mount.denyDesc': 'The agent will keep working in the current environment',
  'tools.mount.denyDescKeepCurrent': 'This conversation will continue using "{current}"',
  'tools.mount.detail': 'If allowed: {allow}. If denied: {deny}.',
} as const

export const enTools: ExactLocaleShape<typeof zhTools, typeof raw> = raw
