import { readFileSync, rmSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { test as base, expect, type Page } from '@playwright/test'
import { FakeUpstream } from './fakeUpstream'
import { LIVE_SUMMARY_PATH } from './globalSetup'
import {
  LIVE_UPSTREAM_ID,
  LiveServer,
  resolveFrontendDir,
  resolveServerBinary,
  type ServerStopResult,
} from './serverHarness'

export interface ObservedApiResponse {
  method: string
  path: string
  status: number
}

export interface LiveStack {
  server: LiveServer
  upstream: FakeUpstream
  pageErrors: string[]
  apiResponses: ObservedApiResponse[]
  /** Attach API response and pageerror observers to an additional page (e.g. a fresh context). */
  observePage: (targetPage: Page) => () => void
  /** API responses with status >= 400 that are not expected idle probes. */
  unexpectedApiErrors: () => ObservedApiResponse[]
}

export interface LiveSummaryEntry {
  title: string
  file: string
  project: string
  status: 'passed'
  realApiCount: number
  upstreamRequestCount: number
  upstreamPrompts: string[]
}

interface LiveSummaryFile {
  tests: LiveSummaryEntry[]
}

export function appendLiveSummary(entry: LiveSummaryEntry): void {
  // globalSetup creates the file. A missing or corrupt record must fail the run.
  const current = JSON.parse(readFileSync(LIVE_SUMMARY_PATH, 'utf8')) as LiveSummaryFile
  current.tests.push(entry)
  writeFileSync(LIVE_SUMMARY_PATH, `${JSON.stringify(current, null, 2)}\n`, 'utf8')
}

/**
 * Expected 404 responses on a real server when opening or reloading an idle
 * conversation that has no currently active run stream.
 */
function isExpectedApiStatus(entry: ObservedApiResponse): boolean {
  if (entry.status < 400) return true
  if (
    entry.method === 'GET' &&
    entry.status === 404 &&
    /^\/api\/branches\/[^/]+\/events$/.test(entry.path)
  ) {
    return true
  }
  return false
}

export const test = base.extend<
  { liveStack: LiveStack },
  { compiledServer: { binaryPath: string; frontendDir: string } }
>({
  compiledServer: [
    // Playwright requires object destructuring for the first fixture parameter.
    // eslint-disable-next-line no-empty-pattern
    async ({}, use) => {
      const frontendDir = resolveFrontendDir()
      const { binaryPath, ownedDir } = resolveServerBinary()
      try {
        await use({ binaryPath, frontendDir })
      } finally {
        if (ownedDir) {
          rmSync(ownedDir, { recursive: true, force: true })
        }
      }
    },
    { scope: 'worker' },
  ],

  liveStack: async ({ compiledServer, page }, use, testInfo) => {
    const upstream = await FakeUpstream.start(LIVE_UPSTREAM_ID)
    let server: LiveServer | null = null
    const pageErrors: string[] = []
    const apiResponses: ObservedApiResponse[] = []
    const detachObservers: Array<() => void> = []

    let testThrew = false
    let hasDataRace = false
    let serverHealthError: string | null = null

    try {
      server = await LiveServer.start({
        binaryPath: compiledServer.binaryPath,
        frontendDir: compiledServer.frontendDir,
        upstreamBaseUrl: upstream.baseUrl,
      })

      const serverOrigin = server.baseUrl
      const observePage = (targetPage: Page): (() => void) => {
        const onPageError = (error: Error) => {
          pageErrors.push(error.stack ?? error.message)
        }
        const onResponse = (response: {
          url: () => string
          status: () => number
          request: () => { method: () => string }
        }) => {
          const url = new URL(response.url())
          if (url.origin !== serverOrigin) return
          if (url.pathname === '/api' || url.pathname.startsWith('/api/')) {
            apiResponses.push({
              method: response.request().method(),
              path: url.pathname,
              status: response.status(),
            })
          }
        }
        targetPage.on('pageerror', onPageError)
        targetPage.on('response', onResponse)
        let detached = false
        const detach = () => {
          if (detached) return
          detached = true
          targetPage.off('pageerror', onPageError)
          targetPage.off('response', onResponse)
        }
        detachObservers.push(detach)
        return detach
      }

      observePage(page)

      const stack: LiveStack = {
        server,
        upstream,
        pageErrors,
        apiResponses,
        observePage,
        unexpectedApiErrors: () => apiResponses.filter((entry) => !isExpectedApiStatus(entry)),
      }

      try {
        await use(stack)
      } catch (error) {
        testThrew = true
        throw error
      }
    } finally {
      for (const detach of detachObservers) {
        detach()
      }

      let serverLog = ''
      let stopResult: ServerStopResult | null = null
      try {
        if (server) {
          stopResult = await server.stop()
          serverLog = server.readLog()
        }
      } finally {
        const upstreamRequests = upstream.requests()
        await upstream.close()

        if (server) {
          try {
            hasDataRace = serverLog.includes('WARNING: DATA RACE')
            if (stopResult?.spawnError) {
              serverHealthError = `cmd/server failed to spawn: ${stopResult.spawnError.message}`
            } else if (stopResult?.unexpectedExit) {
              const { code, signal } = stopResult.unexpectedExit
              serverHealthError = `cmd/server exited unexpectedly while running (code=${String(code)} signal=${String(signal)})`
            } else if (stopResult?.forcedKill) {
              serverHealthError = 'cmd/server did not exit cleanly on SIGTERM and required SIGKILL'
            }

            const failed =
              testThrew ||
              testInfo.status !== testInfo.expectedStatus ||
              hasDataRace ||
              serverHealthError !== null ||
              pageErrors.length > 0

            if (failed) {
              const logArtifact = testInfo.outputPath('server.log')
              writeFileSync(logArtifact, serverLog, 'utf8')
              await testInfo.attach('server.log', { path: logArtifact, contentType: 'text/plain' })

              const upstreamArtifact = testInfo.outputPath('upstream-requests.json')
              writeFileSync(upstreamArtifact, JSON.stringify(upstreamRequests, null, 2), 'utf8')
              await testInfo.attach('upstream-requests.json', {
                path: upstreamArtifact,
                contentType: 'application/json',
              })

              const apiArtifact = testInfo.outputPath('api-responses.json')
              writeFileSync(apiArtifact, JSON.stringify(apiResponses, null, 2), 'utf8')
              await testInfo.attach('api-responses.json', {
                path: apiArtifact,
                contentType: 'application/json',
              })

              if (pageErrors.length > 0) {
                const errorsArtifact = testInfo.outputPath('page-errors.json')
                writeFileSync(errorsArtifact, JSON.stringify(pageErrors, null, 2), 'utf8')
                await testInfo.attach('page-errors.json', {
                  path: errorsArtifact,
                  contentType: 'application/json',
                })
              }
            } else {
              appendLiveSummary({
                title: testInfo.title,
                file: path
                  .relative(path.resolve(import.meta.dirname), testInfo.file)
                  .replaceAll('\\', '/'),
                project: testInfo.project.name,
                status: 'passed',
                realApiCount: apiResponses.length,
                upstreamRequestCount: upstreamRequests.length,
                upstreamPrompts: upstreamRequests.map((req) =>
                  req.messages
                    .filter((m) => m.role === 'user')
                    .map((m) => m.text)
                    .join('\n')
                ),
              })
            }
          } finally {
            server.cleanup()
          }
        }
      }
    }

    if (hasDataRace) {
      throw new Error('cmd/server reported WARNING: DATA RACE; inspect attached server.log')
    }
    if (serverHealthError) {
      throw new Error(`${serverHealthError}; inspect attached server.log`)
    }
    if (pageErrors.length > 0) {
      throw new Error(`Uncaught browser page error(s): ${pageErrors.join('\n')}`)
    }
  },
})

export { expect }
