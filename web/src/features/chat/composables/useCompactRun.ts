import { selectionModel, selectionPresetId } from '@/features/chat/composables/chatRunHelpers'
import type { Message } from '@/features/chat/types'
import { t } from '@/shared/i18n'
import type { NativeAgentSelection } from '@/shared/types'
import type { TurnInput } from '@/features/chat/wire'

export type CompactResult = { ok: boolean; error?: string }
export type CompactRunner = (
  conversationId: string,
  selection?: NativeAgentSelection
) => Promise<CompactResult>

interface CompactTargetView {
  messages: Message[]
}

/**
 * Creates the manual context compaction runner over a branch's stream driver.
 * Reuses branch fencing, StepCompact, SSE step/activity events, and surfaces
 * pre-start rejections (nothing_to_compact / RUN_ACTIVE) without pushing fake bubbles.
 */
export function createCompactRunner<V extends CompactTargetView>(deps: {
  resolveView: (conversationId: string) => V | undefined
  messagesOf: (conversationId: string) => Message[] | undefined
  cancelResume: (conversationId: string) => void
  heldFields: (view: V) => Partial<TurnInput>
  branchFields: (conversationId: string) => { tree?: string; session?: string }
  newRunId: () => string
  runStream: (opts: {
    target: { view: V } | { entry: string }
    runInput: TurnInput
    model?: string
    agent?: string
    onRejected: (message: string) => void
  }) => Promise<void>
}): CompactRunner {
  return async (conversationId, selection) => {
    const view = deps.resolveView(conversationId)
    const msgList = view ? view.messages : deps.messagesOf(conversationId)
    if (!msgList) return { ok: false, error: t('chat.error.cannotCompact') }
    if (!view) deps.cancelResume(conversationId)
    const branch = deps.branchFields(conversationId)
    let rejectedError = ''
    await deps.runStream({
      target: view ? { view } : { entry: conversationId },
      runInput: {
        ...(view ? deps.heldFields(view) : { threadId: branch.tree, sessionId: branch.session }),
        runId: deps.newRunId(),
        compact: true,
        messages: [],
        ...(selection ? { agent: selection } : {}),
      },
      model: selectionModel(selection),
      agent: selectionPresetId(selection),
      onRejected: (message) => {
        rejectedError = message
      },
    })
    return rejectedError ? { ok: false, error: rejectedError } : { ok: true }
  }
}
