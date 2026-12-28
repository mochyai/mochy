import { expect, test, type Page } from './fixtures/cdp'
import {
  branchMessages,
  installConversationApi,
  nativeAssistantRow,
  nativeUserRow,
  treeMap,
  treeMessages,
} from './fixtures/entries'

type RunStatus = 'running' | 'succeeded' | 'failed' | 'cancelled' | 'interrupted'

const treeId = 'tree-map-live-e2e'
const sessionId = 'map-live-e2e'

function run(status: RunStatus, runId = 'run-1', finalMessageId = 0) {
  return { run_id: runId, status, final_message_id: finalMessageId }
}

// A retry of the first question, running before its first reply is saved: it has
// no message of its own, only the end of its path.
const retrySession = 'map-live-retry'
const pendingRetry = {
  branch_id: retrySession,
  tree_id: treeId,
  title: '实时地图测试',
  last_message: '',
  pinned: false,
  created_at: '2026-10-21T00:00:02Z',
  updated_at: '2026-10-21T00:00:02Z',
  running: true,
  has_unread: false,
  unread_runs: [],
  active_run: { run_id: 'run-r', status: 'running', final_message_id: 0 },
  path_end: 1,
}

function branch(status: RunStatus, version: number, finalMessageId = 0, retrying = false) {
  const active = status === 'running' ? run(status, 'run-1', finalMessageId) : undefined
  const latest = status === 'running' ? active : run(status, 'run-1', finalMessageId)
  return {
    version,
    branches: [
      ...(retrying ? [pendingRetry] : []),
      {
        branch_id: sessionId,
        tree_id: treeId,
        title: '实时地图测试',
        last_message: status === 'running' ? '正在生成' : status === 'failed' ? '失败' : '完成',
        pinned: false,
        created_at: '2026-10-21T00:00:00Z',
        updated_at: '2026-10-21T00:00:00Z',
        running: status === 'running',
        has_unread: false,
        unread_runs: [],
        active_run: active,
        latest_run: latest,
      },
    ],
  }
}

function rows(includeReply: boolean) {
  return [
    nativeUserRow(sessionId, 1, '实时地图问题', {
      parentNo: 0,
      createdAt: '2026-10-21T00:00:00Z',
    }),
    ...(includeReply
      ? [
          nativeAssistantRow(sessionId, 2, '实时地图回答', {
            parentNo: 1,
            model: 'e2e-model',
            createdAt: '2026-10-21T00:00:01Z',
          }),
        ]
      : []),
  ]
}

async function installScenario(page: Page) {
  const state = {
    status: 'running' as RunStatus,
    version: 1,
    includeReply: false,
    retrying: false,
  }
  const snapshot = {
    get trees() {
      return {
        [treeId]: branch(state.status, state.version, state.includeReply ? 2 : 0, state.retrying),
      }
    },
  }
  await installConversationApi(page, snapshot, async (route, pathname, respond) => {
    if (pathname === `/api/trees/${treeId}/map` || pathname === `/api/trees/${sessionId}/map`)
      return route.fulfill({
        json: treeMap(
          treeId,
          sessionId,
          rows(state.includeReply),
          state.retrying
            ? [{ id: retrySession, parent: sessionId, head: 0, created_at: '2026-10-21T00:00:02Z' }]
            : []
        ),
      })
    if (
      pathname === `/api/trees/${treeId}/messages` ||
      pathname === `/api/trees/${sessionId}/messages`
    )
      return route.fulfill({ json: treeMessages(treeId, sessionId, rows(state.includeReply)) })
    if (pathname === `/api/branches/${sessionId}/messages`)
      return route.fulfill({ json: branchMessages(sessionId, treeId, rows(state.includeReply)) })
    if (pathname === `/api/branches/${sessionId}/events`)
      return route.fulfill({ status: 404, json: { error: 'run not found' } })
    if (pathname === '/api/activity/list')
      return route.fulfill({
        json: { trees: { [treeId]: branch(state.status, state.version) } },
      })
    if (pathname === '/api/models')
      return route.fulfill({
        json: [{ id: 'e2e-model', key: 'e2e-model', name: 'E2E Model', context_window: 8192 }],
      })
    if (pathname === '/api/agents')
      return route.fulfill({ json: { agents: [], default_config: { model: 'e2e-model' } } })
    return respond()
  })
  return state
}

test.describe('会话地图实时状态', () => {
  test('运行中显示占位节点，完成后平滑收敛到真实节点并保持镜头', async ({ page }) => {
    const state = await installScenario(page)
    await page.goto(`/chat/c/${sessionId}`)
    await expect(page.getByText('实时地图问题')).toBeVisible()

    const mapToggle = page.locator('[data-map-toggle]')
    await expect(mapToggle).toBeEnabled()
    await mapToggle.click()
    await expect(page.locator('.conversation-map')).toBeVisible()
    await expect(page.locator('[data-map-node="live:map-live-e2e:run-1"]')).toBeVisible({
      timeout: 5000,
    })
    // The running reply is written on its card: skeleton lines here, as this
    // client holds no stream for it.
    await expect(
      page.locator('[data-map-node="live:map-live-e2e:run-1"] .map-live-skeleton')
    ).toBeVisible()

    const zoomIn = page.locator('[aria-label="放大地图"]')
    await expect(zoomIn).toBeEnabled({ timeout: 5000 })
    await zoomIn.click()
    await page.waitForTimeout(700)
    const before = await page.locator('.map-grid pattern').getAttribute('patternTransform')

    state.status = 'succeeded'
    state.includeReply = true
    state.version++
    await expect(page.locator(`[data-map-node="${sessionId}-2"]`)).toBeVisible({
      timeout: 5000,
    })
    await expect(page.locator('.map-work-state.succeeded').first()).toContainText('已完成')
    await expect(page.locator('[data-map-node="live:map-live-e2e:run-1"]')).toHaveCount(0)
    const after = await page.locator('.map-grid pattern').getAttribute('patternTransform')
    expect(before).toBe(after)
  })

  test('移动端运行失败显示终态，不把失败节点误报为成功', async ({ page }) => {
    const state = await installScenario(page)
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto(`/chat/c/${sessionId}`)
    await page.locator('[data-map-toggle]').click()
    await expect(page.locator('.conversation-map')).toBeVisible()
    await expect(page.locator('.map-live-writing').first()).toBeVisible({ timeout: 5000 })

    state.status = 'failed'
    state.version++
    await expect(page.locator('.map-work-state.failed').first()).toContainText('失败', {
      timeout: 5000,
    })
    await expect(page.locator('.map-work-state.succeeded')).toHaveCount(0)
    await expect(page.locator('.conversation-map')).toHaveCSS('overflow', 'hidden')
    // The end state is held briefly, then the next sync lets the placeholder go.
    await expect(page.locator('[data-map-node="live:map-live-e2e:run-1"]')).toHaveCount(0, {
      timeout: 6000,
    })
  })

  test('打开一个早已失败的会话，不凭空出现终态占位', async ({ page }) => {
    const state = await installScenario(page)
    state.status = 'failed'
    await page.goto(`/chat/c/${sessionId}`)
    await page.locator('[data-map-toggle]').click()
    await expect(page.locator('.conversation-map')).toBeVisible()
    await expect(page.locator(`[data-map-node="${sessionId}-1"]`)).toBeVisible()
    // Sample without retrying: a ghost would show for the 3s end-state hold.
    for (let i = 0; i < 4; i++) {
      expect(await page.locator('[data-map-node^="live:"]').count()).toBe(0)
      await page.waitForTimeout(500)
    }
  })

  test('重试分支首条回复落库前，占位挂在它分出来的问题下', async ({ page }) => {
    const state = await installScenario(page)
    state.status = 'succeeded'
    state.includeReply = true
    await page.goto(`/chat/c/${sessionId}`)
    await page.locator('[data-map-toggle]').click()
    await expect(page.locator(`[data-map-node="${sessionId}-2"]`)).toBeVisible()
    state.retrying = true
    state.version++
    const pending = page.locator(`[data-map-node="live:${retrySession}:run-r"]`)
    await expect(pending).toBeVisible({ timeout: 5000 })
    // Its edge grows from the question it retries, beside the original reply.
    const from = async (id: string) => {
      const d = await page.locator(`[data-map-edge-base="${id}"]`).getAttribute('d')
      return d!
        .match(/^M([\d.-]+),([\d.-]+)/)!
        .slice(1)
        .map(Number)
    }
    await page.waitForTimeout(800)
    expect(await from(`live:${retrySession}:run-r`)).toEqual(await from(`${sessionId}-2`))
  })
})
