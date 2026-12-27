import { t } from '@/shared/i18n'
import { STACK_STEP } from '@/features/chat/utils/conversationStackShape'
import { conversationStackOffset } from '@/features/chat/utils/collapseConversationTools'
import {
  isLivePlaceholder,
  type ConversationMapNode,
} from '@/features/chat/utils/conversationMapLayout'
import type { ConversationMapRect as Rect } from '@/features/chat/utils/conversationMapZoom'

export const shortText = (text: string) =>
  text
    .replace(/```[\s\S]*?```/g, () => t('chatUi.map.codePlaceholder'))
    .replace(/!\[[^\]]*\]\([^)]*\)/g, () => t('chatUi.map.imagePlaceholder'))
    .replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/[#*_>`~]/g, '')
    .replace(/\s+/g, ' ')
    .trim()

export const editorIdPart = (id: string) => id.replace(/[^a-zA-Z0-9_-]/g, '-')

export const nodeWidth = (node: ConversationMapNode) => (node.work ? 244 : 180)

export const nodeHeight = (node: ConversationMapNode, zoom: number) =>
  node.work ? Math.max(136 / zoom, 152) : Math.max(56 / zoom, 64)

export const isPlaceholderNode = (node: ConversationMapNode) => isLivePlaceholder(node.id)

export const runKeyOf = (node: ConversationMapNode) =>
  node.live && `${node.live.sessionId}:${node.live.runId}`

export function buildEdgePath(
  node: ConversationMapNode,
  nodeLookup: ReadonlyMap<string, ConversationMapNode>,
  visualRect: (id: string) => Rect | undefined,
  progress: number
): string {
  const parent = nodeLookup.get(node.parentId ?? '')
  const base = node.parentId ? visualRect(node.parentId) : undefined
  const layer =
    parent && node.parentSourceId ? conversationStackOffset(parent, node.parentSourceId) : 0
  const a = base
    ? {
        ...base,
        x: base.x - layer * STACK_STEP * progress,
        y: base.y + layer * STACK_STEP * progress,
      }
    : undefined
  const b = visualRect(node.id)
  if (!a || !b) return ''
  const x1 = a.x + a.width / 2
  const y1 = a.y + a.height
  const x2 = b.x + b.width / 2
  const y2 = b.y
  return `M${x1},${y1} C${x1},${(y1 + y2) / 2} ${x2},${(y1 + y2) / 2} ${x2},${y2}`
}

export function buildNodeStyle(
  node: ConversationMapNode,
  rect: Rect | undefined,
  activePath: ReadonlySet<string>,
  progress: number
): Record<string, string | number> {
  if (!rect) return { display: 'none' }
  return {
    left: `${rect.x}px`,
    top: `${rect.y}px`,
    width: `${rect.width}px`,
    height: `${rect.height}px`,
    '--map-content-lines': Math.max(
      1,
      Math.floor((rect.height - 16) / ((14 - 2 * progress) * 1.6))
    ),
    opacity: activePath.has(node.id) ? Math.min(1, progress * 3) : 1,
  }
}

export function buildNodeMaskPath(node: ConversationMapNode, rect: Rect | undefined): string {
  if (!rect) return ''
  const { x, y, width: w, height: h } = rect
  const corner = Math.min(14, w / 2, h / 2)
  const smallCorner = Math.min(6, corner)
  const bl = node.message.role === 'user' ? corner : smallCorner
  const br = node.message.role === 'user' ? smallCorner : corner
  return `M${x + corner},${y} H${x + w - corner} Q${x + w},${y} ${x + w},${y + corner}
    V${y + h - br} Q${x + w},${y + h} ${x + w - br},${y + h}
    H${x + bl} Q${x},${y + h} ${x},${y + h - bl}
    V${y + corner} Q${x},${y} ${x + corner},${y} Z`
}
