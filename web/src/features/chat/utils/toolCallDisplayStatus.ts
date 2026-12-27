import { t } from '@/shared/i18n'
import type { ToolCallState } from '@/features/chat/types'

export function toolCallDisplayStatus(tool: ToolCallState): ToolCallState['status'] {
  return tool.awaitingResult && tool.status !== 'error' ? 'running' : tool.status
}

/** What a call's status indicators show: `waiting` while it is held on the user. */
export type ToolCallIndicatorStatus = ToolCallState['status'] | 'waiting'

// Indicators only: a call held on an open question is not working, whoever asked.
// Behaviour (cursors, output reveal) keeps reading toolCallDisplayStatus.
// Passing `failure` promotes business `{error}` results to `'error'` while preserving
// active `'waiting'` and `'running'` states.
export function toolCallIndicatorStatus(
  tool: ToolCallState,
  failure?: string
): ToolCallIndicatorStatus {
  if (tool.meta?.askUser?.status === 'pending') return 'waiting'
  const status = toolCallDisplayStatus(tool)
  if (status === 'running') return status
  return failure || status === 'error' ? 'error' : status
}

function hasUnfinishedArgs(tool: ToolCallState): boolean {
  if (tool.args === undefined) return true
  if (typeof tool.args !== 'string') return false
  try {
    JSON.parse(tool.args)
    return false
  } catch {
    return true
  }
}

/** Label for a call whose model round was discarded before execution, or '' if executed. */
export function toolUnexecutedLabel(tool: ToolCallState): string {
  if (!tool.notExecuted) return ''
  return hasUnfinishedArgs(tool) ? t('tools.unexecutedIncompleteArgs') : t('tools.unexecuted')
}
