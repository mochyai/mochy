import type { ContextStart, InboxEntry } from '@/features/chat/wire'
import type { Message, ToolCallState } from '@/features/chat/types'
import type { ParsedContextState, ParsedEnvironmentFocus } from './agUiCustomGuards'
import type { ImageParams } from '@/shared/models/imageCapabilities'
import type { AguiEvent, AguiEventOf } from '@/shared/types'

// What the AG-UI stream handler is given and what it hands back, apart from how it
// turns events into messages (agUiStreamHandler.ts).
export interface StreamHandlerConfig {
  /** The entry the run writes. A held send's run (a draft's, or a view's over an entry)
   * moves to its branch when the server names it (the same message objects carry over),
   * before any event of the run arrives. */
  getConversationId: () => string
  /** The reactive messages map (messages.value) */
  messagesMap: { value: Record<string, Message[]> }
  model?: string
  agent?: string
  mode?: Message['mode']
  agentName?: string
  /** Pre-existing assistant message ID (skip auto-placeholder) */
  initialAssistantMsgId?: string
  /** Extra logic on RUN_STARTED (the run is admitted) */
  onRunStarted?: (event: AguiEventOf<'RUN_STARTED'>) => void
  /** Called when run ends (RUN_FINISHED / RUN_ERROR / stream done) */
  onRunComplete: () => void
  /** The run reported a (non-cancel) error on `message`; fires before onRunComplete. */
  onRunError?: (message: Message) => void
  /** A queued inbox item joined the run; `message` is its bubble when it renders as one. */
  onInboxDelivered?: (entry: InboxEntry, message?: Message) => void
  /** Queued items handed back undelivered (the run was stopped). */
  onInboxWithdrawn?: (entries: InboxEntry[]) => void
  /** The conversation's mounted machine changed during the run ('' = unmounted). */
  onMachineMount?: (machineId: string) => void
  /** The AI switched focus to a machine or cloud workspace/sandbox during the run. */
  onEnvironmentFocus?: (focus: ParsedEnvironmentFocus) => void
  /** The active epoch/delta instructions hash and memory presence updated during the run. */
  onContextState?: (state: ParsedContextState) => void
  /** The run entered (true) or left a non-generating step, e.g. context compaction. */
  onStep?: (stepName: string, active: boolean) => void
  /** Compaction started with its anticipated boundary message. */
  onCompactionStarted?: (target: ContextStart) => void
  /** Compaction committed its new boundary and optional summary. */
  onCompactionCompleted?: (start: ContextStart) => void
}

export interface StreamHandlerState {
  runClosed: boolean
  assistantMsgId: string
  streamModel: string | undefined
  streamAgent: string | undefined
  streamMode: Message['mode']
  streamAgentName: string | undefined
  streamImageParams: ImageParams | undefined
}

export interface StreamHandler {
  /** One AG-UI 1.0 event; a stream's reader (mochyProfile) gives either profile in that form. */
  handleEvent: (event: AguiEvent) => void
  handleDone: () => void
  setStreamConnected: (connected: boolean) => void
  findMsg: () => Message | undefined
  findTC: (id: string) => { msg: Message; tc: ToolCallState } | undefined
  closeAllStreaming: () => void
  /** Close after a user stop: as RUN_FINISHED, dropping a reply that produced nothing. */
  closeStopped: () => void
  /**
   * The run ended without an event saying so (its history was read instead): a
   * retrying line becomes what the run came to, finished or not.
   */
  settleTrouble: (finished: boolean) => void
  /** Readonly externally — use resetForNewStream / forceClose to mutate. */
  readonly state: Readonly<StreamHandlerState>
  /** Reset handler for a reconnection replay: clears runClosed, sets new assistantMsgId. */
  resetForNewStream: (assistantMsgId: string) => void
  /** Mark the run as closed without triggering onRunComplete (for external error handling). */
  forceClose: () => void
}
