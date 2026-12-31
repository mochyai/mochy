import { parseToolCallPayload } from '@/components/chat/toolCall/toolCallFormat'
import { getToolCallFailure } from '@/components/chat/toolCall/toolCallFriendly'
import {
  toolCallIndicatorStatus,
  toolUnexecutedLabel,
} from '@/features/chat/utils/toolCallDisplayStatus'
import type { ToolCallState } from '@/features/chat/types'
import { t } from '@/shared/i18n'

export interface ToolSourceStatus {
  kind: 'running' | 'waiting' | 'error' | 'aborted' | 'not-executed' | 'done'
  label: string
  lampClass: string
  textClass: string
}

/** Resolves a call's status lamp and explicit text label across all lifecycle states. */
export function resolveToolSourceStatus(tc: ToolCallState, runActive?: boolean): ToolSourceStatus {
  const unexecuted = toolUnexecutedLabel(tc)
  if (unexecuted) {
    return {
      kind: 'not-executed',
      label: unexecuted,
      lampClass: 'ms-lamp-off',
      textClass: 'text-ink-3',
    }
  }
  const failure = getToolCallFailure(tc, parseToolCallPayload(tc, 'result'))
  const indicator = toolCallIndicatorStatus(tc, failure)
  if (indicator === 'error') {
    return {
      kind: 'error',
      label: t('tools.header.error'),
      lampClass: 'ms-lamp-err',
      textClass: 'text-danger-ink',
    }
  }
  if (runActive === false && tc.result === undefined) {
    return {
      kind: 'aborted',
      label: t('tools.header.aborted'),
      lampClass: 'ms-lamp-off',
      textClass: 'text-ink-3',
    }
  }
  if (indicator === 'waiting') {
    return {
      kind: 'waiting',
      label: t('tools.header.waiting'),
      lampClass: 'ms-lamp-waiting',
      textClass: 'text-accent-ink',
    }
  }
  if (indicator === 'running') {
    return {
      kind: 'running',
      label: t('tools.header.running'),
      lampClass: 'ms-lamp-run',
      textClass: 'text-run-ink',
    }
  }
  return {
    kind: 'done',
    label: t('tools.header.done'),
    lampClass: 'ms-lamp-ok',
    textClass: 'text-ink-2',
  }
}
