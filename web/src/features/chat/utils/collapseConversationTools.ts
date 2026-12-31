import { t } from '@/shared/i18n'
import type { ConversationMapNode } from './conversationMapLayout'

const hasToolImages = (node: ConversationMapNode) =>
  !!node.hasToolImages ||
  !!node.message.tool_calls?.some((tool) => !!tool.images?.length || !!tool.imageItems?.length)

const isToolOnly = (node: ConversationMapNode) =>
  node.message.role === 'assistant' &&
  !(node.hasText ?? !!node.message.content.trim()) &&
  !node.hasImages &&
  !node.message.images?.length &&
  !node.message.imageItems?.length &&
  !hasToolImages(node) &&
  !!node.message.tool_calls?.length
const failed = (node: ConversationMapNode) =>
  node.message.status === 'error' ||
  node.message.tool_calls?.some((tool) => tool.status === 'error')
const order = (node: ConversationMapNode) => node.orderTimestamp ?? node.message.timestamp

/** A stack is a reversible map projection. Every member retains its real parent and target. */
export function collapseConversationTools(nodes: ConversationMapNode[]): ConversationMapNode[] {
  const children = new Map<string, ConversationMapNode[]>()
  for (const node of nodes) {
    if (node.parentId) children.set(node.parentId, [...(children.get(node.parentId) ?? []), node])
  }
  for (const list of children.values()) list.sort((a, b) => order(a) - order(b))
  const owners = new Map<string, string>()
  const result: ConversationMapNode[] = []
  for (const node of nodes) {
    if (owners.has(node.id)) continue
    const group = [node]
    let end = node
    while (isToolOnly(end) && !failed(end)) {
      // Use the earliest continuation, independently of the selected branch.
      // Other children retain parentSourceId and connect to the corresponding back card.
      const child = children.get(end.id)?.[0]
      if (
        !child ||
        child.message.role !== 'assistant' ||
        failed(child) ||
        hasToolImages(child) ||
        owners.has(child.id)
      )
        break
      group.push(child)
      end = child
    }
    const sourceIds = group.flatMap((member) => member.sourceIds ?? [member.id])
    group.forEach((member) => owners.set(member.id, end.id))
    const tools = group.flatMap((member) => member.message.tool_calls ?? [])
    result.push({
      ...end,
      parentId: node.parentId,
      parentSourceId: node.parentId,
      sourceIds,
      stack: group.length > 1 || isToolOnly(end) ? group : undefined,
      orderTimestamp: order(node),
      ...(isToolOnly(end)
        ? {
            summary: t('chat.map.toolCallSummary', {
              count: tools.length,
              names: [...new Set(tools.map((tool) => tool.name))].join(' · '),
            }),
            message: { ...end.message, tool_calls: tools },
          }
        : {}),
    })
  }
  return result.map((node) => ({
    ...node,
    parentId: node.parentId ? (owners.get(node.parentId) ?? node.parentId) : null,
  }))
}

export function conversationMapOwner(nodes: ConversationMapNode[], messageId: string): string {
  return (
    nodes.find((node) => node.id === messageId || node.sourceIds?.includes(messageId))?.id ??
    messageId
  )
}

/** At most three visible back cards; long tool chains do not grow an unlimited pile. */
export function conversationStackLayers(node: ConversationMapNode): number {
  if (!node.stack?.length) return 0
  return Math.min(3, Math.max(1, node.stack.length - 1))
}
export function conversationStackOffset(node: ConversationMapNode, sourceId: string): number {
  if (sourceId === node.id) return 0
  const index =
    node.stack?.findIndex(
      (member) => member.id === sourceId || member.sourceIds?.includes(sourceId)
    ) ?? -1
  return index < 0 ? 0 : Math.min(3, (node.stack?.length ?? 0) - 1 - index)
}
