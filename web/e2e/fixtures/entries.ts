import { expect, type Page, type Route } from '@playwright/test'

// The conversation list the page loads: one native activity snapshot, keyed by tree,
// each tree listing its entries (one per leaf branch). Each conversation here is
// a tree with a single branch whose id is the conversation's id.
export interface E2EConversation {
  id: string
  title: string
  last_message?: string
  created_at: string
  updated_at: string
  activity?: Record<string, unknown>
}

export interface NativeMessagePart {
  t: 'text' | 'reasoning' | 'image' | 'file' | 'tool_call' | 'tool_result'
  text?: string
  call?: string
  name?: string
  args?: string
  key?: string
  url?: string
  mime?: string
  data?: string
  ref?: string
  quoted_ref?: string
  source_ref?: string
  origin_key?: string
}

export interface NativeMessageRow {
  no: number
  parent_no: number
  branch_id: string
  created_at: string
  starts_branch: boolean
  node: {
    id: string
    role: 'user' | 'assistant' | 'tool' | 'system'
    parts: NativeMessagePart[]
    origin?: {
      run?: string
      mode?: string
      model?: string
      upstream?: string
      agent?: string
      agent_name?: string
    }
    client_id?: string
    usage?: {
      input: number
      cache_read: number
      cache_write: number
      output: number
      reasoning: number
      total: number
    }
    display?: Record<string, unknown>
    view: { uid?: string; notice?: boolean; inbox_seq?: number }
  }
}

export const activitySnapshot = (...conversations: E2EConversation[]) => ({
  trees: Object.fromEntries(
    conversations.map((c) => {
      const run = { running: false, has_unread: false, unread_runs: [], ...c.activity }
      return [
        `tree_${c.id}`,
        {
          version: 1,
          branches: [
            {
              branch_id: c.id,
              tree_id: `tree_${c.id}`,
              title: c.title,
              last_message: c.last_message ?? '',
              pinned: false,
              created_at: c.created_at,
              updated_at: c.updated_at,
              ...run,
            },
          ],
        },
      ]
    })
  ),
})

export const activityStreamBody = (snapshot: { trees: Record<string, unknown> }) =>
  `event: snapshot\ndata: ${JSON.stringify(snapshot)}\n\n`

// Matches native backend HTTP routes without catching Vite dev module URLs like /src/**/api/*.ts.
export const isApiRequest = (url: URL) => url.pathname.startsWith('/api/')

const baseApiResponses: Record<string, unknown> = {
  '/api/capabilities': {
    form: 'single',
    identity: 'local',
    sandboxes: ['docker'],
    web_search: true,
    blob_public_url: false,
    cloud_space: true,
  },
  '/api/health': { status: 'healthy', timestamp: Math.floor(Date.now() / 1000), version: 'dev' },
  '/api/models': [],
  '/api/channels': [],
  '/api/channels/official': { channels: [] },
  '/api/request-formats': { formats: [] },
  '/api/memory/settings': { enabled: false, model: '' },
  '/api/experience/consent': { enabled: false },
  '/api/model/settings': { manual_channel_switch: false },
  '/api/machines': { machines: [] },
  '/api/machines/host': { pairing: true, host: null },
  '/api/environments': [],
  '/api/host-ui': { available: false },
}

function isTimeZone(zone: unknown): zone is string {
  if (typeof zone !== 'string' || /^[+-]/.test(zone)) return false
  try {
    new Intl.DateTimeFormat('en', { timeZone: zone })
    return true
  } catch {
    return false
  }
}

// A page can catch a failed fetch. Record the failure in Playwright as well.
export function apiFallback(
  reads: Record<string, unknown>,
  snapshot: () => { trees: Record<string, unknown> },
  unexpected: string[] = []
) {
  let timeZone = ''
  return (route: Route) => {
    const req = route.request()
    const { pathname } = new URL(req.url())
    if (pathname === '/api/activity/stream' && ['GET', 'POST'].includes(req.method()))
      return route.fulfill({
        contentType: 'text/event-stream',
        body: activityStreamBody(snapshot()),
      })
    if (req.method() === 'GET') {
      if (pathname === '/api/user/time-zone')
        return route.fulfill({ json: { time_zone: timeZone } })
      if (pathname in reads) return route.fulfill({ json: reads[pathname] })
      if (pathname in baseApiResponses) return route.fulfill({ json: baseApiResponses[pathname] })
    }
    if (req.method() === 'PUT' && pathname === '/api/user/time-zone') {
      const zone = req.postDataJSON()?.time_zone
      const valid = isTimeZone(zone)
      expect.soft(valid, `Invalid browser time zone: ${zone}`).toBe(true)
      if (!valid) {
        return route.fulfill({
          status: 400,
          json: { error: 'time_zone must be an IANA time zone name, such as Asia/Shanghai' },
        })
      }
      timeZone = zone
      return route.fulfill({ json: { time_zone: timeZone } })
    }
    unexpected.push(`${req.method()} ${pathname.slice('/api'.length)}`)
    expect.soft(unexpected, 'Unmocked API requests').toEqual([])
    return route.abort()
  }
}

// Only answer reads for trees and branches in this scenario's activity snapshot.
export function installConversationApi(
  page: Page,
  snapshot: { trees: Record<string, { branches: { branch_id: string }[] }> },
  read: (route: Route, pathname: string, respond: () => Promise<void>) => Promise<void>
) {
  const reads: Record<string, unknown> = {
    '/api/activity/list': snapshot,
    '/api/agents': { agents: [] },
    '/api/tools': { tools: [], groups: [] },
    '/api/skills': { skills: [], problems: [] },
    '/api/environment/default': { machine_id: '', host_id: '', sandbox: false },
  }
  for (const [tree, { branches }] of Object.entries(snapshot.trees)) {
    reads[`/api/trees/${tree}/tasks`] = { tasks: [] }
    reads[`/api/trees/${tree}/monitors`] = { monitors: [] }
    reads[`/api/trees/${tree}/map`] = treeMap(tree, branches[0]?.branch_id ?? tree, [])
    for (const { branch_id } of branches) {
      // Before activity identifies the tree, useTreeList queries with the branch ID.
      reads[`/api/trees/${branch_id}/tasks`] = { tasks: [] }
      reads[`/api/trees/${branch_id}/monitors`] = { monitors: [] }
      reads[`/api/trees/${branch_id}/map`] = treeMap(tree, branch_id, [])
      const path = `/api/branches/${branch_id}`
      reads[`${path}/agent-selection`] = { from: 'legacy', version: 0 }
      reads[`${path}/environment`] = {
        branch_id,
        tree_id: tree,
        focus: { kind: 'none' },
        mounts: [],
      }
      reads[`${path}/files`] = { files: [] }
      reads[`${path}/inbox`] = { items: [] }
      reads[`${path}/questions`] = { questions: [] }
    }
  }
  const respond = apiFallback(reads, () => snapshot)
  return page.route(isApiRequest, (route) => {
    const req = route.request()
    if (req.method() !== 'GET') return respond(route)
    return read(route, new URL(req.url()).pathname, () => respond(route))
  })
}

export const nativeUserRow = (
  branchId: string,
  no: number,
  text: string,
  opts: { parentNo?: number; createdAt?: string; clientId?: string; inboxSeq?: number } = {}
): NativeMessageRow => ({
  no,
  parent_no: opts.parentNo ?? (no > 1 ? no - 1 : 0),
  branch_id: branchId,
  created_at: opts.createdAt ?? '2026-09-24T00:00:00Z',
  starts_branch: false,
  node: {
    id: '',
    role: 'user',
    parts: text ? [{ t: 'text', text }] : [],
    ...(opts.clientId ? { client_id: opts.clientId } : {}),
    view: {
      ...(opts.clientId ? { uid: opts.clientId } : {}),
      ...(opts.inboxSeq ? { inbox_seq: opts.inboxSeq } : {}),
    },
  },
})

export const nativeAssistantRow = (
  branchId: string,
  no: number,
  text: string,
  opts: {
    parentNo?: number
    createdAt?: string
    id?: string
    model?: string
    mode?: string
    agent?: string
    agentName?: string
    parts?: NativeMessagePart[]
    usage?: NativeMessageRow['node']['usage']
  } = {}
): NativeMessageRow => ({
  no,
  parent_no: opts.parentNo ?? (no > 1 ? no - 1 : 0),
  branch_id: branchId,
  created_at: opts.createdAt ?? '2026-09-24T00:00:00Z',
  starts_branch: false,
  node: {
    id: opts.id ?? '',
    role: 'assistant',
    parts: opts.parts ?? (text ? [{ t: 'text', text }] : []),
    origin: {
      ...(opts.mode ? { mode: opts.mode } : {}),
      ...(opts.model ? { model: opts.model } : {}),
      ...(opts.agent ? { agent: opts.agent } : {}),
      ...(opts.agentName ? { agent_name: opts.agentName } : {}),
    },
    ...(opts.usage ? { usage: opts.usage } : {}),
    view: { ...(opts.id ? { uid: opts.id } : {}) },
  },
})

export const nativeToolRow = (
  branchId: string,
  no: number,
  callId: string,
  content: string,
  opts: { parentNo?: number; createdAt?: string; display?: Record<string, unknown> } = {}
): NativeMessageRow => ({
  no,
  parent_no: opts.parentNo ?? (no > 1 ? no - 1 : 0),
  branch_id: branchId,
  created_at: opts.createdAt ?? '2026-09-24T00:00:00Z',
  starts_branch: false,
  node: {
    id: '',
    role: 'tool',
    parts: [{ t: 'tool_result', call: callId, text: content }],
    ...(opts.display ? { display: opts.display } : {}),
    view: {},
  },
})

export const branchMessages = (
  branchId: string,
  treeId: string,
  messages: NativeMessageRow[],
  instructionsHash?: string
) => ({
  branch_id: branchId,
  tree_id: treeId,
  messages,
  context_start: null,
  ...(instructionsHash ? { instructions_hash: instructionsHash } : {}),
})

export const treeMessages = (treeId: string, branchId: string, messages: NativeMessageRow[]) => ({
  tree_id: treeId,
  branches: [{ branch_id: branchId, messages }],
})

export const treeMap = (
  treeId: string,
  branchId: string,
  messages: NativeMessageRow[],
  extraBranches: Array<{ id: string; parent?: string; head?: number; created_at?: string }> = []
) => {
  const byNo = new Map(messages.map((row) => [row.no, row]))
  const reparent = new Map<number, number>()
  const anchorByNo = new Map<number, number>()
  const toolResults = new Map<string, { status?: string; has_images?: boolean }>()

  for (const row of messages) {
    if (row.node.role !== 'tool') continue
    let ownerNo = row.parent_no
    while (ownerNo > 0) {
      const parent = byNo.get(ownerNo)
      if (!parent || parent.node.role !== 'tool') break
      ownerNo = parent.parent_no
    }
    if (ownerNo > 0) {
      reparent.set(row.no, ownerNo)
      anchorByNo.set(ownerNo, Math.max(anchorByNo.get(ownerNo) ?? ownerNo, row.no))
    }
    const parts = row.node.parts ?? []
    const hasImages = parts.some((p) => p.t === 'image')
    for (const part of parts) {
      if (part.t === 'tool_result' && part.call) {
        toolResults.set(part.call, {
          ...(hasImages ? { has_images: true } : {}),
        })
      }
    }
  }

  const nodes = messages
    .filter((row) => row.node.role !== 'tool')
    .map((row) => {
      const parts = row.node.parts ?? []
      const text = parts
        .filter((p) => p.t === 'text')
        .map((p) => p.text ?? '')
        .join('')
      const hasText = text.trim().length > 0
      const hasImages = parts.some((p) => p.t === 'image')
      const hasReasoning = parts.some((p) => p.t === 'reasoning' && (p.text ?? '').length > 0)
      const tools = parts
        .filter((p) => p.t === 'tool_call' && p.call)
        .map((p) => ({
          id: p.call!,
          name: p.name ?? '',
          ...(toolResults.get(p.call!) ?? {}),
        }))
      const uid = row.node.view?.uid || row.node.client_id || row.node.id || undefined
      const anchorNo = anchorByNo.get(row.no)
      const parentNo = reparent.get(row.parent_no) ?? row.parent_no
      return {
        no: row.no,
        parent_no: parentNo,
        ...(anchorNo && anchorNo > row.no ? { anchor_no: anchorNo } : {}),
        branch_id: row.branch_id,
        created_at: row.created_at,
        ...(row.starts_branch ? { starts_branch: true } : {}),
        ...(uid ? { uid } : {}),
        ...(row.node.view?.notice ? { notice: true } : {}),
        role: row.node.role,
        ...(text ? { preview: text } : {}),
        ...(hasText ? { has_text: true } : {}),
        ...(hasImages ? { has_images: true } : {}),
        ...(hasReasoning ? { has_reasoning: true } : {}),
        ...(row.node.origin ? { origin: row.node.origin } : {}),
        ...(tools.length ? { tools } : {}),
      }
    })

  return {
    tree: treeId,
    root: branchId,
    branches: [
      {
        id: branchId,
        kind: 'user',
        head: messages.at(-1)?.no ?? 0,
        created_at: messages[0]?.created_at ?? '2026-09-24T00:00:00Z',
      },
      ...extraBranches.map((b) => ({
        id: b.id,
        ...(b.parent ? { parent: b.parent } : {}),
        kind: 'user',
        head: b.head ?? 0,
        created_at: b.created_at ?? '2026-09-24T00:00:00Z',
      })),
    ],
    leaves: [branchId, ...extraBranches.map((b) => b.id)],
    nodes,
  }
}
