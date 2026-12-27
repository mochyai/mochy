import { locale, t } from '@/shared/i18n'
import type { Conversation } from '@/features/chat'
import type { ConversationActivity } from '@/features/chat/wire'
import { SHELL_CHROME } from '@/shared/theme/shell'
import { conversationTitle } from '@/features/chat/utils/conversationPreview'
import { isEphemeralConversationId } from '@/shared/utils/conversationId'
import { runStatusState, type AgentState } from './agentState'

// The collapsed footprint: the shell chrome plus the avatar column (with its status slot).
export const collapsedConversationSidebarWidth = (compact: boolean) =>
  SHELL_CHROME + (compact ? 56 : 64)
// The other workspace lists collapse to their icon column alone.
export const collapsedWorkspaceSidebarWidth = SHELL_CHROME + 56

// Single source for row geometry: the row box renders this height and the virtual list uses it
// (plus the gap) as its stride. rem, so rows still scale with the root font size.
export const conversationRowHeightRem = (compact: boolean) => (compact ? 2.75 : 3.5)
export const conversationRowGapRem = 0.125
// The row time's size (meta: digits and a short date); the pinned-time measure
// must render in the same one.
export const conversationTimeClass = 'text-meta'

// A branch listed under its line's row: one line and a small avatar, so a
// shorter stride than either row density.
export const nestedConversationRowHeightRem = 2

/** One line of work: its row and the branches listed under it, newest first. */
export interface ConversationLine {
  key: string
  head: Conversation
  branches: Conversation[]
  // The line's newest activity, which orders it.
  updatedAt: number
}

// Entries in list order (newest first) into lines: the server names each entry's
// line within its tree and marks the line's row. An entry without a line is a
// line of its own, and so is a pinned one the server has not yet made a row (its
// pin is still saving); a line whose row is not listed is led by its newest
// entry. Lines keep the order of their first entry.
export const conversationLines = (entries: readonly Conversation[]): ConversationLine[] => {
  const lines = new Map<string, ConversationLine>()
  for (const entry of entries) {
    const alone = !entry.group || (entry.pinned && !entry.primary)
    const key = alone ? entry.id : `${entry.treeId}:${entry.group}`
    const line = lines.get(key)
    if (!line) {
      lines.set(key, { key, head: entry, branches: [], updatedAt: entry.updatedAt })
      continue
    }
    line.updatedAt = Math.max(line.updatedAt, entry.updatedAt)
    if (entry.primary && !line.head.primary) {
      line.branches.unshift(line.head)
      line.head = entry
    } else {
      line.branches.push(entry)
    }
  }
  return [...lines.values()]
}

// What a folded line still shows under its row: branches running, unread or open.
export const branchStaysVisible = (
  branch: Conversation,
  activity: ConversationActivity | undefined,
  activeId: string | null
) => branch.id === activeId || !!activity?.running || !!activity?.has_unread

// The avatar: running works; otherwise the newest unread run says how it ended, and once
// read the symbol rests. The open conversation's ending shows in its own timing row, and
// is read on arrival: a flash of ✓ here would only repeat it.
export const conversationAgentState = (
  activity: ConversationActivity | undefined,
  active: boolean
): AgentState => {
  if (activity?.running) return 'working'
  if (active) return 'rest'
  return runStatusState(activity?.unread_runs.at(-1)?.status)
}

// Who started a sub-agent conversation: the branch whose run started it, by its
// title when listed, else the spawning agent.
export const subagentStarter = (conversation: Conversation, entries: readonly Conversation[]) => {
  const origin = conversation.origin
  const parent = origin?.parent_session_id
  const listed = parent ? entries.find((c) => c.id === parent) : undefined
  return listed ? conversationTitle(listed) : (origin?.spawned_by_agent_name ?? '')
}

// The branch an Agent call ran its sub-agent on: the one it continued, or the
// entry whose origin names the call. Found through the branch itself, so a call
// that moved to the background before its branch existed still finds it. A
// provider's call ids are unique only within one reply, so the call is matched
// within the tree it was made in.
export const subagentBranchId = (
  call: { id: string; treeId?: string; continuedSessionId: string },
  entries: readonly Conversation[]
) =>
  call.continuedSessionId ||
  (call.id && call.treeId
    ? entries.find(
        (c) =>
          c.origin?.spawned_by_tool_call_id === call.id && c.origin.parent_tree_id === call.treeId
      )?.id
    : '') ||
  ''

// Demo rows last, then pinned, then newest first.
export const compareConversationOrder = (
  a: Conversation,
  b: Conversation,
  aTime: number,
  bTime: number
) =>
  Number(isEphemeralConversationId(a.id)) - Number(isEphemeralConversationId(b.id)) ||
  Number(!!b.pinned) - Number(!!a.pinned) ||
  bTime - aTime

// Day groups below the pinned run. The leading recent run (today and yesterday) needs no
// heading: its times already say it, and a rule only divides it from what comes after.
const DAY_MS = 86_400_000
export const conversationDayGroup = (timestamp: number): string | null => {
  const today = new Date()
  today.setHours(0, 0, 0, 0)
  const start = today.getTime()
  if (timestamp >= start - DAY_MS) return null
  if (timestamp >= start - ((today.getDay() + 6) % 7) * DAY_MS)
    return t('chatUi.sidebar.groupThisWeek')
  const date = new Date(timestamp)
  if (date.getFullYear() === today.getFullYear() && date.getMonth() === today.getMonth())
    return t('chatUi.sidebar.groupThisMonth')
  return t('chatUi.sidebar.groupEarlier')
}

export interface SidebarRowPlace {
  nested: boolean
  // Behind a pinned run: the row is pinned or listed under a pinned row.
  underPin: boolean
  time: number
  line?: { key: string; count: number; expanded: boolean }
}

export type SidebarListItem =
  | { kind: 'row'; key: string; conversation: Conversation; place: SidebarRowPlace }
  | { kind: 'rule'; key: string; label: string }

export const buildSidebarRows = (opts: {
  searching: boolean
  searchResults: readonly Conversation[]
  sortedConversations: readonly Conversation[]
  activities: Record<string, ConversationActivity>
  activeId: string | null
  collapsed: boolean
  expandedLines: ReadonlySet<string>
}): { rows: Conversation[]; places: Map<string, SidebarRowPlace> } => {
  const rows: Conversation[] = []
  const places = new Map<string, SidebarRowPlace>()
  if (opts.searching) {
    for (const c of opts.searchResults) {
      rows.push(c)
      places.set(c.id, { nested: false, underPin: !!c.pinned, time: c.updatedAt })
    }
    return { rows, places }
  }
  const lines = conversationLines(opts.sortedConversations).sort((a, b) =>
    compareConversationOrder(a.head, b.head, a.updatedAt, b.updatedAt)
  )
  for (const line of lines) {
    const expanded = opts.expandedLines.has(line.key)
    const count = line.branches.length
    rows.push(line.head)
    places.set(line.head.id, {
      nested: false,
      underPin: !!line.head.pinned,
      time: line.updatedAt,
      ...(count ? { line: { key: line.key, count, expanded } } : {}),
    })
    for (const branch of line.branches) {
      if (!expanded && !branchStaysVisible(branch, opts.activities[branch.id], opts.activeId))
        continue
      rows.push(branch)
      places.set(branch.id, {
        nested: !opts.collapsed,
        underPin: !!line.head.pinned,
        time: branch.updatedAt,
      })
    }
  }
  return { rows, places }
}

export const buildSidebarListItems = (
  displayed: readonly Conversation[],
  placeOf: (conversation: Conversation) => SidebarRowPlace
): SidebarListItem[] => {
  const items: SidebarListItem[] = []
  // One rule per label, so a leaving row kept out of time order cannot duplicate a key.
  const shown = new Set<string>()
  for (const conversation of displayed) {
    const place = placeOf(conversation)
    // Demo rows sort last regardless of time, so they stay in the run before them;
    // a nested row stays in its line's run.
    const ruled = !place.underPin && !place.nested && !isEphemeralConversationId(conversation.id)
    const label = ruled ? conversationDayGroup(place.time) : null
    if (label && !shown.has(label)) {
      shown.add(label)
      items.push({ kind: 'rule', key: `rule:${label}`, label })
    }
    // A nested row has its own stride, so its size is cached under its own key.
    const key = place.nested ? `nested:${conversation.id}` : conversation.id
    items.push({ kind: 'row', key, conversation, place })
  }
  return items
}

export const computePinnedGroups = (
  items: readonly SidebarListItem[],
  itemSize: (item: SidebarListItem) => number,
  rowGap: number
): { top: number; height: number; key: string }[] => {
  const groups: { top: number; height: number; key: string }[] = []
  let offset = 0
  let run: { top: number; height: number; key: string } | null = null
  for (const item of items) {
    const size = itemSize(item)
    if (item.kind === 'row' && item.place.underPin) {
      if (!run) {
        run = { top: offset, height: 0, key: item.key }
        groups.push(run)
      }
      run.height = offset + size - run.top
    } else run = null
    offset += size + rowGap
  }
  return groups
}

export const formatTime = (timestamp: number) => {
  const date = new Date(timestamp)
  const now = new Date()
  const diff = now.getTime() - date.getTime()

  if (diff < 86400000 && now.getDate() === date.getDate()) {
    return date.toLocaleTimeString(locale.value, { hour: '2-digit', minute: '2-digit' })
  }
  return date.toLocaleDateString(locale.value, { month: 'short', day: 'numeric' })
}
