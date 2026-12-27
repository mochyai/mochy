import { t } from '@/shared/i18n'
import type { Message } from '../types'

export type LiveRunStatus = 'running' | 'succeeded' | 'failed' | 'cancelled' | 'interrupted'
export interface LiveRun {
  sessionId: string
  runId: string
  status: LiveRunStatus
}
export const liveStatusLabel: Record<LiveRunStatus, string> = {
  get running() {
    return t('chat.map.status.running')
  },
  get succeeded() {
    return t('chat.map.status.succeeded')
  },
  get failed() {
    return t('chat.map.status.failed')
  },
  get cancelled() {
    return t('chat.map.status.cancelled')
  },
  get interrupted() {
    return t('chat.map.status.interrupted')
  },
}
/** A run's stable display-only node, until its reply is persisted. */
export const liveNodeId = (run: Pick<LiveRun, 'sessionId' | 'runId'>) =>
  `live:${run.sessionId}:${run.runId}`
export const isLivePlaceholder = (id: string) => id.startsWith('live:')

export interface ConversationMapNode {
  id: string
  parentId: string | null
  summary: string
  sourceIds?: string[]
  parentSourceId?: string | null
  stack?: ConversationMapNode[]
  orderTimestamp?: number
  branchName?: string
  /** Compact server-projected predicates when loaded via /map?view=nodes. */
  hasText?: boolean
  hasImages?: boolean
  hasToolImages?: boolean
  message: Message
  live?: LiveRun
  work?: {
    nodes: ConversationMapNode[]
    entryId: string | null
    finalId: string
    messageCount: number
    toolCount: number
    branchCount: number
    status: 'running' | 'error' | 'done'
  }
}

export interface MapPosition {
  x: number
  y: number
}

export function conversationPath(nodes: ConversationMapNode[], endId: string): string[] {
  const lookup = new Map(nodes.map((node) => [node.id, node]))
  const seen = new Set<string>()
  const result: string[] = []
  let node = lookup.get(endId)
  while (node && !seen.has(node.id)) {
    seen.add(node.id)
    result.push(node.id)
    node = node.parentId ? lookup.get(node.parentId) : undefined
  }
  return result.reverse()
}

/** Keep sibling subtrees in creation order, with disjoint, stable leaf lanes.
 * Straighten the active ancestors inside their own subtree bounds; never move
 * a sibling across the active path just to balance the map.
 */
export function layoutConversationMap(nodes: ConversationMapNode[], activeId: string) {
  const path = conversationPath(nodes, activeId)
  const children = new Map<string | null, ConversationMapNode[]>()
  for (const node of nodes) {
    const list = children.get(node.parentId) ?? []
    list.push(node)
    children.set(node.parentId, list)
  }
  // Stable sort preserves arrival order when creation timestamps are equal.
  for (const list of children.values()) {
    list.sort(
      (a, b) =>
        (a.orderTimestamp ?? a.message.timestamp) - (b.orderTimestamp ?? b.message.timestamp)
    )
  }
  const positions = new Map<string, MapPosition>()
  const laneWidth = nodes.some((node) => node.work) ? 290 : 238
  let lane = 0
  // Iterative post-order keeps deep conversations off the JS call stack.
  const pending = [...(children.get(null) ?? [])]
    .reverse()
    .map((node) => ({ node, depth: 0, visited: false }))
  while (pending.length) {
    const item = pending.pop()
    if (!item) break
    const descendants = children.get(item.node.id) ?? []
    if (!item.visited && descendants.length) {
      pending.push({ ...item, visited: true })
      for (let i = descendants.length - 1; i >= 0; i--) {
        const desc = descendants[i]
        if (desc) pending.push({ node: desc, depth: item.depth + 1, visited: false })
      }
      continue
    }
    const first = descendants[0],
      last = descendants.at(-1)
    const firstPos = first ? positions.get(first.id) : undefined
    const lastPos = last ? positions.get(last.id) : undefined
    const x = firstPos && lastPos ? (firstPos.x + lastPos.x) / 2 : lane++ * laneWidth
    positions.set(item.node.id, { x, y: item.depth * 104 })
  }
  // Leave space below stacks even at the minimum zoom, where card heights clamp.
  const extraByDepth = new Map<number, number>()
  for (const node of nodes) {
    const point = positions.get(node.id)
    if (!point) continue
    if (node.work) {
      extraByDepth.set(point.y / 104 + 1, Math.max(extraByDepth.get(point.y / 104 + 1) ?? 0, 144))
      continue
    }
    if (!node.stack?.length) continue
    const layers = Math.min(3, Math.max(1, node.stack.length - 1))
    extraByDepth.set(
      point.y / 104 + 1,
      Math.max(extraByDepth.get(point.y / 104 + 1) ?? 0, layers * 5)
    )
  }
  const maxDepth = Math.max(0, ...[...positions.values()].map((point) => point.y / 104))
  const rows = [0]
  for (let depth = 1; depth <= maxDepth; depth++)
    rows[depth] = (rows[depth - 1] ?? 0) + 104 + (extraByDepth.get(depth) ?? 0)
  for (const point of positions.values()) point.y = rows[point.y / 104] ?? point.y
  const focusX = positions.get(activeId)?.x ?? 0
  for (const id of path) {
    const point = positions.get(id)
    if (point) point.x = focusX
  }
  for (const point of positions.values()) point.x -= focusX
  return positions
}
