import type { Browser, BrowserContext, Page } from '@playwright/test'
import { expect, test, type LiveStack } from './fixtures'
import { startStreamProxy } from './streamProxy'
import { checkColdHistory, isHistoryResponse, sendImageFollowUp } from './followUp'
import { LIVE_MODEL_NAME, LIVE_UPSTREAM_ID } from './serverHarness'

async function openFreshDraft(page: Page, baseUrl: string): Promise<void> {
  await page.goto(baseUrl)
  const newChatButton = page.getByRole('button', { name: '新建对话' })
  await expect(newChatButton).toBeVisible()
  await newChatButton.click()

  const responder = page.getByTestId('responder')
  await expect(responder).toBeEnabled()
  await expect(responder).toContainText(LIVE_MODEL_NAME)
  await expect(page.getByRole('textbox', { name: '消息' })).toBeVisible()
}

async function openCacheFreeContext(
  browser: Browser,
  sourcePage: Page,
  liveStack: LiveStack,
  proxy?: { server: string }
): Promise<{ context: BrowserContext; page: Page; cleanup: () => Promise<void> }> {
  const cookies = await sourcePage.context().cookies()
  const context = await browser.newContext({
    proxy,
    serviceWorkers: 'block',
    viewport: { width: 1280, height: 800 },
  })
  if (cookies.length > 0) {
    await context.addCookies(cookies)
  }
  const page = await context.newPage()
  const detach = liveStack.observePage(page)
  return {
    context,
    page,
    cleanup: async () => {
      detach()
      await context.close()
    },
  }
}

test('streams a reply end-to-end and persists history to server', async ({
  browser,
  page,
  liveStack,
}) => {
  const prompt = 'Live smoke prompt alpha'
  const firstChunk = 'LIVE_STREAM_PART_ONE '
  const secondChunk = 'LIVE_STREAM_PART_TWO'
  const fullReply = `${firstChunk}${secondChunk}`

  const handle = liveStack.upstream.enqueue({
    chunks: [firstChunk, secondChunk],
    holdAfterChunk: 0,
  })

  await openFreshDraft(page, liveStack.server.baseUrl)

  const composer = page.getByRole('textbox', { name: '消息' })
  await composer.fill(prompt)
  await page.getByRole('button', { name: '发送消息' }).click()

  await handle.reached
  await expect(page).toHaveURL(/\/chat\/c\/[^/]+$/)
  const conversationUrl = page.url()

  const stopButton = page.getByRole('button', { name: '停止生成' })
  await expect(stopButton).toBeVisible()
  await expect(page.locator('[data-message-id]', { hasText: firstChunk.trim() })).toBeVisible()
  await expect(page.getByTestId('message-sender')).toContainText(LIVE_MODEL_NAME)
  await expect(page.locator('[data-message-id]', { hasText: secondChunk })).toHaveCount(0)

  handle.release()
  const closed = await handle.closed
  expect(closed.aborted).toBe(false)

  await expect(page.locator('[data-message-id]', { hasText: fullReply })).toHaveCount(1)
  await expect(stopButton).toBeHidden()

  await page.reload()
  await expect(page.getByTestId('conversation-history-loading')).toBeHidden()

  const messageRows = page.locator('[data-message-id]')
  await expect(messageRows).toHaveCount(2)
  await expect(messageRows.nth(0)).toContainText(prompt)
  await expect(messageRows.nth(1)).toContainText(fullReply)
  await expect(messageRows.locator('[data-message-text]')).toHaveText([prompt, fullReply])

  // Verify persistence in a brand-new, cache-free browser context so local
  // storage or IndexedDB caches cannot mask a failed server persistence write.
  const proxy = await startStreamProxy(liveStack.server.baseUrl)
  let followUp
  try {
    const fresh = await openCacheFreeContext(browser, page, liveStack, { server: proxy.server })
    try {
      const branch = new URL(conversationUrl).pathname.split('/').at(-1)
      const historyPromise = fresh.page.waitForResponse((response) =>
        isHistoryResponse(response, liveStack.server.baseUrl)
      )
      const selectionPromise = fresh.page.waitForResponse(
        (response) =>
          response.request().method() === 'GET' &&
          new URL(response.url()).pathname === `/api/branches/${branch}/agent-selection`
      )
      await fresh.page.goto(conversationUrl)
      const [historyResponse, selectionResponse] = await Promise.all([
        historyPromise,
        selectionPromise,
      ])
      expect(historyResponse.status()).toBe(200)
      expect(selectionResponse.status()).toBe(200)
      const historyBody = await historyResponse.text()
      expect(historyBody).toContain(prompt)
      expect(historyBody).toContain(fullReply)

      await expect(fresh.page.getByTestId('conversation-history-loading')).toBeHidden()
      const freshRows = fresh.page.locator('[data-message-id]')
      await expect(freshRows).toHaveCount(2)
      await expect(freshRows.nth(0)).toContainText(prompt)
      await expect(freshRows.nth(1)).toContainText(fullReply)
      await expect(fresh.page.locator('[data-message-id]', { hasText: prompt })).toHaveCount(1)
      await expect(fresh.page.locator('[data-message-id]', { hasText: fullReply })).toHaveCount(1)
      await expect(fresh.page.getByRole('button', { name: '停止生成' })).toBeHidden()

      await expect(freshRows.nth(1).getByTestId('message-sender')).toContainText(LIVE_MODEL_NAME)
      const upstreamRequests = liveStack.upstream.requests()
      expect(upstreamRequests).toHaveLength(1)
      expect(upstreamRequests[0]?.model).toBe(LIVE_UPSTREAM_ID)
      expect(
        upstreamRequests[0]?.messages.some((m) => m.role === 'user' && m.text.includes(prompt))
      ).toBe(true)
      followUp = await sendImageFollowUp(fresh.page, liveStack, proxy, prompt, fullReply)
    } finally {
      await fresh.cleanup()
    }
  } finally {
    await proxy.close()
  }

  const cold = await openCacheFreeContext(browser, page, liveStack)
  try {
    await checkColdHistory(cold.page, conversationUrl, followUp.previous, followUp.imageKey)
  } finally {
    await cold.cleanup()
  }
  expect(liveStack.upstream.requests()).toHaveLength(2)
  expect(liveStack.apiResponses.length).toBeGreaterThan(0)
  expect(liveStack.unexpectedApiErrors()).toEqual([])
  expect(liveStack.pageErrors).toEqual([])
})

async function expectStopped(page: Page, prompt: string, partial: string) {
  await expect(page.locator('[data-message-id] [data-message-text]')).toHaveText([prompt, partial])
  // The visible label and the screen-reader status are separate elements.
  await expect(
    page.locator('[aria-hidden="true"]').getByText('本轮已停止', { exact: true })
  ).toBeVisible()
  await expect(page.getByRole('button', { name: '继续运行' })).toBeVisible()
}

async function continueStoppedReply(
  page: Page,
  stack: LiveStack,
  prompt: string,
  partial: string,
  answer: string
) {
  const url = page.url()
  const branch = new URL(url).pathname.split('/').at(-1)
  const handle = stack.upstream.enqueue({ chunks: [answer], holdAfterChunk: 0 })
  const [admission] = await Promise.all([
    page.waitForResponse(
      (res) =>
        res.request().method() === 'POST' &&
        new URL(res.url()).pathname === `/api/branches/${branch}/continue`
    ),
    page.getByRole('button', { name: '继续运行' }).click(),
  ])
  expect(admission.status()).toBe(202)
  const stop = page.getByRole('button', { name: '停止生成' })
  const text = page.locator('[data-message-id] [data-message-text]')
  try {
    await expect(stop).toBeVisible()
    await expect(text.last()).toHaveText(answer)
    await expect(text.last()).toBeVisible()
  } finally {
    handle.release()
  }
  expect((await handle.closed).aborted).toBe(false)
  await expect(stop).toBeHidden()
  await expect(page).toHaveURL(url)
  const requests = stack.upstream.requests()
  expect(requests).toHaveLength(2)
  for (const request of requests) {
    const questions = request.messages
      .filter((m) => m.role === 'user')
      .map((m) => m.text)
      .join('\n')
    expect(questions.match(new RegExp(prompt, 'g'))).toEqual([prompt])
  }
  expect(requests[1]!.messages.some((m) => m.text.includes(partial))).toBe(false)
}

async function expectContinued(page: Page, prompt: string, partial: string, answer: string) {
  const text = page.locator('[data-message-id] [data-message-text]')
  await expect(text).toHaveText([prompt, partial, answer])
  await expect(page.getByRole('button', { name: '停止生成' })).toBeHidden()
  await expect(page.getByRole('button', { name: '继续运行' })).toBeHidden()
  await expect(page.getByText(/本轮已停止|本轮运行已中断|本轮运行失败/)).toHaveCount(0)
  await expect(text.last()).toBeVisible()
  const toggle = page.getByRole('button', { name: '已中断的输出' })
  await expect(toggle).toHaveAttribute('aria-expanded', 'false')
  await expect(text.nth(1)).toBeHidden()
  await toggle.click()
  await expect(text.nth(1)).toBeVisible()
  await expect(text).toHaveText([prompt, partial, answer])
}

test('stops a live stream mid-flight and preserves terminal state across reload', async ({
  browser,
  page,
  liveStack,
}) => {
  const prompt = 'Live stop prompt beta'
  const partialChunk = 'PARTIAL_BEFORE_STOP '
  const withheldChunk = 'NEVER_DELIVERED_TAIL'
  const answer = 'Reply after continuing'

  const handle = liveStack.upstream.enqueue({
    chunks: [partialChunk, withheldChunk],
    holdAfterChunk: 0,
  })

  await openFreshDraft(page, liveStack.server.baseUrl)

  const composer = page.getByRole('textbox', { name: '消息' })
  await composer.fill(prompt)
  await page.getByRole('button', { name: '发送消息' }).click()

  await handle.reached
  await expect(page).toHaveURL(/\/chat\/c\/[^/]+$/)
  const conversationUrl = page.url()

  const stopButton = page.getByRole('button', { name: '停止生成' })
  await expect(stopButton).toBeVisible()
  await expect(page.locator('[data-message-id]', { hasText: partialChunk.trim() })).toBeVisible()

  await stopButton.click()

  const closed = await handle.closed
  expect(closed.aborted).toBe(true)

  await expect(stopButton).toBeHidden()
  await expect(page.locator('[data-message-id]', { hasText: withheldChunk })).toHaveCount(0)
  await expect(composer).toBeEnabled()
  await expectStopped(page, prompt, partialChunk.trim())

  await page.reload()
  await expect(page.getByTestId('conversation-history-loading')).toBeHidden()

  await expect(page.locator('[data-message-id]', { hasText: prompt })).toHaveCount(1)
  await expect(page.locator('[data-message-id]', { hasText: partialChunk.trim() })).toHaveCount(1)
  await expect(page.locator('[data-message-id]', { hasText: withheldChunk })).toHaveCount(0)
  await expect(stopButton).toBeHidden()

  await expectStopped(page, prompt, partialChunk.trim())
  const branch = new URL(conversationUrl).pathname.split('/').at(-1)
  const stopped = [
    { branch_id: branch, node: { role: 'user', parts: [{ t: 'text', text: prompt }] } },
    {
      branch_id: branch,
      node: { role: 'assistant', incomplete: true, parts: [{ t: 'text', text: partialChunk }] },
    },
  ]
  async function loadHistory(target: Page) {
    const [history] = await Promise.all([
      target.waitForResponse(
        (res) =>
          isHistoryResponse(res, liveStack.server.baseUrl) &&
          new URL(res.url()).pathname === `/api/branches/${branch}/messages`
      ),
      target.goto(conversationUrl),
    ])
    expect(history.status()).toBe(200)
    const body = await history.text()
    expect(body).toContain(prompt)
    expect(body).toContain(partialChunk.trim())
    expect(body).not.toContain(withheldChunk)
    return JSON.parse(body).messages
  }
  const fresh = await openCacheFreeContext(browser, page, liveStack)
  try {
    expect(await loadHistory(fresh.page)).toMatchObject(stopped)
    await expect(fresh.page.getByTestId('conversation-history-loading')).toBeHidden()
    const freshRows = fresh.page.locator('[data-message-id]')
    await expect(freshRows).toHaveCount(2)
    await expect(freshRows.nth(0)).toContainText(prompt)
    await expect(freshRows.nth(1)).toContainText(partialChunk.trim())
    await expect(fresh.page.locator('[data-message-id]', { hasText: withheldChunk })).toHaveCount(0)
    await expect(fresh.page.getByRole('button', { name: '停止生成' })).toBeHidden()
    await expectStopped(fresh.page, prompt, partialChunk.trim())
    expect(liveStack.upstream.requests()).toHaveLength(1)
    await continueStoppedReply(fresh.page, liveStack, prompt, partialChunk.trim(), answer)
    await expectContinued(fresh.page, prompt, partialChunk.trim(), answer)
    await fresh.page.reload()
    await expectContinued(fresh.page, prompt, partialChunk.trim(), answer)
  } finally {
    await fresh.cleanup()
  }

  const cold = await openCacheFreeContext(browser, page, liveStack)
  try {
    expect(await loadHistory(cold.page)).toMatchObject([
      ...stopped,
      { branch_id: branch, node: { role: 'assistant', parts: [{ t: 'text', text: answer }] } },
    ])
    await expectContinued(cold.page, prompt, partialChunk.trim(), answer)
  } finally {
    await cold.cleanup()
  }

  const upstreamRequests = liveStack.upstream.requests()
  expect(upstreamRequests).toHaveLength(2)
  expect(upstreamRequests[0]?.aborted).toBe(true)
  expect(liveStack.apiResponses.length).toBeGreaterThan(0)
  expect(liveStack.unexpectedApiErrors()).toEqual([])
  expect(liveStack.pageErrors).toEqual([])
})

test('reconnects to an active stream after browser disconnect without duplicating messages', async ({
  browser,
  page,
  liveStack,
}) => {
  const prompt = 'Live reconnect prompt gamma'
  const firstChunk = 'RECONNECT_PART_ONE '
  const secondChunk = 'RECONNECT_PART_TWO'
  const fullReply = `${firstChunk}${secondChunk}`

  const handle = liveStack.upstream.enqueueSplitReply(firstChunk, secondChunk)

  await openFreshDraft(page, liveStack.server.baseUrl)

  const composer = page.getByRole('textbox', { name: '消息' })
  await composer.fill(prompt)
  await page.getByRole('button', { name: '发送消息' }).click()

  await handle.reached
  await expect(page).toHaveURL(/\/chat\/c\/[^/]+$/)
  const conversationUrl = page.url()

  await expect(page.getByRole('button', { name: '停止生成' })).toBeVisible()
  await expect(page.locator('[data-message-id]', { hasText: firstChunk.trim() })).toBeVisible()
  await expect(page.locator('[data-message-id]', { hasText: secondChunk })).toHaveCount(0)

  // Disconnect the original browser page while the upstream stream is still held
  // mid-flight, then reattach from a fresh cache-free context before releasing.
  const cookies = await page.context().cookies()
  await page.goto('about:blank')

  const reconnected = await browser.newContext({
    serviceWorkers: 'block',
    viewport: { width: 1280, height: 800 },
  })
  if (cookies.length > 0) {
    await reconnected.addCookies(cookies)
  }
  const reconnectPage = await reconnected.newPage()
  const detach = liveStack.observePage(reconnectPage)
  try {
    await reconnectPage.goto(conversationUrl)

    const reconnectStopButton = reconnectPage.getByRole('button', { name: '停止生成' })
    await expect(reconnectStopButton).toBeVisible()
    await expect(
      reconnectPage.locator('[data-message-id]', { hasText: firstChunk.trim() })
    ).toBeVisible()
    await expect(reconnectPage.locator('[data-message-id]', { hasText: secondChunk })).toHaveCount(
      0
    )

    const rows = reconnectPage.locator('[data-message-id]')
    handle.release()
    try {
      await expect(rows.locator('[data-message-text]')).toHaveText([prompt, fullReply])
      await expect(reconnectStopButton).toBeVisible()
    } finally {
      handle.finish()
    }
    const closed = await handle.closed
    expect(closed.aborted).toBe(false)

    await expect(reconnectStopButton).toBeHidden()
    await expect(rows.locator('[data-message-text]')).toHaveText([prompt, fullReply])
    await expect(rows).toHaveCount(2)
    await expect(rows.nth(0)).toContainText(prompt)
    await expect(rows.nth(1)).toContainText(fullReply)
    await expect(reconnectPage.locator('[data-message-id]', { hasText: prompt })).toHaveCount(1)
    await expect(reconnectPage.locator('[data-message-id]', { hasText: fullReply })).toHaveCount(1)
  } finally {
    detach()
    await reconnected.close()
  }

  const upstreamRequests = liveStack.upstream.requests()
  expect(upstreamRequests).toHaveLength(1)
  expect(
    upstreamRequests[0]?.messages.some((m) => m.role === 'user' && m.text.includes(prompt))
  ).toBe(true)
  expect(liveStack.apiResponses.length).toBeGreaterThan(0)
  expect(liveStack.unexpectedApiErrors()).toEqual([])
  expect(liveStack.pageErrors).toEqual([])
})
