import { t } from '@/shared/i18n'
import { collapseConversationTools } from './collapseConversationTools'
import { localizeRunFailure } from './localizeRunFailure'
import type { Message, ToolCallState } from '@/features/chat/types'
import type {
  BranchActivity,
  NativeMessageOrigin,
  NativeMessageRow,
  NativeTreeMapNode,
  SessionMessagesResponse,
} from '@/features/chat/wire'
import { mapSessionMessages } from '@/features/chat/mappers/sessionMappers'
import { persistedToolMessageId } from '@/features/chat/messageIdentity'
import { displaySources } from '@/features/chat/groupToolCallMessages'
import { joinedSpan, spanFields } from './contentTiming'
import { shouldShowTimeSeparator } from './conversationLabels'
import { conversationDisplayMessages } from './conversationDisplayMessages'
import { liveNodeId, type ConversationMapNode } from './conversationMapLayout'

const BUILTIN_AGENT_PREFIX = 'builtin:'

export interface ConversationTreeTarget {
  sessionId: string
  messages: Message[]
  anchor?: number
  /** Exact display-message boundary when hydrating lazily from a single branch. */
  endMessageId?: string
  endCount?: number
  /** True when messages must be hydrated lazily via GET /api/branches/{sessionId}/messages. */
  lazy?: boolean
  branch: boolean
}
export interface ConversationTree {
  nodes: ConversationMapNode[]
  targets: Record<string, ConversationTreeTarget>
}

/** The run a branch's map state follows: the one writing it, else its last. */
export const liveRun = (branch: BranchActivity) =>
  branch.running ? branch.active_run : branch.latest_run

/**
 * Add a stable, display-only tail for runs that have started before a message is
 * persisted. A branch with no persisted message of its own yet (a retry, until its
 * first reply is saved) grows from its path's end.
 */
export function addLiveRunPlaceholders(
  tree: ConversationTree,
  branches: BranchActivity[],
  conversationId: string
): ConversationTree {
  const nodes = [...tree.nodes]
  const targets = { ...tree.targets }
  for (const branch of branches) {
    const run = liveRun(branch)
    if (!run) continue
    const live = { sessionId: branch.session_id, runId: run.run_id, status: run.status }
    const persistedId =
      run.status !== 'running' && run.final_message_id > 0
        ? Object.entries(tree.targets).find(
            ([, target]) =>
              target.sessionId === branch.session_id && target.anchor === run.final_message_id
          )?.[0]
        : undefined
    const persisted = persistedId ? nodes.findIndex((node) => node.id === persistedId) : -1
    const persistedNode = persisted >= 0 ? nodes[persisted] : undefined
    if (persistedNode) {
      nodes[persisted] = { ...persistedNode, live }
      continue
    }
    const tail =
      Object.entries(tree.targets)
        .filter(([, target]) => target.sessionId === branch.session_id && !target.branch)
        .sort(([, a], [, b]) => (b.anchor ?? -1) - (a.anchor ?? -1))[0] ??
      (branch.path_end
        ? Object.entries(tree.targets).find(([, target]) => target.anchor === branch.path_end)
        : undefined)
    if (!tail) continue
    const [tailId, tailTarget] = tail
    const id = liveNodeId(live)
    const timestamp = nodes.find((node) => node.id === tailId)?.message.timestamp ?? 0
    nodes.push({
      id,
      parentId: tailId,
      summary: run.status === 'running' ? t('chat.map.generating') : t('chat.map.noNewReply'),
      message: {
        id,
        conversationId,
        sessionId: branch.session_id,
        role: 'assistant',
        content: '',
        timestamp,
        status: run.status === 'running' ? 'streaming' : run.status === 'failed' ? 'error' : 'sent',
      },
      orderTimestamp: timestamp + 1,
      live,
    })
    // The branch's tail: opening it enters the run; a retry or fork continues the
    // persisted prefix without writing the placeholder.
    targets[id] = {
      sessionId: branch.session_id,
      get messages() {
        return tailTarget.messages
      },
      anchor: tailTarget.anchor,
      ...(tailTarget.endMessageId ? { endMessageId: tailTarget.endMessageId } : {}),
      ...(tailTarget.endCount !== undefined ? { endCount: tailTarget.endCount } : {}),
      ...(tailTarget.lazy ? { lazy: true } : {}),
      branch: false,
    }
  }
  return { nodes, targets }
}

/** Read a complete, flat snapshot once. Role-specific switcher options are not
 * a tree index: a user continuation and an assistant continuation can be siblings.
 */
export async function loadConversationTree(
  conversationId: string,
  sessionId: string,
  fetchTree: (id: string) => Promise<SessionMessagesResponse>,
  options: { mergeTools: boolean }
): Promise<ConversationTree> {
  return buildConversationTree(
    conversationId,
    sessionId,
    (await fetchTree(conversationId)).messages,
    options
  )
}

export function buildConversationTree(
  conversationId: string,
  sessionId: string,
  rows: NativeMessageRow[],
  options: { mergeTools: boolean }
): ConversationTree {
  const persisted = rows.filter((row) => row.no > 0)
  const rawById = new Map(persisted.map((row) => [row.no, row]))
  const parents = new Set(persisted.map((row) => row.parent_no))
  const pathTo = (no: number) => {
    const path: NativeMessageRow[] = []
    let row = rawById.get(no)
    while (row) {
      path.push(row)
      row = row.parent_no > 0 ? rawById.get(row.parent_no) : undefined
    }
    return path.reverse()
  }
  const leaves = persisted.filter((row) => !parents.has(row.no))
  // Prefer the current path for shared targets; rendering identities are stable.
  leaves.sort(
    (a, b) => Number(b.branch_id === sessionId) - Number(a.branch_id === sessionId) || a.no - b.no
  )
  const nodes = new Map<string, ConversationMapNode>()
  const targets: ConversationTree['targets'] = {}
  const anchors = new Map<string, number>()
  for (const leaf of leaves) {
    const raw = pathTo(leaf.no)
    const messages = mapSessionMessages(raw, conversationId)
    const visible = conversationDisplayMessages(messages, options.mergeTools)
    const messageIndices = new Map(messages.map((message, i) => [message.id, i]))
    const rawIndices = new Map(raw.map((row, i) => [row.no, i]))
    const toolIndices = new Map(
      raw.flatMap((row, i) =>
        (row.node.parts ?? []).flatMap((part) =>
          part.t === 'tool_call' && part.call ? [[part.call, i] as const] : []
        )
      )
    )
    // Resolve tool-result tails once instead of rescanning/searching the path per node.
    const resultEnds = raw.map((_, i) => i)
    for (let i = raw.length - 2; i >= 0; i--) {
      if (raw[i + 1]?.node.role === 'tool') resultEnds[i] = resultEnds[i + 1] ?? i
    }
    visible.forEach((message, i) => {
      if (nodes.has(message.id)) return
      const next = visible[i + 1]
      const end = next ? (messageIndices.get(next.id) ?? messages.length) : messages.length
      const last = messages[end - 1]
      const rawIndex =
        last?.dbId !== undefined
          ? rawIndices.get(last.dbId)
          : toolIndices.get(last?.tool_calls?.[0]?.id ?? '')
      const rawEnd = resultEnds[rawIndex ?? -1] ?? -1
      const anchor = raw[rawEnd]?.no
      nodes.set(message.id, {
        id: message.id,
        parentId: visible[i - 1]?.id ?? null,
        summary:
          message.content ||
          (message.errorText ? localizeRunFailure(message.errorText) : '') ||
          message.tool_calls?.map((tool) => tool.name).join(' · ') ||
          t('chat.messageFallback'),
        message,
      })
      if (anchor !== undefined) anchors.set(message.id, anchor)
      targets[message.id] = {
        sessionId: leaf.branch_id || sessionId,
        // Reconstruct only the selected history. Eager prefixes retain O(n²)
        // message references for a long conversation even before any click.
        get messages() {
          return anchor === undefined
            ? []
            : mapSessionMessages(pathTo(anchor), conversationId).slice(0, end)
        },
        anchor,
        branch: rawEnd < raw.length - 1 || end < messages.length,
      }
    })
  }
  return {
    nodes: collapseConversationTools(
      [...nodes.values()].sort((a, b) => (anchors.get(a.id) ?? 0) - (anchors.get(b.id) ?? 0))
    ),
    targets,
  }
}

const normalizeMapOrigin = (origin: NativeMessageOrigin | undefined) => {
  const rawAgent = origin?.agent || origin?.agent_id
  const agent = rawAgent && !rawAgent.startsWith(BUILTIN_AGENT_PREFIX) ? rawAgent : undefined
  const agentName = agent ? origin?.agent_name || undefined : undefined
  const mode: Message['mode'] =
    origin?.mode === 'agent' ? 'agent' : origin?.mode === 'chat' ? 'chat' : undefined
  const speakerModel = origin?.model || undefined
  const model = origin?.upstream || origin?.model || undefined
  return {
    agent,
    agentName,
    mode,
    speakerModel,
    model,
    replyRun: origin?.run || undefined,
  }
}

interface CompactMapMeta {
  hasText: boolean
  hasImages: boolean
  hasToolImages: boolean
}

function mapCompactNodesToMessages(
  raw: NativeTreeMapNode[],
  conversationId: string
): {
  messages: Message[]
  meta: Map<string, CompactMapMeta>
  rawIndexByMessageId: Map<string, number>
} {
  const messages: Message[] = []
  const meta = new Map<string, CompactMapMeta>()
  const rawIndexByMessageId = new Map<string, number>()

  for (let rawIndex = 0; rawIndex < raw.length; rawIndex++) {
    const node = raw[rawIndex]
    if (!node) continue
    const uid = node.uid || undefined
    const origin = normalizeMapOrigin(node.origin)
    const parentDbId = node.parent_no || undefined
    const branch: Message['branch'] = node.has_siblings
      ? { current: 1, total: 2, options: [] }
      : undefined
    const ts = node.created_at
      ? new Date(node.created_at).getTime()
      : Date.now() - (1000 - messages.length)
    const content = node.preview ?? ''
    const hasText = node.has_text ?? !!content.trim()
    const hasImages = !!node.has_images

    if (node.role === 'assistant') {
      const tools = node.tools ?? []
      const bodyId =
        uid ||
        (node.no ? `${conversationId}-${node.no}` : `${conversationId}-index-${messages.length}`)
      const body: Message = {
        id: bodyId,
        sourceMessageId: uid,
        dbId: node.no,
        parentDbId,
        sessionId: node.branch_id,
        conversationId,
        role: 'assistant',
        content,
        timestamp: ts,
        ...spanFields(node.timing?.body),
        speakerModel: origin.speakerModel,
        replyRun: origin.replyRun,
        status: 'sent',
        model: origin.model,
        agent: origin.agent,
        mode: origin.mode,
        agent_name: origin.agentName,
        branch,
        startsBranch: node.starts_branch,
        continuesRun: node.continues_run || undefined,
        incomplete: node.incomplete || undefined,
        superseded: node.superseded || undefined,
      }

      const firstTool = tools[0]
      if (firstTool) {
        const firstCall = node.timing?.tools?.[firstTool.id]
        const separateThought =
          !!node.has_reasoning &&
          !!firstCall?.start &&
          shouldShowTimeSeparator(body, {
            timestamp: firstCall.start,
            previousContentAt: firstCall.previous,
          })
        const hasBody = hasText || hasImages || separateThought
        if (hasBody) {
          messages.push(body)
          meta.set(body.id, { hasText, hasImages, hasToolImages: false })
          rawIndexByMessageId.set(body.id, rawIndex)
        }

        for (let i = 0; i < tools.length; i++) {
          const tc = tools[i]
          if (!tc) continue
          const shouldCarryReasoning = i === 0 && !hasBody && !!node.has_reasoning
          const call: ToolCallState = {
            id: tc.id,
            name: tc.name,
            args: '',
            status: tc.status === 'error' ? 'error' : 'done',
            notExecuted: node.superseded || undefined,
          }
          const toolMsgId = persistedToolMessageId(conversationId, uid, node.no, tc.id)
          messages.push({
            id: toolMsgId,
            sourceMessageId: uid,
            dbId: i === 0 ? node.no : undefined,
            parentDbId: i === 0 ? parentDbId : undefined,
            sessionId: node.branch_id,
            conversationId,
            role: 'assistant',
            content: '',
            timestamp: ts,
            ...spanFields(
              shouldCarryReasoning
                ? joinedSpan(node.timing?.body, node.timing?.tools?.[tc.id])
                : node.timing?.tools?.[tc.id]
            ),
            replyRun: origin.replyRun,
            speakerModel: origin.speakerModel,
            status: 'sent',
            model: origin.model,
            agent: origin.agent,
            mode: origin.mode,
            agent_name: origin.agentName,
            branch: i === 0 ? branch : undefined,
            startsBranch: i === 0 && !!node.starts_branch,
            incomplete: node.incomplete || undefined,
            superseded: node.superseded || undefined,
            tool_calls: [call],
          })
          meta.set(toolMsgId, {
            hasText: false,
            hasImages: false,
            hasToolImages: !!tc.has_images,
          })
          rawIndexByMessageId.set(toolMsgId, rawIndex)
        }
        continue
      }

      messages.push(body)
      meta.set(body.id, { hasText, hasImages, hasToolImages: false })
      rawIndexByMessageId.set(body.id, rawIndex)
      continue
    }

    const role: Message['role'] = node.role === 'system' ? 'system' : 'user'
    const id =
      uid ||
      (node.no ? `${conversationId}-${node.no}` : `${conversationId}-index-${messages.length}`)
    const mapped: Message = {
      id,
      sourceMessageId: uid,
      dbId: node.no,
      parentDbId,
      sessionId: node.branch_id,
      conversationId,
      role,
      content,
      ...(role === 'user' ? { inputText: content } : {}),
      timestamp: ts,
      ...spanFields(node.timing?.body),
      replyRun: origin.replyRun,
      status: 'sent',
      model: origin.model,
      agent: origin.agent,
      mode: origin.mode,
      agent_name: origin.agentName,
      branch,
      startsBranch: node.starts_branch,
      continuesRun: node.continues_run || undefined,
      incomplete: node.incomplete || undefined,
      superseded: node.superseded || undefined,
      ...(node.notice ? { hidden: true, notice: true } : {}),
    }
    messages.push(mapped)
    meta.set(id, { hasText, hasImages, hasToolImages: false })
    rawIndexByMessageId.set(id, rawIndex)
  }

  return { messages, meta, rawIndexByMessageId }
}

/** Build the interactive conversation map from compact /api/trees/{id}/map?view=nodes
 * data without loading full message bodies, tool args/results, or signed images.
 * Targets carry exact lazy-hydration boundaries for on-demand single-branch loading.
 */
export function buildConversationTreeFromMap(
  conversationId: string,
  sessionId: string,
  mapNodes: NativeTreeMapNode[],
  options: { mergeTools: boolean }
): ConversationTree {
  const persisted = mapNodes.filter((node) => node.no > 0)
  const rawById = new Map(persisted.map((node) => [node.no, node]))
  const parents = new Set(persisted.map((node) => node.parent_no))
  const pathTo = (no: number) => {
    const path: NativeTreeMapNode[] = []
    let current = rawById.get(no)
    while (current) {
      path.push(current)
      current = current.parent_no > 0 ? rawById.get(current.parent_no) : undefined
    }
    return path.reverse()
  }
  const leaves = persisted.filter((node) => !parents.has(node.no))
  leaves.sort(
    (a, b) => Number(b.branch_id === sessionId) - Number(a.branch_id === sessionId) || a.no - b.no
  )

  const nodes = new Map<string, ConversationMapNode>()
  const targets: ConversationTree['targets'] = {}
  const anchors = new Map<string, number>()

  for (const leaf of leaves) {
    const raw = pathTo(leaf.no)
    const { messages, meta, rawIndexByMessageId } = mapCompactNodesToMessages(raw, conversationId)
    const visible = conversationDisplayMessages(messages, options.mergeTools)
    const messageIndices = new Map(messages.map((message, i) => [message.id, i]))

    visible.forEach((message, i) => {
      if (nodes.has(message.id)) return
      const next = visible[i + 1]
      const end = next ? (messageIndices.get(next.id) ?? messages.length) : messages.length
      const last = messages[end - 1]
      const rawEnd = last ? (rawIndexByMessageId.get(last.id) ?? -1) : -1
      const rawNode = raw[rawEnd]
      const anchor = rawNode ? (rawNode.anchor_no ?? rawNode.no) : undefined

      const sources = displaySources(message).members
      let hasText = false
      let hasImages = false
      let hasToolImages = false
      for (const member of sources) {
        const m = meta.get(member.id)
        if (!m) continue
        if (m.hasText) hasText = true
        if (m.hasImages) hasImages = true
        if (m.hasToolImages) hasToolImages = true
      }

      nodes.set(message.id, {
        id: message.id,
        parentId: visible[i - 1]?.id ?? null,
        summary:
          message.content ||
          (message.errorText ? localizeRunFailure(message.errorText) : '') ||
          message.tool_calls?.map((tool) => tool.name).join(' · ') ||
          t('chat.messageFallback'),
        hasText,
        hasImages,
        hasToolImages,
        message,
      })
      if (anchor !== undefined) anchors.set(message.id, anchor)
      targets[message.id] = {
        sessionId: leaf.branch_id || sessionId,
        messages: [],
        anchor,
        endMessageId: last?.id,
        endCount: end,
        lazy: true,
        branch: rawEnd < raw.length - 1 || end < messages.length,
      }
    })
  }

  return {
    nodes: collapseConversationTools(
      [...nodes.values()].sort((a, b) => (anchors.get(a.id) ?? 0) - (anchors.get(b.id) ?? 0))
    ),
    targets,
  }
}
