import type { Page } from '@playwright/test'
import {
  activitySnapshot,
  apiFallback,
  branchMessages,
  isApiRequest,
  nativeAssistantRow,
  nativeUserRow,
  treeMap,
  treeMessages,
  type NativeMessageRow,
} from './entries'

export const defaults = {
  model: 'model-a',
  thinking: '',
  instructions: '',
  tool_groups: ['web', 'runner'],
  skills: [] as string[],
}
const timestamp = '2026-09-24T00:00:00Z'
export const presets = [
  {
    id: 'preset-a',
    kind: 'custom',
    version: 1,
    read_only: false,
    spec: {
      name: 'Writer',
      description: 'A',
      model: 'model-a',
      thinking: 'off',
      instructions: 'write clearly',
      mode: 'agent' as const,
      tool_groups: ['web'],
      skills: ['writing'],
    },
    created_at: timestamp,
    updated_at: timestamp,
  },
  {
    id: 'preset-b',
    kind: 'custom',
    version: 1,
    read_only: false,
    spec: {
      name: 'Coder',
      description: 'B',
      model: 'model-b',
      thinking: 'high',
      instructions: 'write code',
      mode: 'agent' as const,
      tool_groups: ['runner'],
      skills: [],
    },
    created_at: timestamp,
    updated_at: timestamp,
  },
  {
    id: 'preset-invalid',
    kind: 'custom',
    version: 1,
    read_only: false,
    spec: {
      name: 'Unavailable model',
      description: '',
      model: 'removed-model',
      thinking: '',
      instructions: '',
      mode: 'agent' as const,
      tool_groups: [],
      skills: [],
    },
    created_at: timestamp,
    updated_at: timestamp,
  },
]

export function gate() {
  let release!: () => void
  const promise = new Promise<void>((resolve) => {
    release = resolve
  })
  return { promise, release }
}

const textOfRow = (row: NativeMessageRow | undefined): string =>
  (row?.node.parts ?? [])
    .filter((p) => p.t === 'text')
    .map((p) => p.text ?? '')
    .join('')

export const extractUserText = (msg: any): string => {
  if (!msg) return ''
  if (typeof msg.content === 'string' && msg.content) return msg.content
  if (Array.isArray(msg.parts))
    return msg.parts
      .filter((p: any) => p.t === 'text')
      .map((p: any) => p.text || '')
      .join('')
  return ''
}

export async function installAgentApi(page: Page, models?: { id: string }[]) {
  const state = {
    agents: structuredClone(presets),
    defaults: structuredClone(defaults),
    requests: [] as Array<{ path: string; branchId: string; treeId: string; body: any }>,
    saves: [] as any[],
    agentsGate: undefined as ReturnType<typeof gate> | undefined,
    registryGate: undefined as ReturnType<typeof gate> | undefined,
    runGate: undefined as ReturnType<typeof gate> | undefined,
    saveGate: undefined as ReturnType<typeof gate> | undefined,
    agentsFail: false,
    registryFail: false,
    saveFail: false,
    chatFail: false,
    agentReads: 0,
    // Model B takes levels as Gemini does: off to high.
    thinkingLevels: {
      'model-a': ['off', 'low', 'medium', 'high', 'xhigh', 'max'],
      'model-b': ['off', 'low', 'medium', 'high'],
    } as Record<string, string[]>,
    instructionsHashes: {} as Record<string, string>,
    unexpected: [] as string[],
  }
  let nextId = 10
  const selections = new Map<string, { version: number; selection: unknown }>()
  const committedSelections = new Map<
    string,
    { run_id: string; selection: unknown; mode: 'agent' | 'chat' }
  >()
  const lastAgentSelections = new Map<string, unknown>()
  const pendingRuns = new Map<string, string>()
  const histories = new Map<string, NativeMessageRow[]>(
    ['tree-a', 'tree-b'].map((id) => {
      const userNo = nextId++
      const assistantNo = nextId++
      return [
        id,
        [
          nativeUserRow(id, userNo, `Question ${id}`, { parentNo: 0, createdAt: timestamp }),
          nativeAssistantRow(id, assistantNo, `Answer ${id}`, {
            parentNo: userNo,
            createdAt: timestamp,
            model: 'model-a',
            mode: 'agent',
          }),
        ],
      ]
    })
  )

  const currentSnapshot = () =>
    activitySnapshot(
      ...[...histories].map(([id, messages]) => ({
        id,
        title:
          id === 'tree-a'
            ? 'Conversation A'
            : id === 'tree-b'
              ? 'Conversation B'
              : 'New test conversation',
        last_message: textOfRow(messages.at(-1)),
        created_at: timestamp,
        updated_at: timestamp,
      }))
    )

  const catalog =
    models ??
    ['a', 'b'].map((s, index) => ({
      id: `model-${s}`,
      key: `model-${s}`,
      name: `Model ${s.toUpperCase()}`,
      description: '',
      position: index,
      version: 1,
      priority: { enabled: false },
      get thinking_levels() {
        return state.thinkingLevels[this.id] ?? []
      },
    }))
  const reads: Record<string, unknown> = {
    '/api/models': catalog,
    '/api/machines/host': { pairing: true, host: null },
    '/api/environment/default': { machine_id: '', host_id: '', sandbox: true },
  }
  for (const { id } of catalog) {
    reads[`/api/models/${id}/route-preview`] = {
      candidates: [],
      skipped: [],
      hops: [],
      thinking: '',
    }
  }
  const respond = apiFallback(reads, currentSnapshot, state.unexpected)
  await page.route(isApiRequest, async (route) => {
    const req = route.request()
    const url = new URL(req.url())
    const path = url.pathname.replace(/^\/api/, '')

    if (path === '/agents' && req.method() === 'GET') {
      state.agentReads++
      await state.agentsGate?.promise
      return route.fulfill(
        state.agentsFail
          ? { status: 503, json: { error: 'config offline' } }
          : {
              json: {
                agents: state.agents,
                default_config: state.defaults,
              },
            }
      )
    }
    if (
      (path === '/agents' && req.method() === 'POST') ||
      (/^\/agents\/[^/]+$/.test(path) && req.method() === 'PUT')
    ) {
      const body = req.postDataJSON()
      state.saves.push(body)
      await state.saveGate?.promise
      if (state.saveFail) return route.fulfill({ status: 500, json: { error: 'save failed' } })
      const id = req.method() === 'PUT' ? path.split('/').pop()! : `saved-${nextId++}`
      const existing = state.agents.find((a) => a.id === id)
      if (req.method() === 'PUT') {
        if (!existing) return route.fulfill({ status: 404, json: { error: 'preset_not_found' } })
        if (typeof body.version !== 'number' || body.version !== existing.version) {
          return route.fulfill({
            status: 409,
            json: { error: 'conflict', message: 'version conflict' },
          })
        }
      }
      const saved = {
        id,
        kind: 'custom',
        version: (existing?.version ?? 0) + 1,
        read_only: false,
        spec: body.spec,
        created_at: existing?.created_at ?? timestamp,
        updated_at: timestamp,
      }
      state.agents = state.agents.filter((a) => a.id !== id).concat(saved)
      return route.fulfill({ json: saved })
    }
    if (/^\/agents\/[^/]+$/.test(path) && req.method() === 'PATCH') {
      const body = req.postDataJSON() ?? {}
      state.saves.push(body)
      await state.saveGate?.promise
      if (state.saveFail) return route.fulfill({ status: 500, json: { error: 'save failed' } })
      const id = path.split('/').pop()!
      const existing = state.agents.find((a) => a.id === id)
      if (!existing) return route.fulfill({ status: 404, json: { error: 'preset_not_found' } })
      if (typeof body.version !== 'number' || body.version !== existing.version) {
        return route.fulfill({
          status: 409,
          json: { error: 'conflict', message: 'version conflict' },
        })
      }
      const hasChange =
        body.name !== undefined ||
        body.model !== undefined ||
        body.image_model !== undefined ||
        body.thinking !== undefined ||
        body.tools !== undefined ||
        body.skills !== undefined
      if (!hasChange) {
        return route.fulfill({
          status: 400,
          json: { error: 'bad_request', message: 'no fields to update' },
        })
      }
      if (
        typeof body.name === 'string' &&
        state.agents.some((a) => a.id !== id && a.spec.name.trim() === body.name.trim())
      ) {
        return route.fulfill({
          status: 409,
          json: { error: 'name_taken', message: 'name already taken' },
        })
      }
      const nextSpec = {
        ...existing.spec,
        ...(body.name !== undefined ? { name: body.name } : {}),
        ...(body.model !== undefined ? { model: body.model } : {}),
        ...(body.image_model !== undefined ? { image_model: body.image_model } : {}),
        ...(body.thinking !== undefined ? { thinking: body.thinking } : {}),
        ...(body.tools !== undefined ? { tool_groups: [...body.tools] } : {}),
        ...(body.skills !== undefined ? { skills: [...body.skills] } : {}),
      }
      const saved = {
        ...existing,
        version: existing.version + 1,
        spec: nextSpec,
        updated_at: timestamp,
      }
      state.agents = state.agents.map((a) => (a.id === id ? saved : a))
      return route.fulfill({ json: saved })
    }
    if (req.method() === 'GET' && (path === '/tools' || path === '/skills')) {
      await state.registryGate?.promise
      if (state.registryFail)
        return route.fulfill({ status: 503, json: { error: 'registry offline' } })
      return route.fulfill({
        json:
          path === '/skills'
            ? { skills: [{ name: 'writing', description: 'Write' }] }
            : { tools: [], groups: ['web', 'runner'] },
      })
    }

    // Native 2-step run admission: POST /trees, /trees/:id/fork, /branches/:id/{messages,regenerate,continue}
    const branchAdmit = path.match(/^\/branches\/([^/]+)\/(messages|regenerate|continue)$/)
    const forkAdmit = path.match(/^\/trees\/([^/]+)\/fork$/)
    if (req.method() === 'POST' && (path === '/trees' || forkAdmit || branchAdmit)) {
      const body = req.postDataJSON() ?? {}
      const action = branchAdmit?.[2] ?? (forkAdmit ? 'fork' : 'new')
      const source = forkAdmit
        ? decodeURIComponent(forkAdmit[1]!).replace(/^tree_/, '')
        : branchAdmit
          ? decodeURIComponent(branchAdmit[1]!)
          : undefined
      // A new tree, a fork and a retry each open a branch of their own, which the 202
      // names; the client becomes that entry then. A fork carries its source's path.
      const id =
        action === 'new'
          ? `tree-new-${nextId++}`
          : action === 'fork' || action === 'regenerate'
            ? `${source}-branch-${nextId++}`
            : source!
      if (source && id !== source) histories.set(id, [...(histories.get(source) ?? [])])
      const treeId =
        typeof body.tree === 'string' && body.tree
          ? body.tree
          : forkAdmit
            ? decodeURIComponent(forkAdmit[1]!)
            : `tree_${source ?? id}`

      if (action === 'messages' && body.queue) {
        const seq = nextId++
        const text = extractUserText(body.message)
        return route.fulfill({
          status: 202,
          json: {
            tree: treeId,
            branch: id,
            queued: true,
            item: `item-${seq}`,
            seq,
            deliver: body.deliver ?? 'next_call',
            status: 'queued',
            key: body.key,
            message: { text },
            queued_at: timestamp,
          },
        })
      }

      state.requests.push({ path, branchId: id, treeId, body })
      await state.runGate?.promise

      const agent = body.agent ?? {}
      const isAgent =
        !!agent.inline || (!!agent.preset_id && agent.preset_id !== 'builtin:chat' && !agent.chat)
      const mode = isAgent ? 'agent' : 'chat'
      const agentId =
        agent.preset_id && agent.preset_id !== 'builtin:chat' ? String(agent.preset_id) : undefined
      const preset = agentId ? state.agents.find((a) => a.id === agentId) : undefined
      const agentName = preset?.spec.name
      const model =
        typeof agent.model === 'string' && agent.model
          ? agent.model
          : preset?.spec.model || undefined
      const runId = typeof body.key === 'string' && body.key ? body.key : `run-test-${nextId++}`
      const execId = `exec-${nextId++}`
      if (body.agent) {
        const selPath = `/branches/${id}/agent-selection`
        committedSelections.set(selPath, { run_id: runId, selection: body.agent, mode })
        if (mode === 'agent') lastAgentSelections.set(selPath, body.agent)
      }

      // Each conversation is a tree with one branch under the conversation's id.
      if (state.chatFail) {
        const history = histories.get(id) ?? []
        const userNo = nextId++
        const assistantNo = nextId++
        history.push(
          nativeUserRow(id, userNo, extractUserText(body.message), {
            parentNo: history.at(-1)?.no ?? 0,
            createdAt: timestamp,
            ...(body.client_id ? { clientId: body.client_id } : {}),
          }),
          nativeAssistantRow(id, assistantNo, '抱歉，发送消息时出现错误: upstream failed', {
            parentNo: userNo,
            createdAt: timestamp,
            model,
            mode,
          })
        )
        histories.set(id, history)
        pendingRuns.set(
          runId,
          `data: ${JSON.stringify({
            type: 'RUN_STARTED',
            threadId: treeId,
            sessionId: id,
            runId,
            execId,
            mode,
            ...(model ? { model } : {}),
          })}\n\ndata: {"type":"RUN_ERROR","code":"upstream_error","message":"upstream failed"}\n\n`
        )
        return route.fulfill({
          status: 202,
          json: { run: runId, exec: execId, tree: treeId, branch: id, queued: false },
        })
      }

      const reply = `Reply ${state.requests.length}`
      const history = histories.get(id) || []
      if (action !== 'regenerate' && action !== 'continue') {
        const userNo = nextId++
        history.push(
          nativeUserRow(id, userNo, extractUserText(body.message), {
            parentNo: history.at(-1)?.no ?? 0,
            createdAt: timestamp,
            ...(body.client_id ? { clientId: body.client_id } : {}),
          })
        )
      }
      const replyNo = nextId++
      const replyId = `reply-${replyNo}`
      history.push(
        nativeAssistantRow(id, replyNo, reply, {
          parentNo: history.at(-1)?.no ?? 0,
          createdAt: timestamp,
          id: replyId,
          model,
          mode,
          agent: agentId,
          agentName,
        })
      )
      histories.set(id, history)

      const events = [
        {
          type: 'RUN_STARTED',
          threadId: treeId,
          sessionId: id,
          runId,
          execId,
          mode,
          ...(model ? { model } : {}),
          ...(agentId ? { agentId, agentName } : {}),
        },
        { type: 'TEXT_MESSAGE_START', messageId: replyId, role: 'assistant' },
        { type: 'TEXT_MESSAGE_CONTENT', messageId: replyId, delta: reply },
        { type: 'TEXT_MESSAGE_END', messageId: replyId },
        { type: 'RUN_FINISHED', threadId: treeId, runId },
      ]
      pendingRuns.set(runId, events.map((e) => `data: ${JSON.stringify(e)}\n\n`).join(''))
      return route.fulfill({
        status: 202,
        json: { run: runId, exec: execId, tree: treeId, branch: id, queued: false },
      })
    }

    if (/^\/branches\/[^/]+\/agent-selection$/.test(path)) {
      const saved = selections.get(path)
      if (req.method() === 'GET') {
        const committed = committedSelections.get(path)
        if (committed) {
          const inactive = committed.mode === 'chat' ? lastAgentSelections.get(path) : undefined
          return route.fulfill({
            json: {
              from: 'run',
              version: 0,
              run_id: committed.run_id,
              selection: committed.selection,
              ...(inactive ? { inactive_agent: inactive } : {}),
            },
          })
        }
        return route.fulfill({ json: { from: 'legacy', version: 0 } })
      }
      if (req.method() === 'PUT') {
        const { selection, expected_version } = req.postDataJSON()
        if (expected_version !== (saved?.version ?? 0)) return route.fulfill({ status: 409 })
        const next = { version: expected_version + 1, selection }
        selections.set(path, next)
        return route.fulfill({ json: { from: 'branch', ...next } })
      }
    }

    if (req.method() === 'POST') {
      if (
        /^\/activity\/trees\/[^/]+\/ack$/.test(path) ||
        /^\/activity\/branches\/[^/]+\/(read|unread)$/.test(path)
      )
        return route.fulfill({ status: 204 })

      if (path === '/runs/stop' || /^\/branches\/[^/]+\/cancel$/.test(path)) {
        state.runGate?.release()
        return route.fulfill({ status: 204 })
      }

      if (path === '/cloud-space/files') return route.fulfill({ json: {} })
      if (path === '/files/presign-upload')
        return route.fulfill({ status: 503, json: { error: 'direct upload unavailable' } })
      if (path === '/files/upload')
        return route.fulfill({
          json: {
            s3_key: 'test/image.png',
            meta: { name: 'image.png', size: 68, content_type: 'image/png' },
          },
        })
    }
    if (req.method() !== 'GET') return respond(route)

    if (path === '/activity/list') return route.fulfill({ json: currentSnapshot() })
    if (/^\/branches\/[^/]+\/events$/.test(path)) {
      const runParam = url.searchParams.get('run')
      if (runParam && pendingRuns.has(runParam)) {
        const sseBody = pendingRuns.get(runParam)!
        pendingRuns.delete(runParam)
        return route.fulfill({ contentType: 'text/event-stream', body: sseBody })
      }
      return route.fulfill({ status: 404, json: { error: 'run not found' } })
    }
    if (/^\/trees\/[^/]+\/tasks$/.test(path)) return route.fulfill({ json: { tasks: [] } })
    if (/^\/trees\/[^/]+\/monitors$/.test(path)) return route.fulfill({ json: { monitors: [] } })
    if (/^\/branches\/[^/]+\/inbox$/.test(path)) return route.fulfill({ json: { items: [] } })
    if (/^\/branches\/[^/]+\/questions$/.test(path))
      return route.fulfill({ json: { questions: [] } })
    if (/^\/branches\/[^/]+\/environment$/.test(path))
      return route.fulfill({ json: { mounts: [] } })
    if (/^\/branches\/[^/]+\/files$/.test(path)) return route.fulfill({ json: { files: [] } })

    const leafMatch = path.match(/^\/branches\/([^/]+)\/leaf$/)
    if (leafMatch) return route.fulfill({ json: { branch_id: decodeURIComponent(leafMatch[1]!) } })

    const branchMsgs = path.match(/^\/branches\/([^/]+)\/messages$/)
    if (branchMsgs) {
      const id = decodeURIComponent(branchMsgs[1]!)
      return route.fulfill({
        json: branchMessages(
          id,
          `tree_${id}`,
          histories.get(id) || [],
          state.instructionsHashes[id]
        ),
      })
    }
    const treeMapMatch = path.match(/^\/trees\/([^/]+)\/map$/)
    if (treeMapMatch) {
      const rawId = decodeURIComponent(treeMapMatch[1]!)
      const branchId = rawId.replace(/^tree_/, '')
      return route.fulfill({
        json: treeMap(`tree_${branchId}`, branchId, histories.get(branchId) || []),
      })
    }
    const treeMsgs = path.match(/^\/trees\/([^/]+)\/messages$/)
    if (treeMsgs) {
      const rawId = decodeURIComponent(treeMsgs[1]!)
      const branchId = rawId.replace(/^tree_/, '')
      return route.fulfill({
        json: treeMessages(`tree_${branchId}`, branchId, histories.get(branchId) || []),
      })
    }

    if (path === '/cloud-space/files')
      return route.fulfill({
        json: {
          files: [
            {
              id: 'preview',
              name: 'preview.txt',
              path: 'preview.txt',
              is_dir: false,
              size: 6,
              content_type: 'text/plain',
              preview_kind: 'text',
              previewable: true,
              created_at: timestamp,
            },
          ],
          total: 1,
          limit: 50,
          offset: 0,
          current_path: '',
        },
      })
    if (path === '/cloud-space/files/preview/content')
      return route.fulfill({
        status: 206,
        headers: { 'content-type': 'text/plain', 'content-range': 'bytes 0-5/6' },
        body: 'hello\n',
      })
    if (path === '/cloud-space/files/preview/download-url')
      return route.fulfill({
        json: { url: '/api/cloud-space/files/preview/content', expires_in_seconds: 600 },
      })
    if (path === '/cloud-space/entries/preview/references')
      return route.fulfill({ json: { references: [] } })
    if (path === '/environments/terminal-container')
      return route.fulfill({
        json: {
          id: 'terminal-container',
          name: 'terminal',
          image: 'sandbox',
          state: 'running',
          status: 'Up',
          created: 1,
          work_dir: '/workspace',
          network_mode: 'none',
        },
      })
    if (path === '/environments/terminal-container/files')
      return route.fulfill({ json: { entries: [], current_path: '/' } })
    if (path === '/environments/terminal-container/previews')
      return route.fulfill({ json: { previews: [] } })
    if (path === '/environments')
      return route.fulfill({
        json: [
          {
            id: 'terminal-container',
            name: 'terminal',
            image: 'sandbox',
            state: 'running',
            status: 'Up',
            created: 1,
            work_dir: '/workspace',
            network_mode: 'none',
          },
        ],
      })

    if (path === '/models/removed-model/route-preview')
      return route.fulfill({
        status: 404,
        json: { code: 'not_found', message: 'model: not found' },
      })
    return respond(route)
  })
  await page.routeWebSocket(/\/api\/environments\/terminal-container\/terminal/, (ws) => {
    ws.send(JSON.stringify({ type: 'ready' }))
    ws.send(Buffer.from('ready\r\n$ '))
  })
  // histories is what the history reads serve. A spec that admits runs itself appends
  // its turns there, as the server stores them, because the client re-reads at run end.
  return Object.assign(state, { histories })
}

export async function installSettingsApi(page: Page) {
  const api = await installAgentApi(page)
  await page.route(/\/api\/(channels|models)\/presets/, (route) => route.fulfill({ json: [] }))
  await page.route('**/api/routing-policy', (route) =>
    route.fulfill({
      json: {
        sticky_ttl_sec: 300,
        slow_ttft_sec: 60,
        slow_ttft_auto: false,
        first_frame_timeout_sec: 300,
      },
    })
  )
  return api
}
