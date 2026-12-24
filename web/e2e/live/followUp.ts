import type { Page, Response } from '@playwright/test'
import { expect, type LiveStack } from './fixtures'
import { LIVE_MODEL_NAME, LIVE_UPSTREAM_ID } from './serverHarness'
import type { startStreamProxy } from './streamProxy'

const png =
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC'
const question = 'Live image follow-up'
const head = 'Image reply starts'
const tail = 'and finishes'
const answer = `${head} ${tail}`

async function uploadImage(page: Page) {
  const responder = page.getByTestId('responder')
  await expect(responder).toBeEnabled()
  await expect(responder).toContainText(LIVE_MODEL_NAME)
  // Wait for the responder pill's width spring to rest so it cannot shift the
  // adjacent upload button out from under the pointer between mousedown and mouseup.
  await expect.poll(() => responder.evaluate((el) => (el as HTMLElement).style.width)).toBe('')
  const uploadButton = page.getByRole('button', { name: /^上传(文件或)?图片$/ })
  await expect(uploadButton).toBeVisible()
  await expect(uploadButton).toBeEnabled()
  const [chooser] = await Promise.all([page.waitForEvent('filechooser'), uploadButton.click()])
  const presign = page.waitForResponse(
    (res) =>
      res.request().method() === 'POST' &&
      new URL(res.url()).pathname === '/api/files/presign-upload'
  )
  const uploaded = page.waitForResponse(
    (res) =>
      res.request().method() === 'PUT' && res.request().headers()['content-type'] === 'image/png'
  )
  await chooser.setFiles({
    name: 'red.png',
    mimeType: 'image/png',
    buffer: Buffer.from(png, 'base64'),
  })
  const signed = await presign
  expect(signed.status()).toBe(200)
  const { upload_url, s3_key } = await signed.json()
  expect(s3_key).toBeTruthy()
  const put = await uploaded
  expect(put.url()).toBe(new URL(upload_url, page.url()).href)
  expect(put.ok()).toBe(true)
  await expect(page.getByAltText('red.png')).toBeVisible()
  return s3_key as string
}

export async function sendImageFollowUp(
  page: Page,
  stack: LiveStack,
  proxy: Awaited<ReturnType<typeof startStreamProxy>>,
  prompt: string,
  firstAnswer: string
) {
  const url = page.url()
  const originalPage = await page.evaluate(() => performance.timeOrigin)
  const branch = new URL(url).pathname.split('/').at(-1)
  const path = `/api/branches/${branch}`
  const imageKey = await uploadImage(page)
  const handle = stack.upstream.enqueueSplitReply(head + ' ', tail)
  await page.getByRole('textbox', { name: '消息' }).fill(question)
  const admitted = page.waitForResponse(
    (res) => res.request().method() === 'POST' && new URL(res.url()).pathname === path + '/messages'
  )
  await page.getByRole('button', { name: '发送消息' }).click()
  const admission = await admitted
  expect(admission.status()).toBe(202)
  expect(admission.request().postDataJSON().message.parts).toContainEqual(
    expect.objectContaining({
      t: 'image',
      key: imageKey,
      mime: 'image/png',
    })
  )
  await handle.reached

  const requests = stack.upstream.requests()
  expect(requests).toHaveLength(2)
  const previous = [prompt, firstAnswer, question] as const
  // Context snapshots can add user messages. Select only the three known turns,
  // retaining their wire order, roles and multiplicity.
  const turns = requests[1]!.messages.filter((m) => previous.some((text) => m.text.includes(text)))
  expect(turns).toMatchObject([
    { role: 'user', text: expect.stringContaining(prompt) },
    { role: 'assistant', text: expect.stringContaining(firstAnswer) },
    {
      role: 'user',
      text: expect.stringContaining(question),
      images: [`data:image/png;base64,${png}`],
    },
  ])

  const rows = page.locator('[data-message-id]')
  const stop = page.getByRole('button', { name: '停止生成' })
  await expect(rows).toHaveCount(4)
  await expect(rows.nth(3)).toContainText(head)
  await expect(stop).toBeVisible()
  const resumed = page.waitForResponse((res) => new URL(res.url()).pathname === path + '/events')
  proxy.endStream(path + '/events')
  const stream = await resumed
  expect(stream.status()).toBe(200)
  expect(stream.request().headers()['last-event-id']).toBeTruthy()
  await expect(stop).toBeVisible()
  await expect(rows.nth(3)).toContainText(head)
  await expect(rows.nth(3)).not.toContainText(tail)
  handle.release()
  // A finished reconnect reloads history, which can hide a lost or repeated delta.
  try {
    await expect(rows.locator('[data-message-text]')).toHaveText([...previous, answer])
    await expect(stop).toBeVisible()
  } finally {
    handle.finish()
  }
  expect((await handle.closed).aborted).toBe(false)
  await expect(stop).toBeHidden()
  await expect(page).toHaveURL(url)
  expect(await page.evaluate(() => performance.timeOrigin)).toBe(originalPage)
  await checkTurns(page, previous)
  return { previous, imageKey }
}

async function checkTurns(page: Page, previous: readonly [string, string, string]) {
  const rows = page.locator('[data-message-id]')
  await expect(rows).toHaveCount(4)
  await expect(rows.locator('[data-message-text]')).toHaveText([...previous, answer])
  await expect(page.getByText(/本轮已停止|本轮运行已中断|本轮运行失败/)).toHaveCount(0)
  await expect(rows.nth(3).getByTestId('message-sender')).toContainText(LIVE_MODEL_NAME)
  await expect(page.getByRole('button', { name: '停止生成' })).toBeHidden()
  await expect(page.getByRole('textbox', { name: '消息' })).toBeEnabled()
}

export function isHistoryResponse(response: Response, serverBaseUrl: string): boolean {
  if (response.request().method() !== 'GET') return false
  const url = new URL(response.url())
  if (url.origin !== serverBaseUrl) return false
  return /^\/api\/(branches|trees)\/[^/]+\/messages$/.test(url.pathname)
}

export async function checkColdHistory(
  page: Page,
  conversationUrl: string,
  previous: readonly [string, string, string],
  imageKey: string
) {
  const origin = new URL(conversationUrl).origin
  const history = page.waitForResponse((res) => isHistoryResponse(res, origin))
  await page.goto(conversationUrl)
  const response = await history
  expect(response.status()).toBe(200)
  const body = await response.json()
  const messages =
    body.messages ?? body.branches.flatMap((branch: { messages: unknown[] }) => branch.messages)
  const text = (value: string) => expect.objectContaining({ t: 'text', text: value })
  expect(messages).toMatchObject([
    { node: { role: 'user', parts: [text(previous[0])] } },
    {
      node: {
        role: 'assistant',
        parts: [text(previous[1])],
        origin: { upstream: LIVE_UPSTREAM_ID },
      },
    },
    {
      node: {
        role: 'user',
        parts: expect.arrayContaining([
          text(question),
          expect.objectContaining({ t: 'image', key: imageKey }),
        ]),
      },
    },
    { node: { role: 'assistant', parts: [text(answer)] } },
  ])
  await checkTurns(page, previous)
  const image = page.locator('[data-message-id]').nth(2).getByTestId('chat-image').locator('img')
  await expect(image).toBeVisible()
  expect(
    await image.evaluate(async (img: HTMLImageElement) => {
      await img.decode()
      const canvas = document.createElement('canvas')
      const context = canvas.getContext('2d')!
      context.drawImage(img, 0, 0)
      return [img.naturalWidth, img.naturalHeight, ...context.getImageData(0, 0, 1, 1).data]
    })
  ).toEqual([1, 1, 255, 0, 0, 255])
}
