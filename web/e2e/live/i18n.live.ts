import { spawn, type ChildProcess } from 'node:child_process'
import { generateKeyPairSync, sign as cryptoSign } from 'node:crypto'
import {
  createWriteStream,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs'
import {
  createServer as createHttpServer,
  request as httpRequest,
  type IncomingMessage,
  type Server as HttpServer,
  type ServerResponse,
} from 'node:http'
import { createServer as createTcpServer, type AddressInfo } from 'node:net'
import { tmpdir } from 'node:os'
import path from 'node:path'
import type { Browser, BrowserContext, Page } from '@playwright/test'
import { appendLiveSummary, expect, test } from './fixtures'
import {
  LIVE_MODEL_ID,
  LIVE_MODEL_NAME,
  LIVE_UPSTREAM_ID,
  LiveServer,
  resolveFrontendDir,
  resolveServerBinary,
} from './serverHarness'

const SCREENSHOT_DIR = process.env.LIVE_I18N_SCREENSHOT_DIR ?? ''

async function snap(page: Page, name: string): Promise<void> {
  if (!SCREENSHOT_DIR) return
  mkdirSync(SCREENSHOT_DIR, { recursive: true })
  await page.screenshot({
    path: path.join(SCREENSHOT_DIR, name),
    fullPage: false,
    animations: 'disabled',
  })
}

const RAW_I18N_KEY_RE =
  /\b(?:login|nav|layout|workspace|files|preview|spacePicker|deliverable|chat|chatUi|session|settings|env|devices|tools|common|auth|forbidden|notFound)\.[a-z][a-zA-Z0-9_.-]+\b/g
const CJK_RE = /[\u4e00-\u9fff\u3000-\u303f\uff00-\uffef]/g

async function assertCleanLocaleUI(
  page: Page,
  expectedLang: 'en' | 'zh-CN',
  options?: { allowedCjk?: string[] }
): Promise<void> {
  await expect.poll(() => page.evaluate(() => document.documentElement.lang)).toBe(expectedLang)

  const bodyText = await page.evaluate(() => document.body.innerText ?? '')
  const rawKeys = bodyText.match(RAW_I18N_KEY_RE) ?? []
  expect(rawKeys, `Raw i18n keys found on ${page.url()}: ${rawKeys.join(', ')}`).toEqual([])

  if (expectedLang === 'en') {
    let scrubbed = bodyText
    const allowed = ['简体中文', '中文', ...(options?.allowedCjk ?? [])]
    for (const token of allowed) {
      scrubbed = scrubbed.split(token).join('')
    }
    const cjkMatches = scrubbed.match(CJK_RE) ?? []
    if (cjkMatches.length > 0) {
      const lines = scrubbed
        .split('\n')
        .map((line) => line.trim())
        .filter((line) => CJK_RE.test(line))
        .slice(0, 10)
      expect(
        lines,
        `Unexpected CJK text in en mode on ${page.url()}:\n${lines.join('\n')}`
      ).toEqual([])
    }
  }
}

async function allocatePort(): Promise<number> {
  return await new Promise<number>((resolve, reject) => {
    const srv = createTcpServer()
    srv.once('error', reject)
    srv.listen(0, '127.0.0.1', () => {
      const addr = srv.address() as AddressInfo | null
      srv.close((err) => {
        if (err) reject(err)
        else if (!addr) reject(new Error('failed to allocate loopback port'))
        else resolve(addr.port)
      })
    })
  })
}

async function openLocalizedContext(
  browser: Browser,
  locale: 'en-US' | 'zh-CN',
  initScript?: string
): Promise<{ context: BrowserContext; page: Page }> {
  const context = await browser.newContext({
    locale,
    serviceWorkers: 'block',
    viewport: { width: 1280, height: 800 },
  })
  if (initScript) {
    await context.addInitScript(initScript)
  }
  const page = await context.newPage()
  return { context, page }
}

// ---------------------------------------------------------------------------
// Enhanced real OpenAI-compatible HTTP upstream (streaming text, real tool
// calls, held mid-stream chunks for stop, and real HTTP 429/500 responses).
// ---------------------------------------------------------------------------
interface ScriptedToolCall {
  id: string
  name: string
  arguments: Record<string, unknown>
}

interface RichUpstreamScript {
  httpError?: { status: number; message: string; type?: string }
  chunks?: string[]
  toolCalls?: ScriptedToolCall[]
  holdAfterChunk?: number
}

interface RichHandle {
  reached: Promise<void>
  release: () => void
  closed: Promise<{ aborted: boolean }>
}

interface RecordedReq {
  index: number
  model: string
  tools: string[]
  messages: Array<{ role: string; text: string }>
  status: number
  aborted: boolean
}

function readBody(req: IncomingMessage): Promise<string> {
  return new Promise((resolve, reject) => {
    const bufs: Buffer[] = []
    req.on('data', (c: Buffer) => bufs.push(c))
    req.on('end', () => resolve(Buffer.concat(bufs).toString('utf8')))
    req.on('error', reject)
  })
}

function writeChunk(
  res: ServerResponse,
  model: string,
  delta: Record<string, unknown>,
  finishReason: string | null
): void {
  const payload = JSON.stringify({
    id: 'live-i18n-upstream',
    object: 'chat.completion.chunk',
    created: 0,
    model,
    choices: [{ index: 0, delta, finish_reason: finishReason }],
  })
  res.write(`data: ${payload}\n\n`)
}

class RichFakeUpstream {
  private readonly server: HttpServer
  private readonly modelId: string
  private readonly queue: Array<{
    script: RichUpstreamScript
    markReached: () => void
    gateReleased: Promise<void>
    releaseGate: () => void
    markClosed: (r: { aborted: boolean }) => void
  }> = []
  private readonly recorded: RecordedReq[] = []
  private port = 0

  private constructor(modelId: string) {
    this.modelId = modelId
    this.server = createHttpServer((req, res) => {
      void this.handle(req, res)
    })
  }

  static async start(modelId: string): Promise<RichFakeUpstream> {
    const u = new RichFakeUpstream(modelId)
    await new Promise<void>((resolve, reject) => {
      u.server.once('error', reject)
      u.server.listen(0, '127.0.0.1', () => {
        u.server.off('error', reject)
        const addr = u.server.address() as AddressInfo | null
        if (!addr) reject(new Error('RichFakeUpstream: no listen addr'))
        else {
          u.port = addr.port
          resolve()
        }
      })
    })
    return u
  }

  get baseUrl(): string {
    return `http://127.0.0.1:${this.port}/v1`
  }

  enqueue(script: RichUpstreamScript): RichHandle {
    let markReached!: () => void
    const reached = new Promise<void>((r) => {
      markReached = r
    })
    let releaseGate!: () => void
    const gateReleased = new Promise<void>((r) => {
      releaseGate = r
    })
    let markClosed!: (res: { aborted: boolean }) => void
    const closed = new Promise<{ aborted: boolean }>((r) => {
      markClosed = r
    })
    this.queue.push({ script, markReached, gateReleased, releaseGate, markClosed })
    return { reached, release: releaseGate, closed }
  }

  requests(): RecordedReq[] {
    return [...this.recorded]
  }

  async close(): Promise<void> {
    for (const item of this.queue) item.releaseGate()
    this.queue.length = 0
    this.server.closeAllConnections()
    await new Promise<void>((r) => this.server.close(() => r()))
  }

  private async handle(req: IncomingMessage, res: ServerResponse): Promise<void> {
    const method = req.method ?? 'GET'
    const urlPath = new URL(req.url ?? '/', 'http://127.0.0.1').pathname

    if (method === 'GET' && urlPath.endsWith('/models')) {
      res.writeHead(200, { 'Content-Type': 'application/json' })
      res.end(
        JSON.stringify({
          object: 'list',
          data: [{ id: this.modelId, object: 'model', owned_by: 'live-i18n' }],
        })
      )
      return
    }

    if (method !== 'POST' || !urlPath.endsWith('/chat/completions')) {
      res.writeHead(404, { 'Content-Type': 'application/json' })
      res.end(JSON.stringify({ error: { message: `unexpected ${method} ${urlPath}` } }))
      return
    }

    const raw = await readBody(req)
    const parsed = JSON.parse(raw) as {
      model?: string
      tools?: Array<{ function?: { name?: string } }>
      messages?: Array<{ role?: string; content?: unknown }>
    }
    const next = this.queue.shift()
    const record: RecordedReq = {
      index: this.recorded.length + 1,
      model: parsed.model ?? '',
      tools: (parsed.tools ?? []).map((t) => t.function?.name ?? '').filter(Boolean),
      messages: (parsed.messages ?? []).map((m) => ({
        role: m.role ?? 'unknown',
        text:
          typeof m.content === 'string'
            ? m.content
            : Array.isArray(m.content)
              ? m.content
                  .map((p) =>
                    typeof (p as { text?: string }).text === 'string'
                      ? (p as { text: string }).text
                      : ''
                  )
                  .join('')
              : '',
      })),
      status: next?.script.httpError?.status ?? (next ? 200 : 500),
      aborted: false,
    }
    this.recorded.push(record)

    if (!next) {
      res.writeHead(500, { 'Content-Type': 'application/json' })
      res.end(JSON.stringify({ error: { message: 'no scripted upstream reply queued' } }))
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
    const clientAborted = new Promise<void>((r) => {
      notifyAborted = r
    })
    res.once('close', () => {
      if (!res.writableEnded) {
        aborted = true
        notifyAborted()
      }
    })

    res.writeHead(200, {
      'Content-Type': 'text/event-stream',
      'Cache-Control': 'no-cache',
      Connection: 'keep-alive',
    })
    res.flushHeaders()
    writeChunk(res, this.modelId, { role: 'assistant', content: '' }, null)

    if (next.script.toolCalls && next.script.toolCalls.length > 0) {
      next.script.toolCalls.forEach((tc, idx) => {
        writeChunk(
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
      writeChunk(res, this.modelId, {}, 'tool_calls')
      res.write(
        `data: ${JSON.stringify({
          id: 'live-i18n-upstream',
          object: 'chat.completion.chunk',
          created: 0,
          model: this.modelId,
          choices: [],
          usage: { prompt_tokens: 18, completion_tokens: 12, total_tokens: 30 },
        })}\n\n`
      )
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
      writeChunk(res, this.modelId, { content: chunks[i] ?? '' }, null)
      if (next.script.holdAfterChunk === i) {
        next.markReached()
        await Promise.race([next.gateReleased, clientAborted])
      }
    }

    if (aborted || res.destroyed) {
      record.aborted = true
      next.markClosed({ aborted: true })
      return
    }

    writeChunk(res, this.modelId, {}, 'stop')
    res.write(
      `data: ${JSON.stringify({
        id: 'live-i18n-upstream',
        object: 'chat.completion.chunk',
        created: 0,
        model: this.modelId,
        choices: [],
        usage: { prompt_tokens: 20, completion_tokens: 25, total_tokens: 45 },
      })}\n\n`
    )
    res.write('data: [DONE]\n\n')
    res.end()
    next.markClosed({ aborted: false })
  }
}

// ---------------------------------------------------------------------------
// Dedicated real cmd/server with builtin password authentication enabled.
// ---------------------------------------------------------------------------
interface AuthServerHandle {
  baseUrl: string
  stop: () => Promise<void>
  readLog: () => string
}

async function startBuiltinAuthServer(options: {
  binaryPath: string
  frontendDir: string
  upstreamBaseUrl: string
  password: string
}): Promise<AuthServerHandle> {
  const workDir = mkdtempSync(path.join(tmpdir(), 'mochy-live-auth-'))
  const stateDir = path.join(workDir, 'state')
  const storeDir = path.join(workDir, 'store')
  mkdirSync(stateDir, { recursive: true })
  mkdirSync(storeDir, { recursive: true })

  const port = await allocatePort()
  const listenAddr = `127.0.0.1:${port}`
  const baseUrl = `http://${listenAddr}`
  const deployPath = path.join(workDir, 'deploy.json')
  writeFileSync(
    deployPath,
    JSON.stringify(
      {
        eino: {
          default_model: LIVE_MODEL_ID,
          default_models: [{ id: LIVE_MODEL_ID, name: LIVE_MODEL_NAME, context_window: 128000 }],
          channels: [
            {
              id: 'live-auth-e2e',
              name: 'live-auth-e2e',
              format: 'openai',
              base_url: options.upstreamBaseUrl,
              api_key: 'x',
              models: [{ id: LIVE_MODEL_ID, api_model_id: LIVE_UPSTREAM_ID }],
            },
          ],
        },
        server: { base_url: baseUrl },
        auth: { frontend_url: baseUrl, cookie_secure: false },
        titles: { enabled: false },
      },
      null,
      2
    ),
    { mode: 0o600 }
  )

  const logPath = path.join(workDir, 'server.log')
  const logStream = createWriteStream(logPath, { flags: 'a' })
  const env: NodeJS.ProcessEnv = {}
  for (const [k, v] of Object.entries(process.env)) {
    if (v === undefined) continue
    if (k.toLowerCase().endsWith('_proxy')) continue
    if (
      k.startsWith('MOCHY_') ||
      k.startsWith('OIDC_') ||
      k.startsWith('WEB_') ||
      k.startsWith('MACHINES_') ||
      k.startsWith('RUNNER_')
    ) {
      continue
    }
    env[k] = v
  }
  env.MOCHY_PASSWORD = options.password

  const child: ChildProcess = spawn(
    options.binaryPath,
    [
      '--form=single',
      '--dsn',
      `sqlite:${storeDir}`,
      '--state-dir',
      stateDir,
      '--listen',
      listenAddr,
      '--deploy-config',
      deployPath,
      '--frontend-dir',
      options.frontendDir,
      '--drain-probe-delay=0s',
      '--drain-grace=2s',
    ],
    { cwd: workDir, env, stdio: ['ignore', 'pipe', 'pipe'] }
  )
  child.stdout?.pipe(logStream, { end: false })
  child.stderr?.pipe(logStream, { end: false })

  const deadline = Date.now() + 30_000
  let ready = false
  while (Date.now() < deadline) {
    if (child.exitCode !== null) {
      const log = existsSync(logPath) ? readFileSync(logPath, 'utf8') : ''
      rmSync(workDir, { recursive: true, force: true })
      throw new Error(`builtin-auth server exited early (${child.exitCode}):\n${log}`)
    }
    try {
      const res = await fetch(`${baseUrl}/api/health`, { signal: AbortSignal.timeout(1500) })
      if (res.status === 200) {
        ready = true
        break
      }
    } catch {
      // Waiting for listener.
    }
    await new Promise((r) => setTimeout(r, 100))
  }
  if (!ready) {
    child.kill('SIGKILL')
    const log = existsSync(logPath) ? readFileSync(logPath, 'utf8') : ''
    rmSync(workDir, { recursive: true, force: true })
    throw new Error(`builtin-auth server did not become healthy:\n${log}`)
  }

  return {
    baseUrl,
    readLog: () => (existsSync(logPath) ? readFileSync(logPath, 'utf8') : ''),
    stop: async () => {
      if (child.exitCode === null && child.signalCode === null) {
        child.kill('SIGTERM')
        await Promise.race([
          new Promise<void>((r) => child.once('exit', () => r())),
          new Promise<void>((r) => setTimeout(r, 8000)),
        ])
        if (child.exitCode === null) child.kill('SIGKILL')
      }
      await new Promise<void>((r) => logStream.end(() => r()))
      rmSync(workDir, { recursive: true, force: true })
    },
  }
}

// ---------------------------------------------------------------------------
// Real Ed25519 paired machine over /api/machine/v1/pair/* + /api/machine/ws
// for live Preview Proxy testing against real cmd/server.
// ---------------------------------------------------------------------------
function pairSigningBytes(pairId: string, action: string): Buffer {
  const parts = [Buffer.from('mochy-pair-v1', 'utf8')]
  for (const seg of [pairId, action]) {
    const segBuf = Buffer.from(seg, 'utf8')
    parts.push(Buffer.from(`\x00${segBuf.length}:`, 'utf8'), segBuf)
  }
  return Buffer.concat(parts)
}

function helloSigningBytes(nonce: Buffer, machineId: string, major: number, minor: number): Buffer {
  const ctx = Buffer.from('mochy-machine-hello-v1', 'utf8')
  const idBuf = Buffer.from(machineId, 'utf8')
  const out = Buffer.alloc(ctx.length + 4 + nonce.length + 4 + idBuf.length + 4)
  let off = 0
  ctx.copy(out, off)
  off += ctx.length
  out.writeUInt32BE(nonce.length, off)
  off += 4
  nonce.copy(out, off)
  off += nonce.length
  out.writeUInt32BE(idBuf.length, off)
  off += 4
  idBuf.copy(out, off)
  off += idBuf.length
  out.writeUInt16BE(major, off)
  off += 2
  out.writeUInt16BE(minor, off)
  return out
}

async function pairAndConnectPreviewMachine(
  baseUrl: string,
  cookieHeader: string
): Promise<{
  machineId: string
  close: () => Promise<void>
}> {
  const { publicKey, privateKey } = generateKeyPairSync('ed25519')
  const spki = publicKey.export({ type: 'spki', format: 'der' })
  const rawPub = spki.subarray(spki.length - 32)

  const startRes = await fetch(`${baseUrl}/api/machine/v1/pair/start`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      public_key: rawPub.toString('base64'),
      hostname: 'live-preview-host',
      os: 'darwin',
      arch: 'arm64',
      client_version: 'live-test',
    }),
  })
  if (startRes.status !== 200) {
    throw new Error(`pair/start failed: ${startRes.status} ${await startRes.text()}`)
  }
  const started = (await startRes.json()) as { pair_id: string; code: string }

  const confirmRes = await fetch(`${baseUrl}/api/machines/pair/confirm`, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      ...(cookieHeader ? { Cookie: cookieHeader } : {}),
    },
    body: JSON.stringify({ code: started.code, name: 'live-preview-host' }),
  })
  if (confirmRes.status !== 200) {
    throw new Error(`pair/confirm failed: ${confirmRes.status} ${await confirmRes.text()}`)
  }

  const finSig = cryptoSign(null, pairSigningBytes(started.pair_id, 'finalize'), privateKey)
  const finRes = await fetch(`${baseUrl}/api/machine/v1/pair/finalize`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ pair_id: started.pair_id, sig: finSig.toString('base64') }),
  })
  if (finRes.status !== 200) {
    throw new Error(`pair/finalize failed: ${finRes.status} ${await finRes.text()}`)
  }
  const finalized = (await finRes.json()) as { machine_id: string }

  const wsUrl = baseUrl.replace(/^http/, 'ws') + '/api/machine/ws'
  const ws = new WebSocket(wsUrl)
  await new Promise<void>((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('machine ws handshake timed out')), 10_000)
    ws.addEventListener('error', (ev) => {
      clearTimeout(timer)
      reject(new Error(`machine ws error: ${String(ev)}`))
    })
    ws.addEventListener('message', (ev) => {
      const frame = JSON.parse(String(ev.data)) as {
        t: string
        challenge?: {
          nonce: string
          min: { major: number; minor: number }
          max: { major: number; minor: number }
        }
        welcome?: { epoch: string }
        close?: { code: string; reason?: string }
      }
      if (frame.t === 'challenge' && frame.challenge) {
        const nonce = Buffer.from(frame.challenge.nonce, 'base64')
        const ver = frame.challenge.max
        const sig = cryptoSign(
          null,
          helloSigningBytes(nonce, finalized.machine_id, ver.major, ver.minor),
          privateKey
        )
        ws.send(
          JSON.stringify({
            v: ver,
            t: 'hello',
            hello: {
              machine_id: finalized.machine_id,
              version: ver,
              caps: {
                exec: true,
                fs: true,
                process: true,
                httprelay: true,
                preview: true,
                os: 'darwin',
                arch: 'arm64',
              },
              meta: {
                hostname: 'live-preview-host',
                os: 'darwin',
                arch: 'arm64',
                daemon_version: 'live-test',
                workdir: '/tmp',
              },
              sig: sig.toString('base64'),
            },
          })
        )
      } else if (frame.t === 'welcome') {
        clearTimeout(timer)
        resolve()
      } else if (frame.t === 'close') {
        clearTimeout(timer)
        reject(new Error(`machine ws closed during handshake: ${JSON.stringify(frame.close)}`))
      }
    })
  })

  return {
    machineId: finalized.machine_id,
    close: async () => {
      if (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING) {
        ws.close()
      }
    },
  }
}

interface RawHttpResult {
  status: number
  headers: Record<string, string | string[] | undefined>
  body: string
}

async function rawHttp(options: {
  port: number
  hostHeader: string
  method: string
  path: string
  headers?: Record<string, string>
}): Promise<RawHttpResult> {
  return await new Promise<RawHttpResult>((resolve, reject) => {
    const req = httpRequest(
      {
        hostname: '127.0.0.1',
        port: options.port,
        method: options.method,
        path: options.path,
        headers: {
          Host: options.hostHeader,
          ...(options.headers ?? {}),
        },
      },
      (res) => {
        const chunks: Buffer[] = []
        res.on('data', (c: Buffer) => chunks.push(c))
        res.on('end', () => {
          resolve({
            status: res.statusCode ?? 0,
            headers: res.headers,
            body: Buffer.concat(chunks).toString('utf8'),
          })
        })
      }
    )
    req.on('error', reject)
    req.end()
  })
}

async function switchDisplayLanguage(
  page: Page,
  targetLabel: 'English' | '简体中文' | 'System' | '跟随系统'
): Promise<void> {
  const displayBtn = page.getByRole('button', { name: /^(Display|显示)$/, exact: true })
  if (!(await displayBtn.isVisible())) {
    const settingsBtn = page.getByRole('button', { name: /^(Settings|设置)$/, exact: true })
    await settingsBtn.click()
  }
  await displayBtn.click()
  const langGroup = page.getByRole('radiogroup', { name: /^(Language|语言)$/ })
  await expect(langGroup).toBeVisible()
  await langGroup.getByRole('radio', { name: targetLabel, exact: true }).click()
}

// ===========================================================================
// 1. Real Builtin Password Auth Flow & Pre-Paint <html lang>
// ===========================================================================
test('builtin password auth: en-US login, 401 alert, live language toggle, pre-paint lang, and logout locale persistence', async ({
  browser,
}, testInfo) => {
  test.setTimeout(90_000)
  const { binaryPath, ownedDir } = resolveServerBinary()
  const frontendDir = resolveFrontendDir()
  const upstream = await RichFakeUpstream.start(LIVE_UPSTREAM_ID)
  const password = 'live-i18n-password-2026'
  const authServer = await startBuiltinAuthServer({
    binaryPath,
    frontendDir,
    upstreamBaseUrl: upstream.baseUrl,
    password,
  })

  const pageErrors: string[] = []
  let realApiCount = 0
  const prePaintLangScript = `
    window.__capturedLangs = [];
    window.__capturedLangs.push({ stage: 'initScript', lang: document.documentElement ? document.documentElement.lang : '' });
    document.addEventListener('DOMContentLoaded', function () {
      window.__capturedLangs.push({ stage: 'DOMContentLoaded', lang: document.documentElement.lang });
    });
  `
  const { context, page } = await openLocalizedContext(browser, 'en-US', prePaintLangScript)
  page.on('pageerror', (e) => pageErrors.push(e.message))
  page.on('response', (response) => {
    const url = new URL(response.url())
    if (
      url.origin === authServer.baseUrl &&
      (url.pathname === '/api' || url.pathname.startsWith('/api/'))
    ) {
      realApiCount += 1
    }
  })

  try {
    // 1) en-US context lands on /login in English.
    await page.goto(`${authServer.baseUrl}/chat`)
    await expect(page).toHaveURL(/\/login/)
    await expect(page.getByRole('heading', { name: 'Sign in to Mochy' })).toBeVisible()
    await expect(page.getByPlaceholder('Access password')).toBeVisible()
    await expect(page.getByRole('button', { name: 'Sign in' })).toBeVisible()
    await assertCleanLocaleUI(page, 'en')

    // 2) Wrong password triggers real 401 -> English alert.
    const wrongRespPromise = page.waitForResponse(
      (r) => r.url().includes('/api/auth/login') && r.request().method() === 'POST'
    )
    await page.getByPlaceholder('Access password').fill('wrong-pass-000')
    await page.getByRole('button', { name: 'Sign in' }).click()
    const wrongResp = await wrongRespPromise
    expect(wrongResp.status()).toBe(401)
    await expect(page.getByRole('alert')).toHaveText('Incorrect password. Please try again.')
    await assertCleanLocaleUI(page, 'en')
    await snap(page, '01-login-en-error.png')

    // 3) Corner 中文 / EN toggle switches alert & headings live without reload.
    const langSwitch = page.getByTestId('login-language-switch')
    await langSwitch.getByRole('button', { name: '中文' }).click()
    await expect(page.getByRole('heading', { name: '登录 Mochy' })).toBeVisible()
    await expect(page.getByRole('alert')).toHaveText('密码不正确，请重试')
    await expect(page.getByRole('button', { name: '登录' })).toBeVisible()
    await assertCleanLocaleUI(page, 'zh-CN')
    await snap(page, '02-login-zh-live-toggle.png')

    // 4) Correct password login succeeds -> lands on /chat in zh-CN.
    const okRespPromise = page.waitForResponse(
      (r) => r.url().includes('/api/auth/login') && r.request().method() === 'POST'
    )
    await page.getByPlaceholder('访问密码').fill(password)
    await page.getByRole('button', { name: '登录' }).click()
    const okResp = await okRespPromise
    expect(okResp.status()).toBe(200)
    await expect(page).toHaveURL(/\/chat/)
    await expect(page.getByRole('textbox', { name: '消息' })).toBeVisible()
    await assertCleanLocaleUI(page, 'zh-CN')

    // 5) Hard reload preserves <html lang="zh-CN"> BEFORE first paint (inline head script).
    await page.reload({ waitUntil: 'domcontentloaded' })
    const captured = await page.evaluate(
      () =>
        (window as unknown as { __capturedLangs: Array<{ stage: string; lang: string }> })
          .__capturedLangs
    )
    const dclEntry = captured.find((c) => c.stage === 'DOMContentLoaded')
    expect(dclEntry?.lang).toBe('zh-CN')
    await expect(page.getByRole('textbox', { name: '消息' })).toBeVisible()
    await assertCleanLocaleUI(page, 'zh-CN')

    // 6) Switch language to English in Settings -> Display, then Sign out -> device locale 'en' preserved!
    await switchDisplayLanguage(page, 'English')
    await assertCleanLocaleUI(page, 'en')
    await page.getByRole('button', { name: /Owner/ }).click()
    await page.getByRole('button', { name: 'Sign out' }).click()
    await expect(page).toHaveURL(/\/login/)
    await expect(page.getByRole('heading', { name: 'Sign in to Mochy' })).toBeVisible()
    const storedLocale = await page.evaluate(() =>
      window.localStorage.getItem('eino_flow_ui:v1:locale')
    )
    expect(storedLocale).toBe('en')
    await assertCleanLocaleUI(page, 'en')

    // 7) Log back in while in English -> /chat stays in English.
    await page.getByPlaceholder('Access password').fill(password)
    await page.getByRole('button', { name: 'Sign in' }).click()
    await expect(page).toHaveURL(/\/chat/)
    await expect(page.getByRole('textbox', { name: 'Message' })).toBeVisible()
    await assertCleanLocaleUI(page, 'en')

    expect(pageErrors).toEqual([])
    expect(authServer.readLog()).not.toContain('WARNING: DATA RACE')
    appendLiveSummary({
      title: testInfo.title,
      file: path.relative(path.resolve(import.meta.dirname), testInfo.file).replaceAll('\\', '/'),
      project: testInfo.project.name,
      status: 'passed',
      realApiCount,
      upstreamRequestCount: 0,
      upstreamPrompts: [],
    })
  } finally {
    await context.close()
    await authServer.stop()
    await upstream.close()
    if (ownedDir) rmSync(ownedDir, { recursive: true, force: true })
  }
})

// ===========================================================================
// 2. Real Streaming Chat, Tools, Fork, Edit, Stop, Upstream Failure Banner
//    & Live Language Switching (en -> zh-CN -> system)
// ===========================================================================
test('chat live i18n: streaming markdown, real tool call, fork/edit, stop, upstream failure banner, and live locale switching', async ({
  browser,
}, testInfo) => {
  test.setTimeout(120_000)
  const { binaryPath, ownedDir } = resolveServerBinary()
  const frontendDir = resolveFrontendDir()
  const upstream = await RichFakeUpstream.start(LIVE_UPSTREAM_ID)
  const server = await LiveServer.start({
    binaryPath,
    frontendDir,
    upstreamBaseUrl: upstream.baseUrl,
  })
  const pageErrors: string[] = []
  let realApiCount = 0
  const { context, page } = await openLocalizedContext(browser, 'en-US')
  page.on('pageerror', (e) => pageErrors.push(e.message))
  page.on('response', (response) => {
    const url = new URL(response.url())
    if (
      url.origin === server.baseUrl &&
      (url.pathname === '/api' || url.pathname.startsWith('/api/'))
    ) {
      realApiCount += 1
    }
  })

  try {
    await page.goto(`${server.baseUrl}/chat`)
    const composer = page.getByRole('textbox', { name: 'Message' })
    await expect(composer).toBeVisible()
    await assertCleanLocaleUI(page, 'en')

    // 1) Turn 1: real Write tool call to space:/ + streamed Markdown reply.
    upstream.enqueue({
      toolCalls: [
        {
          id: 'call_live_write_1',
          name: 'Write',
          arguments: {
            file_path: 'space:/live-tool-report.md',
            content: '# Tool Output\nWritten by real cmd/server tool execution.\n',
          },
        },
      ],
    })
    upstream.enqueue({
      chunks: [
        '## Live Summary\n\n',
        '- Created `space:/live-tool-report.md` via real tool execution.\n',
        '- Verified **streaming Markdown** rendering.',
      ],
    })

    await composer.fill('Create a report file in my file space')
    await page.getByRole('button', { name: 'Send message' }).click()
    await expect(page).toHaveURL(/\/chat\/c\/[^/]+$/)
    await expect(page.getByText('Live Summary')).toBeVisible({ timeout: 25_000 })
    await expect(page.getByText('streaming Markdown')).toBeVisible()
    await expect(page.getByRole('button', { name: 'Stop generating' })).toBeHidden()
    await assertCleanLocaleUI(page, 'en')
    await snap(page, '03-chat-stream-tool-en.png')

    // Confirm real file was actually written into space:/ on cmd/server.
    const listRes = await page.request.get(`${server.baseUrl}/api/cloud-space/files?path=`)
    expect(listRes.status()).toBe(200)
    const filesBody = (await listRes.json()) as { files?: Array<{ name: string }> }
    expect((filesBody.files ?? []).some((f) => f.name === 'live-tool-report.md')).toBe(true)

    // 2) Fork & edit the user message via context menu on the user bubble.
    upstream.enqueue({
      chunks: ['FORKED_BRANCH_REPLY_CONFIRMED'],
    })
    const userSurface = page.locator('[data-message-surface="user"]').first()
    await userSurface.click({ button: 'right' })
    await page.getByRole('menuitem', { name: /Edit/i }).click()
    const editBox = page.getByRole('textbox', { name: 'Edit message content' })
    await expect(editBox).toBeVisible()
    await editBox.fill('Edited prompt creating a forked branch')
    await page.getByRole('button', { name: 'Save edit' }).click()
    await expect(
      page.locator('[data-message-id]', { hasText: 'FORKED_BRANCH_REPLY_CONFIRMED' })
    ).toBeVisible({ timeout: 20_000 })
    await assertCleanLocaleUI(page, 'en')

    // 3) Mid-flight stop streaming.
    const held = upstream.enqueue({
      chunks: ['PARTIAL_BEFORE_STOP ', 'NEVER_DELIVERED_TAIL'],
      holdAfterChunk: 0,
    })
    await composer.fill('Stream something and let me stop it')
    await page.getByRole('button', { name: 'Send message' }).click()
    await held.reached
    await expect(
      page.locator('[data-message-id]', { hasText: 'PARTIAL_BEFORE_STOP' })
    ).toBeVisible()
    const stopBtn = page.getByRole('button', { name: 'Stop generating' })
    await expect(stopBtn).toBeVisible()
    await stopBtn.click()
    await held.closed
    await expect(stopBtn).toBeHidden()
    await expect(page.getByText('Run stopped').last()).toBeVisible()
    await assertCleanLocaleUI(page, 'en')

    // 4) Trigger real upstream 429 + 500 errors to verify localized RunTrouble banner.
    for (let i = 0; i < 6; i += 1) {
      upstream.enqueue({
        httpError: {
          status: i === 0 ? 429 : 500,
          message: i === 0 ? 'rate limit exceeded' : 'upstream backend error',
          type: i === 0 ? 'rate_limit_error' : 'server_error',
        },
      })
    }
    await composer.fill('Trigger real upstream failure')
    await page.getByRole('button', { name: 'Send message' }).click()
    const troubleBanner = page.locator('[data-run-trouble]').last()
    await expect(troubleBanner).toBeVisible({ timeout: 25_000 })
    await expect(troubleBanner.getByRole('button').first()).toBeVisible({ timeout: 25_000 })
    await assertCleanLocaleUI(page, 'en')
    await snap(page, '04-chat-trouble-en.png')

    // 5) Live language switch en -> zh-CN WITHOUT page reload!
    const chatUrl = page.url()
    await switchDisplayLanguage(page, '简体中文')
    await assertCleanLocaleUI(page, 'zh-CN')
    await page.getByRole('button', { name: '消息', exact: true }).click()
    await expect(page).toHaveURL(chatUrl)
    await expect(page.getByRole('textbox', { name: '消息' })).toBeVisible()
    await expect(page.locator('[data-run-trouble]').last()).toBeVisible()
    const zhTroubleText = await page.locator('[data-run-trouble]').last().innerText()
    expect(
      CJK_RE.test(zhTroubleText),
      `Expected Chinese RunTrouble banner, got: ${zhTroubleText}`
    ).toBe(true)
    await assertCleanLocaleUI(page, 'zh-CN')
    await snap(page, '05-chat-trouble-zh.png')

    // 6) Live switch zh-CN -> system (en-US context resolves back to en) WITHOUT reload!
    await switchDisplayLanguage(page, '跟随系统')
    await assertCleanLocaleUI(page, 'en')
    await page.getByRole('button', { name: 'Chats', exact: true }).click()
    await expect(page.getByRole('textbox', { name: 'Message' })).toBeVisible()
    await expect(page.locator('[data-run-trouble]').last()).toBeVisible()
    await assertCleanLocaleUI(page, 'en')

    expect(pageErrors).toEqual([])
    expect(server.readLog()).not.toContain('WARNING: DATA RACE')
    const recorded = upstream.requests()
    appendLiveSummary({
      title: testInfo.title,
      file: path.relative(path.resolve(import.meta.dirname), testInfo.file).replaceAll('\\', '/'),
      project: testInfo.project.name,
      status: 'passed',
      realApiCount,
      upstreamRequestCount: recorded.length,
      upstreamPrompts: recorded.map((req) =>
        req.messages
          .filter((m) => m.role === 'user')
          .map((m) => m.text)
          .join('\n')
      ),
    })
  } finally {
    await context.close()
    await server.stop()
    server.cleanup()
    await upstream.close()
    if (ownedDir) rmSync(ownedDir, { recursive: true, force: true })
  }
})

// ===========================================================================
// 3. Real File Space (space:/) & Online Editor CRUD + Composer Space Picker
// ===========================================================================
test('file space & online editor CRUD, discard unsaved dialog, context menu, and composer space picker in en & zh-CN', async ({
  browser,
  liveStack,
}) => {
  test.setTimeout(120_000)
  const { context, page } = await openLocalizedContext(browser, 'en-US')
  const detach = liveStack.observePage(page)
  const zhFilename = '项目说明.md'
  const enFilename = 'notes.md'
  const renamedFilename = 'notes-renamed.md'
  const tempUploadDir = mkdtempSync(path.join(tmpdir(), 'mochy-live-upload-'))

  try {
    writeFileSync(
      path.join(tempUploadDir, zhFilename),
      '# 中文项目文档\nUTF-8 content verified.\n',
      'utf8'
    )
    writeFileSync(path.join(tempUploadDir, enFilename), '# Initial Notes\nOriginal body.\n', 'utf8')

    await page.goto(`${liveStack.server.baseUrl}/chat`)
    await expect(page.getByRole('textbox', { name: 'Message' })).toBeVisible()

    // Open File Space view -> open full manager.
    await page.getByRole('button', { name: 'Files', exact: true }).click()
    await expect(page.getByTestId('file-space-master-tree')).toBeVisible()
    await page.getByTestId('open-file-manager-btn').click()
    await expect(page.getByTestId('new-folder-btn')).toBeVisible()
    await assertCleanLocaleUI(page, 'en')

    // 1) Create folder via UI.
    await page.getByTestId('new-folder-btn').click()
    await page.getByRole('textbox', { name: 'Folder name' }).fill('live-docs')
    await page.getByRole('button', { name: 'Create', exact: true }).click()
    await expect(page.getByText('live-docs').first()).toBeVisible()

    // 2) Upload UTF-8 Chinese-named + English Markdown files via real API into File Space.
    for (const fname of [zhFilename, enFilename]) {
      const buffer = readFileSync(path.join(tempUploadDir, fname))
      const up = await page.request.post(`${liveStack.server.baseUrl}/api/cloud-space/files`, {
        multipart: {
          file: {
            name: fname,
            mimeType: 'text/markdown',
            buffer,
          },
          path: '',
        },
      })
      expect(up.status()).toBe(201)
    }

    await page.reload()
    await expect(page.getByText(enFilename).first()).toBeVisible()
    await expect(page.getByText(zhFilename).first()).toBeVisible()
    await assertCleanLocaleUI(page, 'en', { allowedCjk: [zhFilename] })

    // 3) Search files in master tree.
    const searchInput = page.getByTestId('master-tree-search')
    await searchInput.fill('notes')
    await expect(
      page.getByRole('region', { name: 'Search results' }).or(page.getByLabel('Search results'))
    ).toContainText(enFilename)
    await page.getByRole('button', { name: 'Clear search' }).click()

    // 4) Open notes.md -> edit online -> trigger Discard unsaved changes? -> Keep editing -> Save -> reload & verify.
    await page
      .getByRole('button', { name: `Preview file ${enFilename}` })
      .first()
      .click()
    const startEditBtn = page.getByRole('button', { name: 'Edit online' })
    await expect(startEditBtn).toBeVisible()
    await startEditBtn.click()
    const editor = page.getByTestId('file-preview-editor')
    await expect(editor).toBeVisible()
    const updatedContent = '# Updated Notes\nPersisted live via real cmd/server.'
    await editor.fill(updatedContent)

    // Switch to another file to trigger real "Discard unsaved changes?" alertdialog.
    await page
      .getByRole('button', { name: `Preview file ${zhFilename}` })
      .first()
      .click()
    const discardDialog = page.getByTestId('preview-discard-dialog')
    await expect(discardDialog).toBeVisible()
    await expect(discardDialog).toContainText('Discard unsaved changes?')
    await assertCleanLocaleUI(page, 'en', { allowedCjk: [zhFilename] })
    await snap(page, '06-filespace-discard-en.png')

    // Click Keep editing -> Save -> reload & verify content persisted.
    await page.getByTestId('preview-discard-cancel').click()
    await expect(discardDialog).toBeHidden()
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(editor).toBeHidden()
    await expect(page.getByText('Persisted live via real cmd/server.')).toBeVisible()

    await page.reload()
    await page
      .getByRole('button', { name: `Preview file ${enFilename}` })
      .first()
      .click()
    await expect(page.getByText('Persisted live via real cmd/server.')).toBeVisible()
    await snap(page, '07-filespace-en.png')

    // 5) Context menu: Rename notes.md -> notes-renamed.md, then Quote in chat, then Delete.
    const treeRow = page.getByTestId('tree-file-item').filter({ hasText: enFilename }).first()
    await treeRow.click({ button: 'right' })
    const ctxMenu = page.getByTestId('file-tree-context-menu')
    await expect(ctxMenu).toBeVisible()
    await ctxMenu.getByRole('menuitem', { name: 'Rename' }).click()
    await page.getByTestId('file-move-input').fill(renamedFilename)
    await page.getByTestId('file-move-confirm').click()
    await expect(page.getByText(renamedFilename).first()).toBeVisible()

    // Context menu -> Quote in current chat.
    const renamedRow = page
      .getByTestId('tree-file-item')
      .filter({ hasText: renamedFilename })
      .first()
    await renamedRow.click({ button: 'right' })
    await page.getByTestId('tree-menu-quote').click()
    await expect(page.getByRole('textbox', { name: 'Message' })).toBeVisible()

    // Composer space picker attachment & send!
    liveStack.upstream.enqueue({ chunks: ['ACK_SPACE_ATTACHMENT_RECEIVED'] })
    const spaceTrigger = page.getByRole('button', {
      name: 'Reference File Space or upload files',
    })
    await spaceTrigger.click()
    await expect(page.getByPlaceholder('Search File Space…')).toBeVisible()
    await page.getByText(zhFilename).first().click()
    await page.getByRole('textbox', { name: 'Message' }).fill('Please inspect attached space files')
    await page.getByRole('button', { name: 'Send message' }).click()
    await expect(
      page.locator('[data-message-id]', { hasText: 'ACK_SPACE_ATTACHMENT_RECEIVED' })
    ).toBeVisible({ timeout: 20_000 })

    // Return to Files -> switch to zh-CN to capture File Space in Chinese.
    await switchDisplayLanguage(page, '简体中文')
    await page.getByRole('button', { name: '文件空间', exact: true }).click()
    await expect(page.getByTestId('file-space-master-tree')).toBeVisible()
    await assertCleanLocaleUI(page, 'zh-CN')
    await snap(page, '08-filespace-zh.png')

    // Switch back to English and delete the temporary renamed file via context menu.
    await switchDisplayLanguage(page, 'English')
    await page.getByRole('button', { name: 'Files', exact: true }).click()
    const delRow = page.getByTestId('tree-file-item').filter({ hasText: renamedFilename }).first()
    await delRow.click({ button: 'right' })
    await page
      .getByTestId('file-tree-context-menu')
      .getByRole('menuitem', { name: 'Delete' })
      .click()
    await expect(page.getByTestId('file-delete-dialog')).toBeVisible()
    await assertCleanLocaleUI(page, 'en', { allowedCjk: [zhFilename, '项目文档'] })
    await page.getByTestId('file-delete-confirm').click()
    await expect(page.getByTestId('file-delete-dialog')).toBeHidden()

    expect(liveStack.unexpectedApiErrors()).toEqual([])
    expect(liveStack.pageErrors).toEqual([])
  } finally {
    detach()
    await context.close()
    rmSync(tempUploadDir, { recursive: true, force: true })
  }
})

// ===========================================================================
// 4. Real Settings CRUD (Channel, Model, Routing, Agent, Display, Usage Stats)
// ===========================================================================
test('settings CRUD in en & zh-CN: Channel, Model, Routing presets, Agent preset, Display prefs, and Usage Stats', async ({
  browser,
  liveStack,
}) => {
  test.setTimeout(120_000)
  const { context, page } = await openLocalizedContext(browser, 'en-US')
  const detach = liveStack.observePage(page)

  try {
    // Run one real chat turn first so Usage Stats has non-empty live metrics!
    liveStack.upstream.enqueue({ chunks: ['USAGE_SEED_REPLY'] })
    await page.goto(`${liveStack.server.baseUrl}/chat`)
    await page.getByRole('textbox', { name: 'Message' }).fill('Seed usage statistics')
    await page.getByRole('button', { name: 'Send message' }).click()
    await expect(page.locator('[data-message-id]', { hasText: 'USAGE_SEED_REPLY' })).toBeVisible({
      timeout: 20_000,
    })

    // Open Settings.
    await page.getByRole('button', { name: 'Settings', exact: true }).click()
    await expect(page.getByRole('heading', { name: 'Settings' })).toBeVisible()
    await assertCleanLocaleUI(page, 'en')

    // 1) Channels CRUD: create custom channel -> edit -> delete.
    await page.getByRole('button', { name: 'Channels', exact: true }).click()
    await expect(page.getByRole('heading', { name: 'Channels' })).toBeVisible()
    await assertCleanLocaleUI(page, 'en')
    await page
      .getByRole('button', { name: /Add channel/i })
      .first()
      .click()
    await page.getByRole('button', { name: /Other service/i }).click()
    await page.getByPlaceholder('https://api.example.com/v1').fill(liveStack.upstream.baseUrl)
    await page.getByLabel('Name').fill('Live Custom Channel')
    await page.getByRole('button', { name: 'Next', exact: true }).click()
    await page
      .getByRole('region', { name: 'Add channel' })
      .getByRole('button', { name: 'Add', exact: true })
      .click()
    await expect(page.getByRole('heading', { name: 'Live Custom Channel' })).toBeVisible()

    // Edit channel name directly on the opened channel detail page.
    await page.getByLabel('Name').fill('Live Custom Channel Edited')
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(page.getByRole('heading', { name: 'Live Custom Channel Edited' })).toBeVisible()

    // Delete channel.
    await page.getByRole('button', { name: /Delete channel/i }).click()
    await page
      .getByRole('alertdialog')
      .getByRole('button', { name: /Delete/i })
      .click()
    await expect(page.getByText('Live Custom Channel Edited')).toHaveCount(0)
    await assertCleanLocaleUI(page, 'en')

    // 2) Models CRUD: create model -> edit display name.
    await page.getByRole('button', { name: 'Models', exact: true }).click()
    await expect(page.getByRole('heading', { name: 'Models' })).toBeVisible()
    await assertCleanLocaleUI(page, 'en')
    await page.getByRole('button', { name: 'Add Model' }).click()
    await page.getByLabel('Model ID').fill('live-custom-model')
    await page.getByLabel('Model name').fill('Live Custom Model')
    await page.getByPlaceholder('e.g. 128K, 256K, 1M').fill('128K')
    await page.getByRole('button', { name: 'Add', exact: true }).click()
    await expect(page.getByText('Live Custom Model').first()).toBeVisible()
    await page.getByText('Live Custom Model').first().click()
    await page.getByRole('button', { name: 'Edit', exact: true }).click()
    await page.getByLabel('Model name').fill('Live Custom Model Edited')
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(page.getByRole('heading', { name: 'Live Custom Model Edited' })).toBeVisible()
    await assertCleanLocaleUI(page, 'en')

    // 3) Routing policy timeout presets (Features -> Channel Switching & Routing).
    await page.getByRole('button', { name: 'Features', exact: true }).click()
    await page.getByTestId('features-routing-entry').click()
    await expect(page.getByRole('heading', { name: 'Channel Switching & Routing' })).toBeVisible()
    const stickyGroup = page.getByRole('radiogroup', { name: 'Cache sticky window' })
    await expect(stickyGroup).toBeVisible()
    const targetStickyRadio = stickyGroup.getByRole('radio').nth(1)
    await targetStickyRadio.click()
    await expect(targetStickyRadio).toHaveAttribute('aria-checked', 'true')
    const timeoutGroup = page.getByRole('radiogroup', { name: 'First-token timeout' })
    await expect(timeoutGroup).toBeVisible()
    const targetTimeoutRadio = timeoutGroup.getByRole('radio').nth(1)
    await targetTimeoutRadio.click()
    await expect(targetTimeoutRadio).toHaveAttribute('aria-checked', 'true')
    await assertCleanLocaleUI(page, 'en')
    await snap(page, '09-settings-routing-en.png')

    // 4) Agents CRUD: create agent preset -> edit.
    await page.getByRole('button', { name: 'Agents', exact: true }).click()
    await expect(page.getByRole('heading', { name: 'Agents' })).toBeVisible()
    await page.getByRole('button', { name: 'Add Agent' }).first().click()
    await page.getByPlaceholder('Code Assistant').fill('Live QA Agent')
    await page.getByPlaceholder('Brief summary of purpose').fill('Verifies live i18n')
    await page
      .getByPlaceholder("Define the agent's role, workflow, and boundaries")
      .fill('Respond concisely.')
    await page.getByRole('button', { name: 'Add', exact: true }).click()
    await expect(page.getByText('Live QA Agent').first()).toBeVisible()
    await page.getByText('Live QA Agent').first().click()
    await page.getByPlaceholder('Brief summary of purpose').fill('Verifies live i18n (edited)')
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await assertCleanLocaleUI(page, 'en')

    // 5) Display preferences toggle.
    await page.getByRole('button', { name: 'Display', exact: true }).click()
    const tsSwitch = page.getByRole('switch', { name: 'Message timestamps' })
    const beforeChecked = await tsSwitch.getAttribute('aria-checked')
    await tsSwitch.click()
    await expect(tsSwitch).toHaveAttribute(
      'aria-checked',
      beforeChecked === 'true' ? 'false' : 'true'
    )
    await assertCleanLocaleUI(page, 'en')

    // 6) Usage Stats in en -> switch live to zh-CN and inspect again!
    await page.getByRole('button', { name: 'Usage', exact: true }).click()
    await expect(page.getByRole('heading', { name: 'Usage' })).toBeVisible()
    await expect(page.getByRole('cell', { name: 'Total', exact: true })).toBeVisible()
    await expect(page.getByText(LIVE_MODEL_ID)).toBeVisible()
    await assertCleanLocaleUI(page, 'en')
    await snap(page, '10-settings-usage-en.png')

    // Switch live to zh-CN and verify Usage Stats updates reactively.
    await switchDisplayLanguage(page, '简体中文')
    await page.getByRole('button', { name: '用量统计', exact: true }).click()
    await expect(page.getByRole('cell', { name: '合计', exact: true })).toBeVisible()
    await expect(page.getByRole('radio', { name: '用户', exact: true })).toBeVisible()
    await expect(page.getByRole('radio', { name: '模型', exact: true })).toBeVisible()
    await assertCleanLocaleUI(page, 'zh-CN')
    await snap(page, '11-settings-usage-zh.png')

    expect(liveStack.unexpectedApiErrors()).toEqual([])
    expect(liveStack.pageErrors).toEqual([])
  } finally {
    detach()
    await context.close()
  }
})

// ===========================================================================
// 5. Real 4-Tier Preview Proxy Locale Negotiation against cmd/server
// ===========================================================================
test('preview proxy 4-tier locale negotiation: q-weighted Accept-Language, signed lang cookie, and error responses', async ({
  page,
  liveStack,
}) => {
  test.setTimeout(60_000)
  const baseUrl = liveStack.server.baseUrl
  const serverPort = Number(new URL(baseUrl).port)

  // Load SPA root once so cmd/server mints the real single-mode local launch cookie.
  await page.goto(`${baseUrl}/chat`)
  const cookies = await page.context().cookies(baseUrl)
  const sessionCookie = cookies.map((c) => `${c.name}=${c.value}`).join('; ')
  const authHeaders: Record<string, string> = sessionCookie ? { Cookie: sessionCookie } : {}

  // Verify real server advertises isolated_proxy mode (Tier 4 loopback *.localhost in single mode).
  const capsRes = await fetch(`${baseUrl}/api/capabilities`, { headers: authHeaders })
  expect(capsRes.status).toBe(200)
  const caps = (await capsRes.json()) as { preview_mode?: string }
  expect(caps.preview_mode).toBe('isolated_proxy')

  // Pair & connect a real Ed25519 machine advertising preview capability.
  const machine = await pairAndConnectPreviewMachine(baseUrl, sessionCookie)
  try {
    // Create a real local_host preview grant on cmd/server.
    const createRes = await fetch(`${baseUrl}/api/environments/previews`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', ...authHeaders },
      body: JSON.stringify({
        target_kind: 'local_host',
        machine_id: machine.machineId,
        port: 3000,
        initial_path: '/app',
        title: 'Live i18n Preview',
      }),
    })
    expect(createRes.status).toBe(201)
    const grant = (await createRes.json()) as { id: string }
    expect(grant.id).toMatch(/^pv/)

    // 1) Mint open-tickets across q-weighted Accept-Language headers.
    const cases: Array<{ acceptLanguage: string; expectedLang: string }> = [
      { acceptLanguage: 'en-US;q=0.1, zh-CN;q=0.9', expectedLang: 'zh-CN' },
      { acceptLanguage: 'zh-CN;q=0, en-US;q=1', expectedLang: 'en' },
      { acceptLanguage: 'en-US', expectedLang: 'en' },
      { acceptLanguage: 'zh_CN', expectedLang: 'zh-CN' },
    ]

    const mintedUrls: Record<string, string> = {}
    for (const tc of cases) {
      const res = await fetch(`${baseUrl}/api/environments/previews/${grant.id}/open-ticket`, {
        method: 'POST',
        headers: { 'Accept-Language': tc.acceptLanguage, ...authHeaders },
      })
      expect(res.status).toBe(200)
      expect(res.headers.get('cache-control')).toBe('no-store')
      const body = (await res.json()) as { url: string }
      const parsed = new URL(body.url)
      expect(parsed.pathname).toBe('/_mochy_preview_auth')
      expect(parsed.searchParams.get('ticket')).toBeTruthy()
      expect(parsed.searchParams.get('lang')).toBe(tc.expectedLang)
      mintedUrls[tc.acceptLanguage] = body.url
    }

    // 2) HEAD /_mochy_preview_auth must return 405 without burning the one-time ticket.
    const zhRawUrl = mintedUrls['en-US;q=0.1, zh-CN;q=0.9']
    expect(zhRawUrl).toBeTruthy()
    const zhAuthUrl = new URL(zhRawUrl ?? '')
    const headRes = await rawHttp({
      port: serverPort,
      hostHeader: zhAuthUrl.host,
      method: 'HEAD',
      path: `${zhAuthUrl.pathname}${zhAuthUrl.search}`,
    })
    expect(headRes.status).toBe(405)

    // 3) GET /_mochy_preview_auth exchanges ticket for signed HttpOnly preview cookie carrying lang=zh-CN and redirects 303 to /app.
    const authRes = await rawHttp({
      port: serverPort,
      hostHeader: zhAuthUrl.host,
      method: 'GET',
      path: `${zhAuthUrl.pathname}${zhAuthUrl.search}`,
    })
    expect(authRes.status).toBe(303)
    expect(authRes.headers.location).toBe('/app')
    expect(authRes.headers['cache-control']).toBe('no-store')
    const setCookies = authRes.headers['set-cookie']
    const cookieHeader = Array.isArray(setCookies) ? setCookies[0] : setCookies
    expect(cookieHeader).toBeTruthy()
    expect(cookieHeader).toContain('HttpOnly')
    expect(cookieHeader).toContain('SameSite=Lax')
    const cookiePair = (cookieHeader ?? '').split(';')[0] ?? ''

    // Replaying the same single-use ticket must fail with 401.
    const replayRes = await rawHttp({
      port: serverPort,
      hostHeader: zhAuthUrl.host,
      method: 'GET',
      path: `${zhAuthUrl.pathname}${zhAuthUrl.search}`,
    })
    expect(replayRes.status).toBe(401)

    // Also exchange an English ticket (zh-CN;q=0, en-US;q=1 -> lang=en).
    const enRawUrl = mintedUrls['zh-CN;q=0, en-US;q=1']
    expect(enRawUrl).toBeTruthy()
    const enAuthUrl = new URL(enRawUrl ?? '')
    const enAuthRes = await rawHttp({
      port: serverPort,
      hostHeader: enAuthUrl.host,
      method: 'GET',
      path: `${enAuthUrl.pathname}${enAuthUrl.search}`,
    })
    expect(enAuthRes.status).toBe(303)
    expect(enAuthRes.headers['set-cookie']).toBeTruthy()

    // 4) Security boundary responses on the real preview origin:
    // - 403 when Service-Worker: script is sent.
    const swRes = await rawHttp({
      port: serverPort,
      hostHeader: zhAuthUrl.host,
      method: 'GET',
      path: '/sw.js',
      headers: { Cookie: cookiePair, 'Service-Worker': 'script' },
    })
    expect(swRes.status).toBe(403)

    // - 403 when Origin header mismatches preview origin.
    const badOriginRes = await rawHttp({
      port: serverPort,
      hostHeader: zhAuthUrl.host,
      method: 'POST',
      path: '/app',
      headers: { Cookie: cookiePair, Origin: 'http://evil.example' },
    })
    expect(badOriginRes.status).toBe(403)

    // - 404 for nonexistent preview open-ticket.
    const notFoundTicket = await fetch(
      `${baseUrl}/api/environments/previews/pv00000000000000000000/open-ticket`,
      {
        method: 'POST',
        headers: { 'Accept-Language': 'en-US', ...authHeaders },
      }
    )
    expect(notFoundTicket.status).toBe(404)

    // - Disconnect machine -> authenticated preview request returns 503/502 (offline machine).
    await machine.close()
    await new Promise((r) => setTimeout(r, 200))
    const offlineRes = await rawHttp({
      port: serverPort,
      hostHeader: zhAuthUrl.host,
      method: 'GET',
      path: '/app',
      headers: { Cookie: cookiePair, 'Accept-Language': 'en-US' },
    })
    expect([502, 503]).toContain(offlineRes.status)

    // - Revoke preview -> 204, then preview origin request returns 401/404.
    const revokeRes = await fetch(`${baseUrl}/api/environments/previews/${grant.id}`, {
      method: 'DELETE',
      headers: authHeaders,
    })
    expect(revokeRes.status).toBe(204)
    const afterRevokeRes = await rawHttp({
      port: serverPort,
      hostHeader: zhAuthUrl.host,
      method: 'GET',
      path: '/app',
      headers: { Cookie: cookiePair },
    })
    expect([401, 404]).toContain(afterRevokeRes.status)
  } finally {
    await machine.close()
  }
})
