import type { Locator, Page } from '@playwright/test'
import { test, expect } from './fixtures/cdp'
import { extractUserText, installAgentApi } from './fixtures/agent-api'
import {
  nativeAssistantRow,
  nativeToolRow,
  nativeUserRow,
  type NativeMessagePart,
} from './fixtures/entries'

// 1x1 valid PNG data URLs for deterministic offline image rendering in Playwright.
const TINY_PNG =
  'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII='
const PNG_RED =
  'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFBQIAX8jx0gAAAABJRU5ErkJggg=='
const PNG_BLUE =
  'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPj/HwADBwIAMCbHYQAAAABJRU5ErkJggg=='
const PNG_GREEN =
  'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGNg+M8AAAICAQB7CYF4AAAAAElFTkSuQmCC'
const GENERATED_URLS = [TINY_PNG, PNG_RED, PNG_BLUE, PNG_GREEN]

const IMAGE_MODELS = [
  {
    id: 'model-a',
    key: 'model-a',
    name: 'Claude Sonnet',
    description: '',
    position: 0,
    version: 1,
    priority: { enabled: false },
    thinking_levels: ['off', 'low', 'medium', 'high'],
    modalities: { in: ['text', 'image'], out: ['text'] },
    supports_tools: true,
  },
  {
    id: 'gpt-image',
    key: 'gpt-image',
    name: 'GPT Image',
    description: '',
    position: 1,
    version: 1,
    priority: { enabled: false },
    modalities: { in: ['text', 'image'], out: ['image'] },
    supports_tools: false,
    official_image_capabilities: {
      aspect_ratios: ['1:1', '16:9'],
      qualities: ['medium', 'high'],
      backgrounds: ['opaque', 'transparent'],
      max_n: 4,
      max_input_images: 4,
    },
  },
  {
    id: 'imagen-t2i',
    key: 'imagen-t2i',
    name: 'Imagen T2I',
    description: '',
    position: 2,
    version: 1,
    priority: { enabled: false },
    modalities: { in: ['text'], out: ['image'] },
    supports_tools: false,
    official_image_capabilities: {
      aspect_ratios: ['1:1', '16:9'],
      max_n: 4,
      max_input_images: 0,
    },
  },
]

interface ImageFixtureOptions {
  /** Drops the first image run stream mid-flight after emitting this many images. */
  dropStreamAfterImages?: number
  /** Holds the first image run stream open after RUN_STARTED until `__finishHeldStream` runs. */
  holdRun?: boolean
}

function formatSse(events: Array<{ id?: string; data: unknown }>, done = true): string {
  return (
    events
      .map((e) => `${e.id ? `id: ${e.id}\n` : ''}data: ${JSON.stringify(e.data)}\n\n`)
      .join('') + (done ? 'data: [DONE]\n\n' : '')
  )
}

async function installStreamControlHook(page: Page) {
  await page.addInitScript(() => {
    const realFetch = window.fetch.bind(window)
    window.fetch = async (input, init) => {
      const res = await realFetch(input, init)
      if (res.headers.get('x-e2e-drop-after-body') === '1') {
        const text = await res.text()
        let sent = false
        const body = new ReadableStream<Uint8Array>({
          pull(controller) {
            if (!sent) {
              sent = true
              controller.enqueue(new TextEncoder().encode(text))
              return
            }
            controller.error(new TypeError('Failed to fetch'))
          },
        })
        return new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' } })
      }
      if (res.headers.get('x-e2e-hold-stream') === '1') {
        const head = await res.text()
        let stage = 0
        let resolveTail: ((tail: string) => void) | undefined
        let pendingTail: string | undefined
        ;(window as unknown as { __finishHeldStream?: (tail: string) => void }).__finishHeldStream =
          (tail: string) => {
            if (resolveTail) resolveTail(tail)
            else pendingTail = tail
          }
        const body = new ReadableStream<Uint8Array>({
          async pull(controller) {
            if (stage === 0) {
              stage = 1
              controller.enqueue(new TextEncoder().encode(head))
              return
            }
            if (stage === 1) {
              stage = 2
              const tail =
                pendingTail !== undefined
                  ? pendingTail
                  : await new Promise<string>((resolve) => {
                      resolveTail = resolve
                    })
              if (tail) controller.enqueue(new TextEncoder().encode(tail))
              controller.close()
            }
          },
        })
        return new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' } })
      }
      return res
    }
  })
}

async function installImageFixtures(page: Page, opts: ImageFixtureOptions = {}) {
  if (opts.dropStreamAfterImages || opts.holdRun) {
    await installStreamControlHook(page)
  }
  const { histories } = await installAgentApi(page, IMAGE_MODELS)
  const sentBodies: Array<{ path: string; body: Record<string, unknown> }> = []
  const runEvents = new Map<string, { body: string; headers?: Record<string, string> }>()
  const resumeEvents = new Map<string, string>()
  const reconnectHeaders: string[] = []
  const inboxItems: Array<Record<string, unknown>> = []
  const committedSelections = new Map<
    string,
    { run_id: string; selection: Record<string, unknown>; mode: 'agent' | 'chat' }
  >()
  const lastAgentSelections = new Map<string, Record<string, unknown>>()
  const recordCommittedSelection = (
    branchId: string,
    runId: string,
    agent: Record<string, unknown> | undefined
  ) => {
    if (!agent || !Object.keys(agent).length) return
    const isAgent =
      !!agent.inline || (!!agent.preset_id && agent.preset_id !== 'builtin:chat' && !agent.chat)
    const mode: 'agent' | 'chat' = isAgent ? 'agent' : 'chat'
    committedSelections.set(branchId, { run_id: runId, selection: agent, mode })
    if (mode === 'agent') lastAgentSelections.set(branchId, agent)
  }
  let inboxSeq = 0
  let droppedOnce = false
  let heldOnce = false

  await page.route('**/api/tools', (r) =>
    r.fulfill({ json: { tools: [], groups: ['web', 'runner', 'image'] } })
  )
  await page.route('**/api/branches/*/inbox', (r) => r.fulfill({ json: { items: inboxItems } }))
  await page.route('**/api/branches/*/agent-selection', (route) => {
    if (route.request().method() !== 'GET') return route.fallback()
    const branchId = decodeURIComponent(new URL(route.request().url()).pathname.split('/')[3] ?? '')
    const committed = committedSelections.get(branchId)
    if (!committed) return route.fallback()
    const inactive = committed.mode === 'chat' ? lastAgentSelections.get(branchId) : undefined
    return route.fulfill({
      json: {
        from: 'run',
        version: 0,
        run_id: committed.run_id,
        selection: committed.selection,
        ...(inactive ? { inactive_agent: inactive } : {}),
      },
    })
  })

  const imageCountOf = (agent: Record<string, unknown>) => {
    const params = (agent.image_params ?? {}) as Record<string, unknown>
    const raw = typeof params.n === 'number' ? params.n : 1
    return Math.max(1, Math.min(GENERATED_URLS.length, raw))
  }

  const handleImageRun = (
    branchId: string,
    treeId: string,
    runId: string,
    execId: string,
    agent: Record<string, unknown>,
    seq: number
  ) => {
    const msgId = `img-reply-${seq}`
    const imageParams = (agent.image_params ?? {}) as Record<string, unknown>
    const count = imageCountOf(agent)
    const urls = GENERATED_URLS.slice(0, count)
    const started = {
      type: 'RUN_STARTED',
      threadId: treeId,
      sessionId: branchId,
      runId,
      execId,
      mode: 'chat',
      model: 'gpt-image',
      imageParams: {
        ...(imageParams.aspect_ratio ? { aspectRatio: imageParams.aspect_ratio } : {}),
        ...(imageParams.n ? { n: imageParams.n } : {}),
      },
    }
    const imageEvents = urls.map((url, idx) => ({
      type: 'CUSTOM',
      name: 'image_content',
      value: {
        messageId: msgId,
        url,
        s3_key: `images/generated/${msgId}-${idx}.png`,
        mime_type: 'image/png',
        ref: `attachment:/${msgId}/${idx}`,
        origin_key: `key:images/generated/${msgId}-${idx}.png`,
      },
    }))
    const displayEvent = {
      type: 'CUSTOM',
      name: 'message_display',
      value: {
        messageId: msgId,
        image_gen: {
          model: 'gpt-image',
          model_name: 'GPT Image',
          ...(Object.keys(imageParams).length ? { params: imageParams } : {}),
        },
      },
    }
    const finished = { type: 'RUN_FINISHED', threadId: treeId, runId }

    if (opts.holdRun && !heldOnce) {
      heldOnce = true
      runEvents.set(runId, {
        body: formatSse([{ id: '1.1', data: started }], false),
        headers: { 'x-e2e-hold-stream': '1' },
      })
      return { msgId, urls }
    }

    if (opts.dropStreamAfterImages && !droppedOnce && count > opts.dropStreamAfterImages) {
      droppedOnce = true
      const splitAt = opts.dropStreamAfterImages
      const head = [
        { id: '1.1', data: started },
        ...imageEvents.slice(0, splitAt).map((data, i) => ({ id: `1.${i + 2}`, data })),
      ]
      // Replay the last delivered image alongside the remaining ones to prove both
      // zero-loss resume and ref-based deduplication.
      const replayEvent = imageEvents[splitAt - 1]
      const tail = [
        { data: started },
        ...(replayEvent ? [{ id: `1.${splitAt + 1}`, data: replayEvent }] : []),
        ...imageEvents.slice(splitAt).map((data, i) => ({ id: `1.${splitAt + 2 + i}`, data })),
        { id: `1.${count + 2}`, data: displayEvent },
        { id: `1.${count + 3}`, data: finished },
      ]
      runEvents.set(runId, {
        body: formatSse(head, false),
        headers: { 'x-e2e-drop-after-body': '1' },
      })
      resumeEvents.set(branchId, formatSse(tail, true))
      return { msgId, urls }
    }

    const events = [started, ...imageEvents, displayEvent, finished]
    runEvents.set(runId, {
      body: formatSse(
        events.map((data, i) => ({ id: `1.${i + 1}`, data })),
        true
      ),
    })
    return { msgId, urls }
  }

  const lookupQuotedImage = (branchId: string, quotedRef: string) => {
    for (const row of histories.get(branchId) ?? []) {
      for (const part of row.node.parts) {
        if (part.t === 'image' && part.ref === quotedRef) return part
      }
    }
    return undefined
  }

  // The turn as the server stores it: the client re-reads history when the run ends.
  const recordImageTurn = (
    branchId: string,
    body: Record<string, unknown>,
    msgId: string,
    urls: string[] = [TINY_PNG]
  ) => {
    const history = histories.get(branchId) ?? []
    const userNo = (history.at(-1)?.no ?? 0) + 1
    const userId =
      typeof body.client_id === 'string' && body.client_id ? body.client_id : `u-${userNo}`
    const userRow = nativeUserRow(branchId, userNo, extractUserText(body.message), {
      parentNo: history.at(-1)?.no ?? 0,
      ...(typeof body.client_id === 'string' ? { clientId: body.client_id } : {}),
    })
    userRow.node.id = userId
    const sentParts = ((body.message as { parts?: unknown[] } | undefined)?.parts ?? []) as Array<
      Record<string, unknown>
    >
    let imgIdx = 0
    for (const part of sentParts) {
      const quoted = part.quoted as { node?: string; idx?: number } | undefined
      if (part.t === 'image' && quoted?.node && typeof quoted.idx === 'number') {
        const quotedRef = `attachment:/${quoted.node}/${quoted.idx}`
        const original = lookupQuotedImage(branchId, quotedRef)
        userRow.node.parts.push({
          t: 'image',
          key: original?.key ?? `images/quoted/${quoted.node}-${quoted.idx}.png`,
          url: original?.url ?? TINY_PNG,
          mime: original?.mime ?? 'image/png',
          ref: `attachment:/${userId}/${imgIdx++}`,
          quoted_ref: quotedRef,
          origin_key: original?.origin_key ?? `key:images/quoted/${quoted.node}-${quoted.idx}.png`,
        })
      }
    }
    history.push(
      userRow,
      nativeAssistantRow(branchId, userNo + 1, '', {
        parentNo: userNo,
        id: msgId,
        model: 'gpt-image',
        mode: 'chat',
        parts: urls.map((url, idx) => ({
          t: 'image',
          key: `images/generated/${msgId}-${idx}.png`,
          url,
          mime: 'image/png',
          ref: `attachment:/${msgId}/${idx}`,
          origin_key: `key:images/generated/${msgId}-${idx}.png`,
        })),
      })
    )
    histories.set(branchId, history)
  }

  // The agent turn as the server stores it: the calls, the two tool results with their
  // pictures (the Read's a scaled copy of the generated one), then the reply text.
  const recordAgentTurn = (
    branchId: string,
    body: Record<string, unknown>,
    ids: { msgId: string; tcGenId: string; tcReadId: string }
  ) => {
    const history = histories.get(branchId) ?? []
    const no = (history.at(-1)?.no ?? 0) + 1
    const origin = { model: 'model-a', mode: 'agent' }
    const tool = (row: number, call: string, name: string, text: string, image: object) => {
      const out = nativeToolRow(branchId, row, call, text)
      out.node.id = `${call}-node`
      out.node.parts = [{ t: 'tool_result', call, name, text }, image as NativeMessagePart]
      return out
    }
    history.push(
      nativeUserRow(branchId, no, extractUserText(body.message), {
        parentNo: history.at(-1)?.no ?? 0,
        ...(typeof body.client_id === 'string' ? { clientId: body.client_id } : {}),
      }),
      nativeAssistantRow(branchId, no + 1, '', {
        ...origin,
        id: `${ids.msgId}-calls`,
        parts: [
          {
            t: 'tool_call',
            call: ids.tcGenId,
            name: 'generate_image',
            args: JSON.stringify({ prompt: 'a mountain lake', aspect_ratio: '16:9' }),
          },
          {
            t: 'tool_call',
            call: ids.tcReadId,
            name: 'Read',
            args: JSON.stringify({ file_path: 'attachment:/tool-lake/0' }),
          },
        ],
      }),
      tool(no + 2, ids.tcGenId, 'generate_image', JSON.stringify({ ok: true }), {
        t: 'image',
        key: 'images/generated/tool-lake.png',
        url: TINY_PNG,
        mime: 'image/png',
        ref: 'attachment:/tool-lake/0',
        origin_key: 'key:images/generated/tool-lake.png',
      }),
      tool(no + 3, ids.tcReadId, 'Read', 'Read image: attachment:/tool-lake/0', {
        t: 'image',
        key: 'images/scaled/tool-lake.jpg',
        url: TINY_PNG,
        mime: 'image/jpeg',
        ref: 'attachment:/tool-read/0',
        source_ref: 'attachment:/tool-lake/0',
        origin_key: 'key:images/generated/tool-lake.png',
      }),
      nativeAssistantRow(branchId, no + 4, '已为你生成图片。', { ...origin, id: ids.msgId })
    )
    histories.set(branchId, history)
  }

  await page.route('**/api/branches/*/messages', async (route) => {
    if (route.request().method() !== 'POST') return route.fallback()
    const body = (route.request().postDataJSON() ?? {}) as Record<string, unknown>
    const url = new URL(route.request().url())
    sentBodies.push({ path: url.pathname, body })

    const agent = (body.agent ?? {}) as Record<string, unknown>
    const runId =
      typeof body.key === 'string' && body.key ? body.key : `run-img-${sentBodies.length}`
    const execId = `exec-img-${sentBodies.length}`
    const branchId = url.pathname.split('/')[3] ?? 'tree-a'
    const treeId = `tree_${branchId}`

    if (body.queue === true) {
      const seq = ++inboxSeq
      const text = extractUserText(body.message)
      const sentParts = ((body.message as { parts?: unknown[] } | undefined)?.parts ?? []) as Array<
        Record<string, unknown>
      >
      const images = sentParts
        .filter((part) => part.t === 'image')
        .map((part) => {
          const quoted = part.quoted as { node?: string; idx?: number } | undefined
          const quotedRef =
            quoted?.node && typeof quoted.idx === 'number'
              ? `attachment:/${quoted.node}/${quoted.idx}`
              : undefined
          const original = quotedRef ? lookupQuotedImage(branchId, quotedRef) : undefined
          return {
            key: original?.key ?? 'images/generated/quoted.png',
            url: original?.url ?? TINY_PNG,
            mime: original?.mime ?? 'image/png',
            ...(quotedRef ? { quoted_ref: quotedRef } : {}),
          }
        })
      const item = {
        item: `item-${seq}`,
        branch: branchId,
        seq,
        deliver: body.deliver ?? 'next_call',
        status: 'queued',
        key: body.key,
        message: { text, ...(images.length ? { images } : {}) },
        queued_at: '2026-09-24T00:00:00Z',
      }
      inboxItems.push(item)
      return route.fulfill({
        status: 202,
        json: { tree: treeId, queued: true, ...item },
      })
    }

    if (agent.model === 'gpt-image') {
      recordCommittedSelection(branchId, runId, agent)
      const { msgId, urls } = handleImageRun(
        branchId,
        treeId,
        runId,
        execId,
        agent,
        sentBodies.length
      )
      recordImageTurn(branchId, body, msgId, urls)
    } else {
      recordCommittedSelection(branchId, runId, agent)
      const msgId = `agent-reply-${sentBodies.length}`
      const tcGenId = `tc-gen-${sentBodies.length}`
      const tcReadId = `tc-read-${sentBodies.length}`
      const events = [
        {
          type: 'RUN_STARTED',
          threadId: treeId,
          sessionId: branchId,
          runId,
          execId,
          mode: 'agent',
          model: String(agent.model ?? 'model-a'),
        },
        {
          type: 'TOOL_CALL_START',
          toolCallId: tcGenId,
          toolCallName: 'generate_image',
          parentMessageId: msgId,
        },
        {
          type: 'TOOL_CALL_ARGS',
          toolCallId: tcGenId,
          delta: JSON.stringify({ prompt: 'a mountain lake', aspect_ratio: '16:9' }),
        },
        { type: 'TOOL_CALL_END', toolCallId: tcGenId },
        {
          type: 'TOOL_CALL_RESULT',
          toolCallId: tcGenId,
          content: JSON.stringify({ ok: true, model_name: 'GPT Image' }),
        },
        {
          type: 'CUSTOM',
          name: 'tool_result_metadata',
          value: {
            tool_call_id: tcGenId,
            images: [
              {
                url: TINY_PNG,
                s3_key: 'images/generated/tool-lake.png',
                mime_type: 'image/png',
                ref: 'attachment:/tool-lake/0',
                origin_key: 'key:images/generated/tool-lake.png',
              },
            ],
            image_gen: {
              model: 'gpt-image',
              model_name: 'GPT Image',
              params: { aspect_ratio: '16:9' },
              revised_prompt: 'crisp mountain lake at dawn',
            },
          },
        },
        // The model looks at what it made: a Read of the attachment gives a scaled copy.
        {
          type: 'TOOL_CALL_START',
          toolCallId: tcReadId,
          toolCallName: 'Read',
          parentMessageId: msgId,
        },
        {
          type: 'TOOL_CALL_ARGS',
          toolCallId: tcReadId,
          delta: JSON.stringify({ file_path: 'attachment:/tool-lake/0' }),
        },
        { type: 'TOOL_CALL_END', toolCallId: tcReadId },
        {
          type: 'TOOL_CALL_RESULT',
          toolCallId: tcReadId,
          content: 'Read image: attachment:/tool-lake/0',
        },
        {
          type: 'CUSTOM',
          name: 'tool_result_metadata',
          value: {
            tool_call_id: tcReadId,
            images: [
              {
                url: TINY_PNG,
                s3_key: 'images/scaled/tool-lake.jpg',
                mime_type: 'image/jpeg',
                ref: 'attachment:/tool-read/0',
                source_ref: 'attachment:/tool-lake/0',
                origin_key: 'key:images/generated/tool-lake.png',
              },
            ],
          },
        },
        { type: 'TEXT_MESSAGE_START', messageId: msgId, role: 'assistant' },
        { type: 'TEXT_MESSAGE_CONTENT', messageId: msgId, delta: '已为你生成图片。' },
        { type: 'TEXT_MESSAGE_END', messageId: msgId },
        { type: 'RUN_FINISHED', threadId: treeId, runId },
      ]
      runEvents.set(runId, {
        body: events.map((e) => `data: ${JSON.stringify(e)}\n\n`).join('') + 'data: [DONE]\n\n',
      })
      recordAgentTurn(branchId, body, { msgId, tcGenId, tcReadId })
    }

    return route.fulfill({
      status: 202,
      json: { run: runId, exec: execId, tree: treeId, branch: branchId, queued: false },
    })
  })

  await page.route('**/api/branches/*/regenerate', async (route) => {
    if (route.request().method() !== 'POST') return route.fallback()
    const body = (route.request().postDataJSON() ?? {}) as Record<string, unknown>
    const url = new URL(route.request().url())
    sentBodies.push({ path: url.pathname, body })

    const agent = (body.agent ?? {}) as Record<string, unknown>
    const runId =
      typeof body.key === 'string' && body.key ? body.key : `run-regen-${sentBodies.length}`
    const execId = `exec-regen-${sentBodies.length}`
    const branchId = `branch-regen-${sentBodies.length}`
    const treeId = typeof body.tree === 'string' && body.tree ? body.tree : 'tree_tree-a'

    recordCommittedSelection(branchId, runId, agent)
    handleImageRun(branchId, treeId, runId, execId, agent, sentBodies.length)
    return route.fulfill({
      status: 202,
      json: { run: runId, exec: execId, tree: treeId, branch: branchId, queued: false },
    })
  })

  await page.route('**/api/branches/*/events**', async (route) => {
    const url = new URL(route.request().url())
    const run = url.searchParams.get('run')
    const stream = run ? runEvents.get(run) : undefined
    if (run && stream) {
      runEvents.delete(run)
      return route.fulfill({
        contentType: 'text/event-stream',
        headers: stream.headers,
        body: stream.body,
      })
    }
    const branchId = url.pathname.split('/')[3] ?? 'tree-a'
    const lastEventId = route.request().headers()['last-event-id']
    const resumeBody = lastEventId ? resumeEvents.get(branchId) : undefined
    if (lastEventId && resumeBody) {
      reconnectHeaders.push(lastEventId)
      resumeEvents.delete(branchId)
      return route.fulfill({ contentType: 'text/event-stream', body: resumeBody })
    }
    return route.fallback()
  })

  return { sentBodies, histories, reconnectHeaders, inboxItems }
}

async function quoteViaLightbox(page: Page, imageCell: Locator) {
  await imageCell.getByRole('button', { name: /^查看/ }).first().press('Enter')
  const lightbox = page.getByTestId('image-lightbox')
  await expect(lightbox).toBeVisible()
  await page.getByTestId('lightbox-use-ref').click()
  await expect(lightbox).toBeHidden()
}

async function chooseChatModel(page: Page, modelId: string, bucket: 'text' | 'image') {
  await page.getByTestId('responder').click()
  await expect(page.getByTestId('settings-entry')).toBeVisible()
  const tab = page.getByTestId(bucket === 'image' ? 'chat-tab-image' : 'chat-tab-text')
  if (await tab.isVisible()) await tab.click()
  await page.locator(`[data-model="${modelId}"]`).click()
}

test('Chat pure-image generation -> lightbox -> 1-click reference image -> I2I follow-up -> regenerate branch', async ({
  page,
}) => {
  const { sentBodies } = await installImageFixtures(page)
  await page.goto('/chat/c/tree-a')
  await expect(page.getByTestId('responder')).toBeEnabled()

  // Switch to Chat mode and choose GPT Image.
  await page.getByRole('button', { name: '切换为 Chat' }).click()
  await chooseChatModel(page, 'gpt-image', 'image')

  // Configure image params (16:9).
  await page.getByTestId('image-params').click()
  await page.getByRole('radio', { name: '16:9', exact: true }).click()
  await page.keyboard.press('Escape')

  // Generate an image.
  const composer = page.getByRole('textbox', { name: '消息', exact: true })
  await expect(composer).toHaveAttribute('placeholder', /描述想画的画面/)
  await composer.fill('cyberpunk alley in rain')
  await page.getByRole('button', { name: '发送消息' }).click()

  const images = page.getByTestId('chat-image-list').last()
  await expect(images.locator('img')).toHaveCount(1)

  // Open lightbox and click "引作参考图". The keyboard opens it: on a 1x1 picture the
  // hover 引用 pill covers the middle of the cell.
  await images.getByRole('button', { name: /^查看/ }).first().press('Enter')
  const lightbox = page.getByTestId('image-lightbox')
  await expect(lightbox).toBeVisible()
  await page.getByTestId('lightbox-use-ref').click()
  await expect(lightbox).toBeHidden()

  // Send follow-up edit using the zero-reupload reference image.
  await composer.fill('add neon umbrella')
  await page.getByRole('button', { name: '发送消息' }).click()

  await expect.poll(() => sentBodies.length).toBe(2)
  const firstAgent = sentBodies[0]?.body.agent as Record<string, unknown>
  expect(firstAgent.image_params).toEqual({ aspect_ratio: '16:9' })

  // The reference goes out as a quote of the generated image: nothing re-uploaded.
  expect(sentBodies[1]?.body.message).toEqual({
    parts: [
      { t: 'text', text: 'add neon umbrella' },
      { t: 'image', quoted: { node: 'img-reply-1', idx: 0 } },
    ],
  })

  // Right-click the generated image bubble and trigger "重试" to fork a regenerated branch.
  await page.getByTestId('chat-image-list').last().click({ button: 'right' })
  await page.getByRole('menuitem', { name: '重试' }).click()

  await expect.poll(() => sentBodies.length).toBe(3)
  expect(sentBodies[2]?.path).toMatch(/\/regenerate$/)
  const regenAgent = sentBodies[2]?.body.agent as Record<string, unknown>
  expect(regenAgent.model).toBe('gpt-image')
  expect(regenAgent.image_params).toEqual({ aspect_ratio: '16:9' })
})

test('Pure T2I-only model disables upload and requires prompt text', async ({ page }) => {
  await installImageFixtures(page)
  await page.goto('/chat/c/tree-a')
  await expect(page.getByTestId('responder')).toBeEnabled()

  await page.getByRole('button', { name: '切换为 Chat' }).click()
  await chooseChatModel(page, 'imagen-t2i', 'image')

  const uploadBtn = page.getByRole('button', { name: '上传图片' })
  await expect(uploadBtn).toBeDisabled()
  await expect(uploadBtn).toHaveAttribute('title', '当前模型不支持上传图片')
  await expect(page.getByRole('button', { name: '发送消息' })).toBeDisabled()
})

test('Agent mode auto-switches from non-tool model, sets the global image default, and renders tool images', async ({
  page,
}) => {
  const { sentBodies } = await installImageFixtures(page)
  let defaultImageModel = 'imagen-t2i'
  await page.route('**/api/model/settings', (route) => {
    const request = route.request()
    if (request.method() === 'PUT') defaultImageModel = request.postDataJSON().default_image_model
    return route.fulfill({
      json: { manual_channel_switch: false, default_image_model: defaultImageModel },
    })
  })
  await page.goto('/chat/c/tree-a')
  await expect(page.getByTestId('responder')).toBeEnabled()

  // Pick pure-image model in Chat mode, then click Agent track -> auto-switches back to Claude Sonnet.
  await page.getByRole('button', { name: '切换为 Chat' }).click()
  await chooseChatModel(page, 'gpt-image', 'image')

  await page.getByRole('button', { name: '切换为 Agent' }).click()
  await expect(page.getByText(/已切换至 Claude Sonnet 进入 Agent 模式/)).toBeVisible()

  // Open SessionPanel -> 能力 -> enable image tool and pick GPT Image.
  await page.getByRole('button', { name: /^会话面板/ }).click()
  await page.getByRole('button', { name: /能力/ }).click()
  await page.locator('[data-cap="image"]').click()
  const trigger = page.getByTestId('session-image-model-trigger')
  await expect(trigger).toHaveText('全局默认 · Imagen T2I')
  await trigger.click()
  const saved = page.waitForResponse(
    (r) => r.url().endsWith('/api/model/settings') && r.request().method() === 'PUT'
  )
  await page.locator('[data-image-model="gpt-image"]').click()
  const response = await saved
  expect(response.ok()).toBe(true)
  expect(response.request().postDataJSON()).toEqual({ default_image_model: 'gpt-image' })
  await page.keyboard.press('Escape')

  // Ask Agent to generate an image and look at it.
  await page
    .getByRole('textbox', { name: '消息', exact: true })
    .fill('draw a mountain lake and check it')
  await page.getByRole('button', { name: '发送消息' }).click()

  await expect(page.getByTestId('tool-image-gen-images')).toBeVisible()
  // The Read card names the attachment whole.
  await expect(page.getByText('attachment:/tool-lake/0').first()).toBeVisible()
  await expect(
    page.locator('[data-message-surface="assistant"]').getByText('已为你生成图片。')
  ).toBeVisible()

  const sentAgent = sentBodies[0]?.body.agent as Record<string, unknown>
  expect(sentAgent).toMatchObject({
    model: 'model-a',
    inline: { tools: ['web', 'runner', 'image'], skills: [], instructions: '' },
  })
  expect(sentAgent).not.toHaveProperty('image_model')
  expect(sentAgent).not.toHaveProperty('image_params')
  await page.reload()
  await expect(page.getByTestId('responder')).toBeEnabled()
  await page.getByRole('button', { name: /^会话面板/ }).click()
  await page.getByRole('button', { name: /能力/ }).click()
  await expect(trigger).toHaveText('全局默认 · GPT Image')
})

test('a file sent ahead of images is attachment 0: the first photo is quoted as /1', async ({
  page,
}) => {
  const { sentBodies, histories } = await installImageFixtures(page)
  const fileUserRow = nativeUserRow('tree-a', 10, '附上一份说明和两张照片', {
    parentNo: 0,
    clientId: 'seed-file-u1',
  })
  fileUserRow.node.id = 'seed-file-u1'
  fileUserRow.node.parts.push(
    { t: 'file', key: 'files/notes.txt', name: 'notes.txt', mime: 'text/plain' },
    {
      t: 'image',
      key: 'images/uploaded/photo-1.png',
      url: PNG_RED,
      mime: 'image/png',
      ref: 'attachment:/seed-file-u1/1',
      origin_key: 'key:images/uploaded/photo-1.png',
    },
    {
      t: 'image',
      key: 'images/uploaded/photo-2.png',
      url: PNG_BLUE,
      mime: 'image/png',
      ref: 'attachment:/seed-file-u1/2',
      origin_key: 'key:images/uploaded/photo-2.png',
    }
  )
  histories.set('tree-a', [
    fileUserRow,
    nativeAssistantRow('tree-a', 11, '', {
      parentNo: 10,
      id: 'seed-file-a1',
      model: 'gpt-image',
      mode: 'chat',
      parts: [
        {
          t: 'image',
          key: 'images/generated/seed-file-a1.png',
          url: TINY_PNG,
          mime: 'image/png',
          ref: 'attachment:/seed-file-a1/0',
          origin_key: 'key:images/generated/seed-file-a1.png',
        },
      ],
    }),
  ])

  await page.goto('/chat/c/tree-a')
  await expect(page.getByTestId('responder')).toBeEnabled()

  const photos = page.locator('[data-message-id="seed-file-u1"]').getByTestId('chat-image')
  await expect(photos).toHaveCount(2)
  await quoteViaLightbox(page, photos.first())
  await expect(page.getByTestId('composer-image')).toHaveCount(1)
  await expect(page.getByTestId('composer-image-quote')).toHaveCount(1)

  await page.getByRole('textbox', { name: '消息', exact: true }).fill('参考第一张照片再画一张')
  await page.getByRole('button', { name: '发送消息' }).click()

  await expect.poll(() => sentBodies.length).toBe(1)
  expect(sentBodies[0]?.body.message).toEqual({
    parts: [
      { t: 'text', text: '参考第一张照片再画一张' },
      { t: 'image', quoted: { node: 'seed-file-u1', idx: 1 } },
    ],
  })

  await expect(page.locator('[data-message-id="img-reply-1"]')).toBeVisible()
  await expect(
    page
      .locator('[data-message-id]')
      .filter({ hasText: '参考第一张照片再画一张' })
      .getByTestId('sent-quote-strip')
  ).toBeVisible()
})

test('a connection dropped during a live image stream resumes without losing or repeating a picture', async ({
  page,
}) => {
  const { reconnectHeaders } = await installImageFixtures(page, { dropStreamAfterImages: 2 })
  await page.goto('/chat/c/tree-a')
  await expect(page.getByTestId('responder')).toBeEnabled()

  await page.getByRole('button', { name: '切换为 Chat' }).click()
  await chooseChatModel(page, 'gpt-image', 'image')

  await page.getByTestId('image-params').click()
  await page.getByRole('radio', { name: '4 张', exact: true }).click()
  await page.keyboard.press('Escape')

  await page.getByRole('textbox', { name: '消息', exact: true }).fill('四只纸鹤')
  await page.getByRole('button', { name: '发送消息' }).click()

  await expect.poll(() => reconnectHeaders).toEqual(['1.3'])
  const reply = page.locator('[data-message-id="img-reply-1"]')
  await expect(reply).toBeVisible()
  await expect(reply.getByTestId('chat-image')).toHaveCount(4)
  await expect(reply.getByTestId('chat-image').locator('img')).toHaveCount(4)
  const srcs = await reply
    .getByTestId('chat-image')
    .locator('img')
    .evaluateAll((imgs) => imgs.map((img) => (img as HTMLImageElement).src))
  expect(new Set(srcs).size).toBe(4)
})

test('a quote queued during a run keeps its quote when delivered', async ({ page }) => {
  const { sentBodies, histories, inboxItems } = await installImageFixtures(page, { holdRun: true })
  histories.set('tree-a', [
    nativeUserRow('tree-a', 10, '一只在窗台上晒太阳的橘猫', { parentNo: 0 }),
    nativeAssistantRow('tree-a', 11, '', {
      parentNo: 10,
      id: 'seed-draw-a1',
      model: 'gpt-image',
      mode: 'chat',
      parts: [
        {
          t: 'image',
          key: 'images/generated/seed-draw-a1.png',
          url: TINY_PNG,
          mime: 'image/png',
          ref: 'attachment:/seed-draw-a1/0',
          origin_key: 'key:images/generated/seed-draw-a1.png',
        },
      ],
    }),
  ])

  await page.goto('/chat/c/tree-a')
  const seeded = page.locator('[data-message-id="seed-draw-a1"]').getByTestId('chat-image')
  await expect(seeded).toBeVisible()
  await expect(page.getByTestId('responder')).toHaveAttribute('aria-label', /GPT Image/)

  // Start a pure-image run held open after RUN_STARTED so the follow-up turn is queued.
  const composer = page.getByRole('textbox', { name: '消息', exact: true })
  await composer.fill('一只纸鹤')
  await page.getByRole('button', { name: '发送消息' }).click()
  await expect(page.getByRole('button', { name: '停止生成' })).toBeVisible()

  await quoteViaLightbox(page, seeded)
  await composer.fill('再来一张')
  await page.getByRole('button', { name: '发送消息' }).click()

  await expect.poll(() => sentBodies.length).toBe(2)
  const queuedBody = sentBodies[1]?.body ?? {}
  expect(queuedBody).toMatchObject({ queue: true })
  expect(queuedBody.message).toEqual({
    parts: [
      { t: 'text', text: '再来一张' },
      { t: 'image', quoted: { node: 'seed-draw-a1', idx: 0 } },
    ],
  })

  // Deliver the queued turn in the active run and record its settled rows for history reconcile.
  const history = histories.get('tree-a') ?? []
  const deliveredNo = (history.at(-1)?.no ?? 0) + 1
  const deliveredRow = nativeUserRow('tree-a', deliveredNo, '再来一张', {
    parentNo: history.at(-1)?.no ?? 0,
    clientId: 'inbox-msg-1',
    inboxSeq: 1,
  })
  deliveredRow.node.id = 'queued-u1'
  deliveredRow.node.parts.push({
    t: 'image',
    key: 'images/generated/seed-draw-a1.png',
    url: TINY_PNG,
    mime: 'image/png',
    ref: 'attachment:/queued-u1/0',
    quoted_ref: 'attachment:/seed-draw-a1/0',
    origin_key: 'key:images/generated/seed-draw-a1.png',
  })
  history.push(
    deliveredRow,
    nativeAssistantRow('tree-a', deliveredNo + 1, '', {
      parentNo: deliveredNo,
      id: 'img-reply-2',
      model: 'gpt-image',
      mode: 'chat',
      parts: [
        {
          t: 'image',
          key: 'images/generated/img-reply-2-0.png',
          url: PNG_RED,
          mime: 'image/png',
          ref: 'attachment:/img-reply-2/0',
          origin_key: 'key:images/generated/img-reply-2-0.png',
        },
      ],
    })
  )
  histories.set('tree-a', history)
  if (inboxItems[0]) {
    inboxItems[0].status = 'delivered'
    inboxItems[0].message_id = 'inbox-msg-1'
  }

  const runId =
    typeof sentBodies[0]?.body.key === 'string' && sentBodies[0].body.key
      ? sentBodies[0].body.key
      : 'run-img-1'
  const tailSse = formatSse(
    [
      {
        id: '1.2',
        data: {
          type: 'CUSTOM',
          name: 'image_content',
          value: {
            messageId: 'img-reply-1',
            url: TINY_PNG,
            s3_key: 'images/generated/img-reply-1-0.png',
            mime_type: 'image/png',
            ref: 'attachment:/img-reply-1/0',
            origin_key: 'key:images/generated/img-reply-1-0.png',
          },
        },
      },
      {
        id: '1.3',
        data: {
          type: 'CUSTOM',
          name: 'inbox_delivered',
          value: {
            item: 'item-1',
            seq: 1,
            kind: 'user_message',
            key: queuedBody.key,
            message_id: 'inbox-msg-1',
            message: { id: 'inbox-msg-1', role: 'user', content: '再来一张' },
            files: ['image/png;images/generated/seed-draw-a1.png'],
            quoted_refs: ['attachment:/seed-draw-a1/0'],
          },
        },
      },
      {
        id: '1.4',
        data: {
          type: 'CUSTOM',
          name: 'image_content',
          value: {
            messageId: 'img-reply-2',
            url: PNG_RED,
            s3_key: 'images/generated/img-reply-2-0.png',
            mime_type: 'image/png',
            ref: 'attachment:/img-reply-2/0',
            origin_key: 'key:images/generated/img-reply-2-0.png',
          },
        },
      },
      {
        id: '1.5',
        data: {
          type: 'CUSTOM',
          name: 'message_display',
          value: {
            messageId: 'img-reply-2',
            image_gen: { model: 'gpt-image', model_name: 'GPT Image' },
          },
        },
      },
      { id: '1.6', data: { type: 'RUN_FINISHED', threadId: 'tree_tree-a', runId } },
    ],
    true
  )
  await page.evaluate((tail) => {
    ;(window as unknown as { __finishHeldStream?: (s: string) => void }).__finishHeldStream?.(tail)
  }, tailSse)

  await expect(page.getByRole('button', { name: '停止生成' })).toBeHidden()
  await expect(page.locator('[data-message-id="img-reply-2"]')).toBeVisible()
  await expect(
    page
      .locator('[data-message-id]')
      .filter({ hasText: '再来一张' })
      .getByTestId('sent-quote-strip')
  ).toBeVisible()
})

test('ImageLightbox yields to the desktop top window strip and reclaims it in fullscreen', async ({
  page,
}) => {
  const { histories } = await installImageFixtures(page)
  const imageRow = nativeAssistantRow('tree-a', 10, '', {
    parentNo: 0,
    model: 'gpt-image',
    mode: 'chat',
    parts: [
      {
        t: 'image',
        key: 'images/generated/desktop-strip-0.png',
        url: PNG_RED,
        mime: 'image/png',
        ref: 'attachment:/desktop-strip/0',
        origin_key: 'key:images/generated/desktop-strip-0.png',
      },
    ],
  })
  imageRow.node.id = 'desktop-strip'
  histories.set('tree-a', [imageRow])

  await page.goto('/chat/c/tree-a')
  await page.evaluate(() => {
    document.documentElement.setAttribute('data-mochy-desktop', 'true')
    document.documentElement.setAttribute('data-mochy-fullscreen', 'false')
  })

  const images = page.getByTestId('chat-image-list').first()
  await expect(images.locator('img')).toHaveCount(1)
  await images.getByRole('button', { name: /^查看/ }).first().press('Enter')

  const lightbox = page.getByTestId('image-lightbox')
  await expect(lightbox).toBeVisible()
  await lightbox.evaluate((el) => Promise.all(el.getAnimations().map((a) => a.finished)))

  const viewportHeight = page.viewportSize()!.height
  const lightboxBox = (await lightbox.boundingBox())!
  expect(Math.round(lightboxBox.y)).toBe(28)
  expect(Math.round(lightboxBox.height)).toBe(viewportHeight - 28)

  const closeBtn = page.getByTestId('lightbox-close')
  const closeBox = (await closeBtn.boundingBox())!
  expect(Math.round(closeBox.y)).toBeGreaterThanOrEqual(40)

  await page.evaluate(() => {
    document.documentElement.setAttribute('data-mochy-fullscreen', 'true')
  })
  await expect.poll(async () => Math.round((await lightbox.boundingBox())!.y)).toBe(0)
  expect(Math.round((await lightbox.boundingBox())!.height)).toBe(viewportHeight)

  await page.evaluate(() => {
    document.documentElement.setAttribute('data-mochy-fullscreen', 'false')
  })
  await expect.poll(async () => Math.round((await lightbox.boundingBox())!.y)).toBe(28)
  await closeBtn.click()
  await expect(lightbox).toBeHidden()
})
