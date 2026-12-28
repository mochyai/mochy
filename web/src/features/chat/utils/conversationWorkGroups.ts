import { isLivePlaceholder, type ConversationMapNode } from './conversationMapLayout'

/** A view projection only: original nodes and history targets remain untouched. */
export function conversationWorkGroups(
  nodes: ConversationMapNode[],
  activeMessageId: string
): ConversationMapNode[] {
  const lookup = new Map(nodes.map((node) => [node.id, node]))
  const roots = new Map<string, string>()
  const groups = new Map<string, ConversationMapNode[]>()
  for (const node of nodes) {
    if (node.message.role !== 'assistant' || isLivePlaceholder(node.id)) continue
    let root = node
    const seen = new Set([root.id])
    const trail = [node]
    while (root.parentId) {
      const parent = lookup.get(root.parentId)
      if (!parent || parent.message.role !== 'assistant' || seen.has(parent.id)) break
      seen.add(parent.id)
      const cached = roots.get(parent.id)
      if (cached) {
        root = lookup.get(cached.slice(5)) ?? root
        break
      }
      trail.push(parent)
      root = parent
    }
    for (const member of trail) roots.set(member.id, `work:${root.id}`)
    const group = groups.get(root.id) ?? []
    group.push(node)
    groups.set(root.id, group)
  }
  // A single original reply needs no nested map. Resolve its owner before
  // projecting user continuations so their parent IDs still point to real nodes.
  for (const members of groups.values()) {
    const only = members[0]
    if (members.length === 1 && only && (only.stack ?? [only]).length === 1) {
      roots.set(only.id, only.id)
    }
  }
  const childCounts = new Map<string, number>()
  for (const node of nodes) {
    if (node.parentId) childCounts.set(node.parentId, (childCounts.get(node.parentId) ?? 0) + 1)
  }
  const activePath = new Set<string>()
  let activeNode = nodes.find(
    (node) => node.id === activeMessageId || node.sourceIds?.includes(activeMessageId)
  )
  while (activeNode && !activePath.has(activeNode.id)) {
    activePath.add(activeNode.id)
    activeNode = activeNode.parentId ? lookup.get(activeNode.parentId) : undefined
  }
  const result = nodes
    .filter((node) => node.message.role !== 'assistant' || isLivePlaceholder(node.id))
    .map((node) => ({
      ...node,
      parentId: node.parentId ? (roots.get(node.parentId) ?? node.parentId) : null,
    }))
  for (const [rootId, unsorted] of groups) {
    const members = [...unsorted].sort(
      (a, b) =>
        (a.orderTimestamp ?? a.message.timestamp) - (b.orderTimestamp ?? b.message.timestamp)
    )
    const root = lookup.get(rootId)
    if (!root) continue
    if (roots.get(rootId) === rootId) {
      result.push(root)
      continue
    }
    const raw = members.flatMap((node) => node.stack ?? [node])
    const active = [...members].reverse().find((node) => activePath.has(node.id))
    const latest = members.at(-1)
    if (!latest) continue
    const hasVisibleText = (node: ConversationMapNode) =>
      node.hasText ?? !!node.message.content.trim()
    const final =
      active && hasVisibleText(active)
        ? active
        : ([...members].reverse().find(hasVisibleText) ?? latest)
    const tools = new Map(
      raw.flatMap((node) => (node.message.tool_calls ?? []).map((tool) => [tool.id, tool] as const))
    )
    const running = raw.some(
      (node) => node.message.status === 'streaming' || node.message.status === 'sending'
    )
    const failed =
      raw.some((node) => node.message.status === 'error') ||
      [...tools.values()].some((tool) => tool.status === 'error')
    const id = `work:${rootId}`
    result.push({
      ...final,
      id,
      parentId: root.parentId,
      parentSourceId: root.parentSourceId,
      sourceIds: members.flatMap((node) => node.sourceIds ?? [node.id]),
      stack: undefined,
      orderTimestamp: root.orderTimestamp ?? root.message.timestamp,
      message: { ...final.message, id },
      work: {
        nodes: members,
        entryId: root.parentId,
        finalId: final.id,
        messageCount: new Set(raw.flatMap((node) => node.sourceIds ?? [node.id])).size,
        toolCount: tools.size,
        branchCount: members.reduce(
          (count, member) => count + Math.max(0, (childCounts.get(member.id) ?? 0) - 1),
          0
        ),
        status: running ? 'running' : failed ? 'error' : 'done',
      },
    })
  }
  return result.sort(
    (a, b) => (a.orderTimestamp ?? a.message.timestamp) - (b.orderTimestamp ?? b.message.timestamp)
  )
}

/** Include the request as context; each internal card retains its original action target. */
export function conversationWorkDetail(group: ConversationMapNode, all: ConversationMapNode[]) {
  const work = group.work
  if (!work) return []
  const entry = all.find((node) => node.id === work.entryId)
  return [...(entry ? [{ ...entry, parentId: null, parentSourceId: null }] : []), ...work.nodes]
}
