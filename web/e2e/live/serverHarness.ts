import { spawn, spawnSync, type ChildProcess } from 'node:child_process'
import {
  createWriteStream,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs'
import { createServer as createTcpServer, type AddressInfo } from 'node:net'
import { tmpdir } from 'node:os'
import path from 'node:path'

export const LIVE_MODEL_ID = 'live-test-model'
export const LIVE_UPSTREAM_ID = 'live-upstream-alias'
export const LIVE_SKILL = 'live-preset-skill'
export const LIVE_MODEL_NAME = 'Live Test Model'

// Strip env vars cmd/server actually reads so a developer shell cannot steer
// the isolated live server away from its temp SQLite store.
const ENV_STRIP_PREFIXES = [
  'MOCHY_',
  'MACHINES_',
  'RUNNER_',
  'CLIENT_EXECUTOR_',
  'OIDC_',
  'WEB_',
  'LOG_',
  'EXPERIENCE_',
]

const ENV_STRIP_EXACT = new Set([
  'SKILLS_DIRS',
  'DATABASE_DSN',
  'STORAGE_PRESIGN_ENDPOINT',
  'SERVER_BASE_URL',
  'SERVER_SHUTDOWN_BUDGET',
])

function cleanServerEnv(): NodeJS.ProcessEnv {
  const out: NodeJS.ProcessEnv = {}
  for (const [key, value] of Object.entries(process.env)) {
    if (value === undefined) continue
    if (key.toLowerCase().endsWith('_proxy')) continue
    if (ENV_STRIP_EXACT.has(key)) continue
    if (ENV_STRIP_PREFIXES.some((prefix) => key.startsWith(prefix))) continue
    out[key] = value
  }
  return out
}

async function allocateLoopbackPort(): Promise<number> {
  return await new Promise<number>((resolve, reject) => {
    const server = createTcpServer()
    server.once('error', reject)
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address() as AddressInfo | null
      server.close((closeErr) => {
        if (closeErr) {
          reject(closeErr)
          return
        }
        if (!addr) {
          reject(new Error('serverHarness: failed to allocate loopback port'))
          return
        }
        resolve(addr.port)
      })
    })
  })
}

export function resolveFrontendDir(): string {
  const dir = process.env.MOCHY_FRONTEND_DIR
    ? path.resolve(process.env.MOCHY_FRONTEND_DIR)
    : path.resolve(import.meta.dirname, '../../dist')
  const indexHtml = path.join(dir, 'index.html')
  if (!existsSync(indexHtml)) {
    throw new Error(
      `serverHarness: built frontend not found at ${dir} (missing index.html). Run "bun run build" in web/ first.`
    )
  }
  return dir
}

export function resolveServerBinary(): { binaryPath: string; ownedDir: string | null } {
  const fromEnv = process.env.MOCHY_SERVER_BIN
  if (fromEnv) {
    const resolved = path.resolve(fromEnv)
    if (!existsSync(resolved)) {
      throw new Error(`serverHarness: MOCHY_SERVER_BIN does not exist: ${resolved}`)
    }
    return { binaryPath: resolved, ownedDir: null }
  }

  const repoRoot = path.resolve(import.meta.dirname, '../../..')
  const buildDir = mkdtempSync(path.join(tmpdir(), 'mochy-live-bin-'))
  const binaryPath = path.join(buildDir, 'mochy-server')
  const result = spawnSync('go', ['build', '-o', binaryPath, './cmd/server'], {
    cwd: repoRoot,
    env: {
      ...process.env,
      GOWORK: 'off',
    },
    encoding: 'utf8',
  })
  if (result.status !== 0) {
    rmSync(buildDir, { recursive: true, force: true })
    throw new Error(
      `serverHarness: failed to build ./cmd/server (exit ${String(result.status)}):\n${result.stderr}\n${result.stdout}`
    )
  }
  return { binaryPath, ownedDir: buildDir }
}

export interface LiveServerOptions {
  binaryPath: string
  frontendDir: string
  upstreamBaseUrl: string
  /** When set, enables built-in password authentication via MOCHY_PASSWORD. */
  password?: string
  /** Explicit auth.cookie_secure override in deploy.json for plain HTTP loopback tests. */
  cookieSecure?: boolean
}

export interface ServerExitInfo {
  code: number | null
  signal: NodeJS.Signals | null
  error?: Error
}

export interface ServerStopResult {
  exit: ServerExitInfo
  forcedKill: boolean
  unexpectedExit: ServerExitInfo | null
  spawnError: Error | null
}

const START_MAX_ATTEMPTS = 3

function isPortContentionLog(log: string): boolean {
  return /address already in use/i.test(log)
}

export class LiveServer {
  readonly baseUrl: string
  readonly workDir: string
  readonly logPath: string
  private readonly child: ChildProcess
  private readonly logStream: ReturnType<typeof createWriteStream>
  private readonly exited: Promise<ServerExitInfo>
  private stopped = false
  private ready = false
  private spawnError: Error | null = null
  private unexpectedExit: ServerExitInfo | null = null

  private constructor(
    baseUrl: string,
    workDir: string,
    logPath: string,
    child: ChildProcess,
    logStream: ReturnType<typeof createWriteStream>
  ) {
    this.baseUrl = baseUrl
    this.workDir = workDir
    this.logPath = logPath
    this.child = child
    this.logStream = logStream
    this.exited = new Promise((resolve) => {
      let settled = false
      const settle = (info: ServerExitInfo) => {
        if (settled) return
        settled = true
        if (info.error) {
          this.spawnError = info.error
        }
        if (this.ready && !this.stopped) {
          this.unexpectedExit = info
        }
        resolve(info)
      }
      child.once('error', (error) => settle({ code: null, signal: null, error }))
      child.once('exit', (code, signal) => settle({ code, signal }))
      child.once('close', (code, signal) => settle({ code, signal }))
    })
  }

  static async start(options: LiveServerOptions): Promise<LiveServer> {
    let lastError: unknown
    for (let attempt = 1; attempt <= START_MAX_ATTEMPTS; attempt += 1) {
      const workDir = mkdtempSync(path.join(tmpdir(), 'mochy-live-run-'))
      let server: LiveServer | null = null
      let logStream: ReturnType<typeof createWriteStream> | null = null
      try {
        const stateDir = path.join(workDir, 'state')
        const storeDir = path.join(workDir, 'store')
        mkdirSync(stateDir, { recursive: true })
        mkdirSync(storeDir, { recursive: true })

        const port = await allocateLoopbackPort()
        const listenAddr = `127.0.0.1:${port}`
        const baseUrl = `http://${listenAddr}`

        const skills = path.join(workDir, 'skills')
        mkdirSync(path.join(skills, LIVE_SKILL), { recursive: true })
        writeFileSync(
          path.join(skills, LIVE_SKILL, 'SKILL.md'),
          `---\nname: ${LIVE_SKILL}\ndescription: Only for the live preset.\n---\nRead the prompt.\n`
        )
        const deployPath = path.join(workDir, 'deploy.json')
        const deployConfig = {
          eino: {
            default_model: LIVE_MODEL_ID,
            default_models: [
              {
                id: LIVE_MODEL_ID,
                name: LIVE_MODEL_NAME,
                context_window: 128000,
              },
            ],
            channels: [
              {
                id: 'live-e2e',
                name: 'live-e2e',
                format: 'openai',
                base_url: options.upstreamBaseUrl,
                api_key: 'x',
                models: [{ id: LIVE_MODEL_ID, api_model_id: LIVE_UPSTREAM_ID }],
              },
            ],
          },
          server: { base_url: baseUrl },
          auth: {
            frontend_url: baseUrl,
            ...(options.cookieSecure !== undefined ? { cookie_secure: options.cookieSecure } : {}),
          },
          machines: {
            enabled: true,
            allow_unauthenticated_loopback: true,
          },
          titles: {
            enabled: false,
          },
        }
        writeFileSync(deployPath, JSON.stringify(deployConfig, null, 2), { mode: 0o600 })

        const logPath = path.join(workDir, 'server.log')
        logStream = createWriteStream(logPath, { flags: 'a' })

        const args = [
          '--form=single',
          '--dsn',
          `sqlite:${storeDir}`,
          '--skills-dirs',
          skills,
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
        ]

        const env = cleanServerEnv()
        if (options.password) {
          env.MOCHY_PASSWORD = options.password
        }

        const child = spawn(options.binaryPath, args, {
          cwd: workDir,
          env,
          stdio: ['ignore', 'pipe', 'pipe'],
        })
        child.stdout?.pipe(logStream, { end: false })
        child.stderr?.pipe(logStream, { end: false })

        server = new LiveServer(baseUrl, workDir, logPath, child, logStream)
        logStream = null
        await server.waitForHealth(30_000)
        server.ready = true
        return server
      } catch (error) {
        lastError = error
        let log = ''
        if (server) {
          await server.stop()
          log = server.readLog()
          server.cleanup()
        } else {
          if (logStream) {
            await new Promise<void>((resolve) => {
              logStream?.end(() => resolve())
            })
          }
          rmSync(workDir, { recursive: true, force: true })
        }
        if (attempt < START_MAX_ATTEMPTS && isPortContentionLog(log)) {
          continue
        }
        throw error
      }
    }
    throw lastError instanceof Error ? lastError : new Error(String(lastError))
  }

  private async waitForHealth(timeoutMs: number): Promise<void> {
    const deadline = Date.now() + timeoutMs
    const exitState: { status: ServerExitInfo | null } = {
      status: null,
    }
    void this.exited.then((status) => {
      exitState.status = status
    })

    while (Date.now() < deadline) {
      if (exitState.status) {
        const { code, signal, error } = exitState.status
        const log = this.readLog()
        const errPart = error ? ` error=${error.message}` : ''
        throw new Error(
          `serverHarness: cmd/server exited before ready (code=${String(code)} signal=${String(signal)}${errPart}):\n${log}`
        )
      }
      const remainingMs = Math.max(1, deadline - Date.now())
      try {
        const res = await fetch(`${this.baseUrl}/api/health`, {
          signal: AbortSignal.timeout(Math.min(2_000, remainingMs)),
        })
        if (res.status === 200) {
          return
        }
      } catch {
        // Server listener is not accepting connections yet.
      }
      await new Promise<void>((resolve) => {
        const timer = setTimeout(resolve, 100)
        void this.exited.then(() => {
          clearTimeout(timer)
          resolve()
        })
      })
    }

    throw new Error(
      `serverHarness: cmd/server did not answer /api/health within ${timeoutMs}ms:\n${this.readLog()}`
    )
  }

  readLog(): string {
    if (!existsSync(this.logPath)) return ''
    return readFileSync(this.logPath, 'utf8')
  }

  async stop(): Promise<ServerStopResult> {
    if (this.stopped) {
      const exit = await this.exited
      return {
        exit,
        forcedKill: false,
        unexpectedExit: this.unexpectedExit,
        spawnError: this.spawnError,
      }
    }
    this.stopped = true

    let forcedKill = false
    let exit: ServerExitInfo
    if (this.spawnError) {
      exit = await this.exited
    } else if (this.child.exitCode === null && this.child.signalCode === null) {
      this.child.kill('SIGTERM')
      const exitedInTime = await Promise.race([
        this.exited.then(() => true),
        new Promise<boolean>((resolve) => setTimeout(() => resolve(false), 10_000)),
      ])
      if (!exitedInTime) {
        forcedKill = true
        this.child.kill('SIGKILL')
      }
      exit = await this.exited
    } else {
      exit = await this.exited
    }

    await new Promise<void>((resolve) => {
      this.logStream.end(() => resolve())
    })

    return {
      exit,
      forcedKill,
      unexpectedExit: this.unexpectedExit,
      spawnError: this.spawnError,
    }
  }

  cleanup(): void {
    rmSync(this.workDir, { recursive: true, force: true })
  }
}
