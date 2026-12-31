import { createServer, type IncomingMessage, type Server, type ServerResponse } from 'node:http'
import type { AddressInfo } from 'node:net'

export interface ScriptedToolCall {
  id: string
  name: string
  arguments: Record<string, unknown>
}

export interface UpstreamScript {
  chunks?: string[]
  httpError?: { status: number; message: string; type?: string }
  toolCalls?: ScriptedToolCall[]
  /** 0-based index of the chunk after which streaming pauses until released or aborted. */
  holdAfterChunk?: number
  beforeFinish?: Promise<void>
  finishReason?: string
}

export interface ScriptHandle {
  /** Resolves once the scripted hold point has been flushed and the stream is paused. */
  reached: Promise<void>
  /** Resumes a held stream so remaining chunks and the terminal frame are sent. */
  release: () => void
  /** Resolves when the upstream HTTP response finishes or the client disconnects. */
  closed: Promise<{ aborted: boolean }>
}

export interface RecordedMessage {
  role: string
  text: string
  images: string[]
}

export interface RecordedUpstreamRequest {
  index: number
  receivedAt: string
  method: string
  path: string
  model: string
  stream: boolean
  tools: string[]
  messages: RecordedMessage[]
  status: number
  chunksSent: string[]
  aborted: boolean
}

interface QueuedReply {
  script: UpstreamScript
  markReached: () => void
  gateReleased: Promise<void>
  releaseGate: () => void
  markClosed: (result: { aborted: boolean }) => void
}

interface WireMessage {
  role?: string
  content?: string | Array<{ text?: string; image_url?: { url: string } }>
}

interface WireChatRequest {
  model?: string
  stream?: boolean
  messages?: WireMessage[]
  tools?: Array<{ function: { name: string } }>
}

function extractMessageText(content: WireMessage['content']): string {
  if (typeof content === 'string') return content
  if (!Array.isArray(content)) return ''
  return content.map((part) => (typeof part.text === 'string' ? part.text : '')).join('')
}

function readJsonBody(req: IncomingMessage): Promise<string> {
  return new Promise((resolve, reject) => {
    const parts: Buffer[] = []
    req.on('data', (chunk: Buffer) => parts.push(chunk))
    req.on('end', () => resolve(Buffer.concat(parts).toString('utf8')))
    req.on('error', reject)
  })
}

function writeSseChunk(
  res: ServerResponse,
  model: string,
  delta: Record<string, unknown>,
  finishReason: string | null
): void {
  const payload = JSON.stringify({
    id: 'live-fake-upstream',
    object: 'chat.completion.chunk',
    created: 0,
    model,
    choices: [{ index: 0, delta, finish_reason: finishReason }],
  })
  res.write(`data: ${payload}\n\n`)
}

export class FakeUpstream {
  private readonly server: Server
  private readonly modelId: string
  private readonly queue: QueuedReply[] = []
  private readonly activeReleases = new Set<() => void>()
  private readonly recorded: RecordedUpstreamRequest[] = []
  private port = 0

  private constructor(modelId: string) {
    this.modelId = modelId
    this.server = createServer((req, res) => {
      void this.handleRequest(req, res)
    })
  }

  static async start(modelId: string): Promise<FakeUpstream> {
    const upstream = new FakeUpstream(modelId)
    await new Promise<void>((resolve, reject) => {
      upstream.server.once('error', reject)
      upstream.server.listen(0, '127.0.0.1', () => {
        upstream.server.off('error', reject)
        const addr = upstream.server.address() as AddressInfo | null
        if (!addr) {
          reject(new Error('fakeUpstream: failed to resolve listen address'))
          return
        }
        upstream.port = addr.port
        resolve()
      })
    })
    return upstream
  }

  get baseUrl(): string {
    return `http://127.0.0.1:${this.port}/v1`
  }

  // Let the browser check both chunks before completion can trigger a history reload.
  enqueueSplitReply(first: string, last: string) {
    let finish!: () => void
    const beforeFinish = new Promise<void>((resolve) => {
      finish = resolve
    })
    return { ...this.enqueue({ chunks: [first, last], holdAfterChunk: 0, beforeFinish }), finish }
  }

  enqueue(script: UpstreamScript): ScriptHandle {
    let markReached!: () => void
    const reached = new Promise<void>((resolve) => {
      markReached = resolve
    })
    let releaseGate!: () => void
    const gateReleased = new Promise<void>((resolve) => {
      releaseGate = resolve
    })
    let markClosed!: (result: { aborted: boolean }) => void
    const closed = new Promise<{ aborted: boolean }>((resolve) => {
      markClosed = resolve
    })
    this.queue.push({ script, markReached, gateReleased, releaseGate, markClosed })
    return {
      reached,
      release: releaseGate,
      closed,
    }
  }

  requests(): RecordedUpstreamRequest[] {
    return this.recorded.map((entry) => ({
      ...entry,
      tools: [...entry.tools],
      messages: entry.messages.map((m) => ({ ...m, images: [...m.images] })),
      chunksSent: [...entry.chunksSent],
    }))
  }

  async close(): Promise<void> {
    for (const release of this.activeReleases) {
      release()
    }
    this.activeReleases.clear()
    for (const pending of this.queue) {
      pending.releaseGate()
    }
    this.queue.length = 0
    this.server.closeAllConnections()
    await new Promise<void>((resolve) => {
      this.server.close(() => resolve())
    })
  }

  private async handleRequest(req: IncomingMessage, res: ServerResponse): Promise<void> {
    const method = req.method ?? 'GET'
    const urlPath = new URL(req.url ?? '/', 'http://127.0.0.1').pathname

    if (method === 'GET' && urlPath.endsWith('/models')) {
      res.writeHead(200, { 'Content-Type': 'application/json' })
      res.end(
        JSON.stringify({
          object: 'list',
          data: [{ id: this.modelId, object: 'model', owned_by: 'live-e2e' }],
        })
      )
      return
    }

    if (method === 'POST' && urlPath.endsWith('/chat/completions')) {
      await this.handleChatCompletion(req, res, urlPath)
      return
    }

    res.writeHead(404, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify({ error: { message: `unexpected path ${method} ${urlPath}` } }))
  }

  private async handleChatCompletion(
    req: IncomingMessage,
    res: ServerResponse,
    urlPath: string
  ): Promise<void> {
    let parsed: WireChatRequest
    try {
      const raw = await readJsonBody(req)
      parsed = JSON.parse(raw) as WireChatRequest
    } catch (error) {
      res.writeHead(400, { 'Content-Type': 'application/json' })
      res.end(JSON.stringify({ error: { message: `invalid JSON body: ${String(error)}` } }))
      return
    }

    const next = this.queue.shift()
    const messages: RecordedMessage[] = (parsed.messages ?? []).map((m) => ({
      role: m.role ?? 'unknown',
      text: extractMessageText(m.content),
      images: Array.isArray(m.content)
        ? m.content.flatMap((part) => (part.image_url ? [part.image_url.url] : []))
        : [],
    }))

    const record: RecordedUpstreamRequest = {
      index: this.recorded.length + 1,
      receivedAt: new Date().toISOString(),
      method: 'POST',
      path: urlPath,
      model: parsed.model ?? '',
      stream: Boolean(parsed.stream),
      tools: (parsed.tools ?? []).map((tool) => tool.function.name),
      messages,
      status: next?.script.httpError?.status ?? (next ? 200 : 500),
      chunksSent: [],
      aborted: false,
    }
    this.recorded.push(record)

    if (!next) {
      res.writeHead(500, { 'Content-Type': 'application/json' })
      res.end(
        JSON.stringify({
          error: { message: `fakeUpstream: no scripted reply queued for request #${record.index}` },
        })
      )
      return
    }

    if (next.script.httpError) {
      const { status, message, type } = next.script.httpError
      res.writeHead(status, { 'Content-Type': 'application/json' })
      res.end(JSON.stringify({ error: { message, type: type ?? 'server_error' } }))
      next.markReached()
      next.markClosed({ aborted: false })
      return
    }

    let aborted = false
    let notifyAborted!: () => void
    const clientAborted = new Promise<void>((resolve) => {
      notifyAborted = resolve
    })
    const onClose = () => {
      if (!res.writableEnded) {
        aborted = true
        notifyAborted()
      }
    }
    res.once('close', onClose)
    this.activeReleases.add(next.releaseGate)

    try {
      res.writeHead(200, {
        'Content-Type': 'text/event-stream',
        'Cache-Control': 'no-cache',
        Connection: 'keep-alive',
      })
      res.flushHeaders()

      writeSseChunk(res, this.modelId, { role: 'assistant', content: '' }, null)

      if (next.script.toolCalls && next.script.toolCalls.length > 0) {
        next.script.toolCalls.forEach((tc, idx) => {
          writeSseChunk(
            res,
            this.modelId,
            {
              tool_calls: [
                {
                  index: idx,
                  id: tc.id,
                  type: 'function',
                  function: { name: tc.name, arguments: JSON.stringify(tc.arguments) },
                },
              ],
            },
            null
          )
        })
        writeSseChunk(res, this.modelId, {}, 'tool_calls')
        const toolUsagePayload = JSON.stringify({
          id: 'live-fake-upstream',
          object: 'chat.completion.chunk',
          created: 0,
          model: this.modelId,
          choices: [],
          usage: { prompt_tokens: 18, completion_tokens: 12, total_tokens: 30 },
        })
        res.write(`data: ${toolUsagePayload}\n\n`)
        res.write('data: [DONE]\n\n')
        res.end()
        next.markReached()
        next.markClosed({ aborted: false })
        return
      }

      const chunks = next.script.chunks ?? []
      for (let i = 0; i < chunks.length; i += 1) {
        if (aborted || res.destroyed) {
          record.aborted = true
          next.markClosed({ aborted: true })
          return
        }
        const chunk = chunks[i] ?? ''
        record.chunksSent.push(chunk)
        writeSseChunk(res, this.modelId, { content: chunk }, null)

        if (next.script.holdAfterChunk === i) {
          next.markReached()
          await Promise.race([next.gateReleased, clientAborted])
        }
      }

      if (next.script.beforeFinish && !aborted) {
        await Promise.race([next.script.beforeFinish, clientAborted])
      }
      if (aborted || res.destroyed) {
        record.aborted = true
        next.markClosed({ aborted: true })
        return
      }
      writeSseChunk(res, this.modelId, {}, next.script.finishReason ?? 'stop')
      const usagePayload = JSON.stringify({
        id: 'live-fake-upstream',
        object: 'chat.completion.chunk',
        created: 0,
        model: this.modelId,
        choices: [],
        usage: { prompt_tokens: 12, completion_tokens: 16, total_tokens: 28 },
      })
      res.write(`data: ${usagePayload}\n\n`)
      res.write('data: [DONE]\n\n')
      res.end()
      next.markClosed({ aborted: false })
    } finally {
      this.activeReleases.delete(next.releaseGate)
      res.off('close', onClose)
    }
  }
}
