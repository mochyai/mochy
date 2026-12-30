import assert from 'node:assert/strict'
import test from 'node:test'
import { EXPECTED_CASES, verifyLiveReport } from './verify-live-report.mjs'

function reports() {
  const suites = EXPECTED_CASES.map(({ file, title, project }) => ({
    file,
    specs: [
      {
        title,
        ok: true,
        tests: [
          {
            projectName: project,
            status: 'expected',
            expectedStatus: 'passed',
            results: [{ status: 'passed', retry: 0 }],
          },
        ],
      },
    ],
  }))
  const report = {
    config: { projects: [{ name: 'chromium', retries: 0 }] },
    stats: { expected: suites.length, unexpected: 0, skipped: 0, flaky: 0 },
    errors: [],
    suites: [{ suites }],
  }
  const summary = {
    tests: EXPECTED_CASES.map(({ file, title, project, prompts, requiredPrompts }) => {
      const recordedPrompts = requiredPrompts ?? prompts ?? []
      return {
        file,
        title,
        project,
        status: 'passed',
        realApiCount: 3,
        upstreamRequestCount: recordedPrompts.length,
        upstreamPrompts: [...recordedPrompts],
      }
    }),
  }
  return { report, summary, suites, first: suites[0].specs[0].tests[0], traffic: summary.tests[0] }
}

test('matches nested results to traffic by scenario, independent of report order', () => {
  const { report, summary } = reports()
  summary.tests.reverse()
  verifyLiveReport(report, summary)
})

test('allows extra retry or probe requests for requiredPrompts scenarios in order', () => {
  const { report, summary } = reports()
  const chatLive = summary.tests.find((entry) => entry.title.startsWith('chat live i18n:'))
  assert.ok(chatLive)
  chatLive.upstreamPrompts.push('Trigger real upstream failure')
  chatLive.upstreamRequestCount = chatLive.upstreamPrompts.length
  verifyLiveReport(report, summary)

  chatLive.upstreamPrompts.pop()
  chatLive.upstreamPrompts.pop()
  chatLive.upstreamRequestCount = chatLive.upstreamPrompts.length
  assert.throws(() => verifyLiveReport(report, summary), /upstream traffic/)
})

for (const [name, corrupt, reason] of [
  [
    'unknown test without traffic',
    ({ suites }) => suites.push({ ...suites[0], file: 'extra.live.ts' }),
    /unknown execution/,
  ],
  [
    'duplicate in both reports',
    ({ suites, summary }) => {
      suites.push(suites[0])
      summary.tests.push(summary.tests[0])
    },
    /Duplicate/,
  ],
  ['missing result', ({ suites }) => suites.pop(), /Missing execution/],
  ['empty spec', ({ suites }) => (suites[0].specs[0].tests = []), /empty spec/],
  ['missing summary', ({ summary }) => summary.tests.pop(), /Missing traffic/],
  ['duplicate summary', ({ summary, traffic }) => summary.tests.push(traffic), /Duplicate/],
  ['unknown summary', ({ traffic }) => (traffic.file = 'other.live.ts'), /unknown traffic/],
  ['skipped summary', ({ traffic }) => (traffic.status = 'skipped'), /passing API/],
  ['zero API responses', ({ traffic }) => (traffic.realApiCount = 0), /passing API/],
  [
    'zero upstream requests',
    ({ traffic }) => (traffic.upstreamRequestCount = 0),
    /upstream traffic/,
  ],
  [
    'replayed first prompt',
    ({ traffic }) => (traffic.upstreamPrompts[1] = traffic.upstreamPrompts[0]),
    /upstream traffic/,
  ],
  ['missing configuration', ({ report }) => (report.config.projects = []), /zero retries/],
  ['failed stats', ({ report }) => report.stats.unexpected++, /suite results/],
  ['skipped stats', ({ report }) => report.stats.skipped++, /suite results/],
  ['runner error', ({ report }) => report.errors.push({ message: 'failure' }), /suite results/],
  ['flaky stats', ({ report }) => report.stats.flaky++, /suite results/],
  ['inflated pass count', ({ report }) => report.stats.expected++, /suite results/],
  ['configured retries', ({ report }) => report.config.projects[0].retries++, /zero retries/],
  ['second attempt', ({ first }) => first.results.push(first.results[0]), /one passing attempt/],
  ['retry only', ({ first }) => first.results[0].retry++, /one passing attempt/],
  ['skipped result', ({ first }) => (first.results[0].status = 'skipped'), /one passing attempt/],
]) {
  test(`rejects ${name}`, () => {
    const data = reports()
    corrupt(data)
    assert.throws(() => verifyLiveReport(data.report, data.summary), reason)
  })
}
