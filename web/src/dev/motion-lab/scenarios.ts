import type { BackgroundTask } from '@/features/chat/composables/backgroundTasks'
import type { RecordingBundle } from './types'
import { ASK_USER_LAB_TIMEOUT_MS, createScenarioWriter } from './scenarioBundle'

export interface Stage {
  at: number
  label: string
}
export const scenarios = [
  {
    id: 'text',
    label: '01 · 首字与多轮对话',
    checks: '用户气泡 → 等待药丸 → 首字 → 正文扩展 → 本轮结束 → 第二轮',
  },
  {
    id: 'reasoning',
    label: '02 · 思考与正文交接',
    checks: '思考流式增长、展开收起、思考结束后正文接力',
  },
  {
    id: 'markdown',
    label: '03 · Markdown 与长内容',
    checks: '标题、列表、表格、代码块，换行与高度增长',
  },
  {
    id: 'tools',
    label: '04 · 串行与并行工具',
    checks: '参数流式输入、END 后仍等待结果、多工具依次完成',
  },
  {
    id: 'files',
    label: '05 · 读写与编辑工具',
    checks: 'Read / Write / Edit、文件分组、详情与原始数据切换',
  },
  { id: 'web', label: '06 · 搜索与抓取', checks: 'WebSearch / WebFetch、网页标题、结果和正文交接' },
  {
    id: 'outputs',
    label: '07 · 长输出与传输',
    checks: '外存输出提示、cloud_push 进度、未知工具回退',
  },
  {
    id: 'background',
    label: '08 · 主动后台与续跑',
    checks: '后台回执、当前轮结束、继续对话、完成通知和自动续跑',
  },
  {
    id: 'automatic',
    label: '09 · 前台转后台',
    checks: '同一次调用从执行中变成后台任务，再完成；阈值等待在脚本里压缩',
  },
  {
    id: 'interactive',
    label: '09b · 后台命令交互',
    checks: '等输入回执 → write_stdin 输入 ⏎ → 空轮询看输出 → 等输入通知标签 → 退出码',
  },
  {
    id: 'ask_answer',
    label: '09c · 提问：离开再回来作答',
    checks: '卡片强制展开 → 在看无倒计时 → 失焦倒计时展开进场 → 回来收起 → 点选后点提交',
  },
  {
    id: 'ask_timeout',
    label: '09d · 提问：无人查看超时',
    checks: '失焦倒计时 → 最后 10 秒变警示色 → 到 0 不自动提交 → 不作答结算、什么都不勾',
  },
  {
    id: 'ask_engaged',
    label: '09e · 提问：作答中途离开',
    checks: '多题勾选第一题即 engaged → 失焦也不出倒计时 → 回来补完提交',
  },
  { id: 'failed', label: '10 · 后台失败', checks: '后台图标 → 失败 → 普通状态灯' },
  {
    id: 'cancelled',
    label: '11 · 后台取消',
    checks: '后台图标 → 取消 → 普通状态灯',
  },
  { id: 'timed_out', label: '12 · 后台超时', checks: '后台图标 → 超时 → 普通状态灯' },
  { id: 'interrupted', label: '13 · 后台中断', checks: '后台图标 → 中断 → 普通状态灯' },
  {
    id: 'queue',
    label: '14 · 排队、撤回与送达',
    checks: '排队气泡、撤回回填、送达移动交接',
  },
  { id: 'retry', label: '15 · 重试与服务切换', checks: '重试提示、供应商切换提示、恢复流式输出' },
  {
    id: 'error',
    label: '16 · 工具失败与错误原文',
    checks: '工具错误、完整模型错误原文（模拟）、可点击重新生成',
  },
  { id: 'stop', label: '17 · 停止与再次发送', checks: '流式途中停止、停止状态收尾、新一轮继续' },
  { id: 'images', label: '18 · 图片输入与输出', checks: '真实附件条、用户图片、助手图片布局' },
  {
    id: 'history',
    label: '19 · 历史加载与恢复',
    checks: '历史不重播入场、恢复后新消息播放、身份稳定；模拟恢复数据',
  },
  {
    id: 'scroll',
    label: '20 · 长对话与滚动跟随',
    checks: '向上滚动后新消息不抢位置、回到底部按钮和未读提示',
  },
  {
    id: 'branch',
    label: '21 · 编辑、重试与分支',
    checks: '分支选择器出现、通过真实接口切换到第二个分支',
  },
  {
    id: 'raw',
    label: '22 · 工具原文与长内容',
    checks: '长按看工具原文、长输入输出的内层折叠、搜索全部结果',
  },
]

/**
 * Write a scenario as a client recording. Stages only label the timeline; every
 * effect is an event in the bundle, replayed like any client recording.
 */
export function buildScenario(
  scenario: string,
  input?: string
): { bundle: RecordingBundle; stages: Stage[] } {
  const mock = createScenarioWriter()
  const stages: Stage[] = []
  let cursor = 300
  const add = (label: string, apply: () => void, delay = 650) => {
    cursor += delay
    stages.push({ at: cursor, label })
    mock.at(cursor)
    apply()
  }
  const done = () => ({ bundle: mock.bundle(), stages })
  const event = (label: string, payload: Record<string, unknown>, delay?: number) =>
    add(label, () => mock.emit(payload), delay)
  const text = (content: string, id = mock.uid('text')) => {
    event('正文开始', { type: 'TEXT_MESSAGE_START', messageId: id, role: 'assistant' }, 180)
    for (let offset = 0; offset < content.length; offset += 8) {
      event(
        '正文流式增长',
        { type: 'TEXT_MESSAGE_CONTENT', messageId: id, delta: content.slice(offset, offset + 8) },
        70
      )
    }
    event('正文接收结束', { type: 'TEXT_MESSAGE_END', messageId: id }, 120)
  }
  const tool = (name: string, args: Record<string, unknown>) => {
    const id = mock.uid('call')
    event(name + ' 开始', {
      type: 'TOOL_CALL_START',
      toolCallId: id,
      toolCallName: name,
      parentMessageId: mock.uid('tool-message'),
    })
    const json = JSON.stringify(args)
    const half = Math.floor(json.length / 2)
    event(
      '参数逐步到达',
      { type: 'TOOL_CALL_ARGS', toolCallId: id, delta: json.slice(0, half) },
      240
    )
    event('参数完整', { type: 'TOOL_CALL_ARGS', toolCallId: id, delta: json.slice(half) }, 240)
    event('参数结束，执行仍在进行', { type: 'TOOL_CALL_END', toolCallId: id }, 180)
    return id
  }
  // Arguments exactly as a model streamed them, not re-encoded.
  const toolRaw = (name: string, json: string) => {
    const id = mock.uid('call')
    event(name + ' 开始', {
      type: 'TOOL_CALL_START',
      toolCallId: id,
      toolCallName: name,
      parentMessageId: mock.uid('tool-message'),
    })
    for (let offset = 0; offset < json.length; offset += 120)
      event(
        '参数逐步到达',
        { type: 'TOOL_CALL_ARGS', toolCallId: id, delta: json.slice(offset, offset + 120) },
        90
      )
    event('参数结束，执行仍在进行', { type: 'TOOL_CALL_END', toolCallId: id }, 180)
    return id
  }
  const exec = (output: string, code = 0) =>
    `Wall time: 1.2040 seconds\nProcess exited with code ${code}\nOutput:\n${output}`
  const result = (id: string, content: string) =>
    event(
      '工具结果到达',
      { type: 'TOOL_CALL_RESULT', toolCallId: id, messageId: mock.uid('result'), content },
      900
    )
  // A task notification the backend queued and delivered into the running round.
  const notice = (label: string, message: Record<string, unknown>) => {
    const item = mock.uid('notice')
    const seq = Number(item.split('-').at(-1))
    return event(label, {
      type: 'CUSTOM',
      name: 'inbox_delivered',
      value: {
        item,
        seq,
        kind: 'task_notification',
        message_id: `inbox_${seq}`,
        message,
      },
    })
  }
  const picture =
    'data:image/svg+xml;base64,' +
    btoa(
      '<svg xmlns="http://www.w3.org/2000/svg" width="480" height="240"><rect width="480" height="240" fill="#273852"/><circle cx="240" cy="100" r="55" fill="#87aaf5"/><text x="240" y="200" text-anchor="middle" fill="white" font-size="22">Local mock image</text></svg>'
    )
  if (scenario === 'history' || scenario === 'scroll') {
    add('加载历史消息', () => mock.history(scenario === 'scroll' ? 24 : 6))
    add('历史加载完成，不播放入场', () => undefined)
  }
  add('用户发送', () =>
    mock.user(
      input ?? '检查这次聊天的消息、工具与动效。',
      scenario === 'images'
        ? [
            {
              data: picture.slice(picture.indexOf(',') + 1),
              mimeType: 'image/svg+xml',
              name: '示例.svg',
            },
          ]
        : undefined
    )
  )
  add('开始运行，等待首字', mock.start)
  // The backend streams a round's reasoning and its answer under one message ID.
  const answer = mock.uid('text')
  if (scenario === 'reasoning') {
    const thought = answer + ':reasoning'
    event('思考开始', { type: 'REASONING_START', messageId: answer })
    event('思考开始', { type: 'REASONING_MESSAGE_START', messageId: thought, role: 'reasoning' }, 0)
    for (const delta of [
      '我先确认任务范围。',
      '\n检查消息如何进入、工具如何执行。',
      '\n最后整理结果，避免遗漏状态变化。',
    ]) {
      event('思考内容增长', { type: 'REASONING_MESSAGE_CONTENT', messageId: thought, delta }, 600)
    }
    event('思考结束', { type: 'REASONING_MESSAGE_END', messageId: thought })
    event('思考结束', { type: 'REASONING_END', messageId: answer }, 0)
  }
  if (['tools', 'files', 'web', 'outputs', 'queue', 'error', 'raw'].includes(scenario)) {
    text('我先运行工具，再整理结果。')
    if (scenario === 'raw') {
      const source = [
        "import { sleep } from './time'",
        '',
        'export interface RetryOptions {',
        '\tattempts: number',
        '\tbaseMs: number',
        '}',
        '',
        '// Full jitter: wait a random time up to the capped exponential step.',
        'export async function retry<T>(run: () => Promise<T>, options: RetryOptions): Promise<T> {',
        '\tlet lastError: unknown',
        '\tfor (let attempt = 0; attempt < options.attempts; attempt++) {',
        '\t\ttry {',
        '\t\t\treturn await run()',
        '\t\t} catch (error) {',
        '\t\t\tlastError = error',
        '\t\t\tawait sleep(Math.random() * options.baseMs * 2 ** attempt)',
        '\t\t}',
        '\t}',
        '\tthrow lastError',
        '}',
      ]
      const numbered = source.map((line, index) => `${index + 1}\t${line}`).join('\n')
      result(
        toolRaw('Read', '{"file_path":"/workspace/src/retry.ts","limit":20}'),
        'File: /workspace/src/retry.ts; total lines: 48.\nReturned lines 1-20.\n' +
          numbered +
          '\nNext page: Read(file_path="/workspace/src/retry.ts", offset=21, limit=2000).'
      )
      const written = source.join('\n').replace("'./time'", "'./clock'") + '\n'
      result(
        toolRaw(
          'Write',
          `{"file_path": "/workspace/src/retry.ts", "content": ${JSON.stringify(written)}}`
        ),
        'File created successfully at: /workspace/src/retry.ts'
      )
      result(
        toolRaw('exec_command', '{"cmd":"docker ps --format \'{{.Names}}\\t{{.Status}}\'"}'),
        exec('api\tUp 2 hours \nworker\tUp 5 minutes\r\nscheduler\tUp 5 minutes')
      )
      const hits = [
        ['Exponential Backoff And Jitter', 'aws.amazon.com', 'Full jitter spreads retries evenly.'],
        ['Retry pattern', 'learn.microsoft.com', 'Handle transient faults by retrying.'],
        ['Backoff (computing)', 'en.wikipedia.org', 'Exponential backoff\u200b doubles the wait.'],
        ['Timeouts, retries and backoff', 'aws.amazon.com', 'Builders library article.'],
        ['grpc retry design', 'github.com', 'Retry policy and hedging.'],
        ['Polly resilience', 'www.pollydocs.org', 'Retry strategies with jitter.'],
        ['tenacity', 'tenacity.readthedocs.io', 'Retrying library for Python.'],
        ['Google Cloud retry strategy', 'cloud.google.com', 'Truncated exponential backoff.'],
        ['Stripe idempotent retries', 'stripe.com', 'Safely retry requests.'],
        ['Circuit breaker', 'martinfowler.com', 'Stop calling a failing service.'],
      ].map(([title, host, snippet], index) => ({
        title,
        url: `https://${host}/backoff-${index + 1}`,
        snippet,
      }))
      result(
        toolRaw('WebSearch', '{"query":"exponential backoff jitter"}'),
        'Web search results for query: "exponential backoff jitter"\n\nLinks: ' +
          JSON.stringify(hits) +
          '\n\n\nREMINDER: You MUST include the sources above in your response to the user using markdown hyperlinks.'
      )
      result(
        toolRaw(
          'Grep',
          '{"pattern":"retry","path":"/workspace/src","output_mode":"content","-n":true}'
        ),
        [
          '/workspace/src/api.ts:12:  return retry(() => fetchUser(id), { attempts: 3, baseMs: 100 })',
          '/workspace/src/api.ts:31:  await retry(() => save(draft), { attempts: 5, baseMs: 50 })',
          '/workspace/src/queue.ts:8:    retry(job.run, policy)',
          '/workspace/src/sync.ts:44:  const result = await retry(pull, options)',
          '/workspace/src/sync.ts:71:  await retry(push, options)',
          '/workspace/src/upload.ts:19:  return retry(() => put(part), { attempts: 4, baseMs: 200 })',
          '/workspace/src/auth.ts:27:  const token = await retry(refresh, { attempts: 2, baseMs: 300 })',
          "/workspace/src/index.ts:3:export { retry } from './retry'",
        ].join('\n')
      )
      result(
        toolRaw(
          'Edit',
          JSON.stringify({
            file_path: '/workspace/src/retry.ts',
            old_string:
              '\t\t} catch (error) {\n\t\t\tlastError = error\n\t\t\tawait sleep(Math.random() * options.baseMs * 2 ** attempt)\n\t\t}',
            new_string:
              '\t\t} catch (error) {\n\t\t\tlastError = error\n\t\t\tif (attempt + 1 === options.attempts) break\n\t\t\tawait sleep(Math.random() * options.baseMs * 2 ** attempt)\n\t\t}',
          })
        ),
        'The file /workspace/src/retry.ts has been updated successfully.'
      )
      result(
        toolRaw('WebFetch', '{"url":"https://docs.example.com/retry","prompt":"提取重试配置"}'),
        '{"error":"fetch failed: upstream returned HTTP 502 Bad Gateway"}'
      )
      result(
        toolRaw(
          'Edit',
          JSON.stringify({
            file_path: '/workspace/src/config.ts',
            old_string: 'export const defaults = {\n\ttimeoutMs: 3000,\n\tretries: 2,\n}\n',
            new_string: 'export const defaults = {\n\ttimeoutMs: 5000,\n\tretries: 2,\n}\n',
          })
        ),
        'The file /workspace/src/config.ts has been updated successfully.'
      )
      result(
        toolRaw(
          'Edit',
          JSON.stringify({
            file_path: '/workspace/src/scheduler.ts',
            old_string: [
              'export function schedule(job: Job) {',
              '\tconst queue = getQueue(job.kind)',
              '\tconst delay = job.baseMs',
              '\tconst jitter = delay * 0.1',
              '\tconst budget = job.maxAttempts',
              '\tconst deadline = Date.now() + delay',
              '\tqueue.push({ id: job.id, at: deadline + jitter })',
              '\tlogScheduled(job.id, budget)',
              '\treturn queue.length',
              '}',
            ].join('\n'),
            new_string: [
              'export function schedule(job: Job) {',
              '\tconst queue = getQueue(job.kind)',
              '\tconst step = Math.min(job.capMs, job.baseMs * 2 ** job.attempt)',
              '\tconst delay = Math.floor(Math.random() * step)',
              '\tconst remaining = job.maxAttempts - job.attempt',
              '\tconst runAt = Date.now() + delay',
              '\tqueue.enqueue({ id: job.id, runAt, remaining })',
              '\tmetrics.recordBackoff(job.kind, delay)',
              '\treturn queue.length',
              '}',
            ].join('\n'),
          })
        ),
        'The file /workspace/src/scheduler.ts has been updated successfully.'
      )
      result(
        toolRaw(
          'Edit',
          JSON.stringify({
            file_path: '/workspace/src/client.ts',
            old_string: 'fetchWithLegacyRetry(',
            new_string: 'retryFetch(',
            replace_all: true,
          })
        ),
        'The file /workspace/src/client.ts has been updated successfully.'
      )
      const overflowId = toolRaw('exec_command', '{"cmd":"cat /workspace/logs/trace.log"}')
      event('溢出元数据', {
        type: 'CUSTOM',
        name: 'tool_result_metadata',
        value: {
          tool_call_id: overflowId,
          tool_output: {
            path: '/tmp/tool-results/trace-log.txt',
            environment_id: 'sandbox-demo',
            original_bytes: 184320,
            saved_bytes: 184320,
            complete: true,
            preview: 'Wall time: 0.4120 seconds\nProcess exited with code 0\nOutput:\nline 1\n…',
          },
        },
      })
      result(
        overflowId,
        exec(
          '2026-11-29T00:00:01Z INFO start\n…184120 bytes omitted…\n2026-11-29T00:01:02Z INFO done'
        )
      )
      const okFetchId = toolRaw(
        'WebFetch',
        '{"url":"https://docs.example.com/retry-guide","prompt":"提取指数退避与抖动配置建议"}'
      )
      event('网页元数据', {
        type: 'CUSTOM',
        name: 'tool_result_metadata',
        value: {
          tool_call_id: okFetchId,
          web_fetch: { title: 'Retry & Backoff Guide', host: 'docs.example.com' },
        },
      })
      result(
        okFetchId,
        [
          '# Retry & Backoff Guide',
          '',
          'Use truncated exponential backoff with full jitter to spread retry load evenly across clients.',
          'Cap attempts at 3-5 for interactive RPCs, keep an explicit baseMs floor, and never retry non-idempotent writes without an idempotency key.',
          'Attach a deadline budget so slow upstreams fail fast instead of piling up queued workers.',
        ].join('\n')
      )
    } else if (scenario === 'files') {
      const read = tool('Read', { file_path: '/workspace/src/app.ts' })
      const second = tool('Read', { file_path: '/workspace/src/main.ts' })
      result(read, 'export const count = 1')
      result(second, 'import { count } from "./app"')
      result(
        tool('Write', { file_path: '/workspace/notes.md', content: '# 检查结果\n\n状态正常。' }),
        'File written'
      )
      result(
        tool('Edit', {
          file_path: '/workspace/src/app.ts',
          old_string: 'count = 1',
          new_string: 'count = 2',
        }),
        'File edited'
      )
    } else if (scenario === 'web') {
      result(
        tool('WebSearch', { query: 'Vue animation lifecycle' }),
        JSON.stringify({
          results: [
            {
              title: 'Vue Transitions',
              url: 'https://vuejs.org/guide/built-ins/transition.html',
              snippet: 'Enter and leave transitions.',
            },
          ],
        })
      )
      const fetch = tool('WebFetch', {
        url: 'https://vuejs.org/guide/built-ins/transition.html',
        prompt: '整理过渡规则',
      })
      event('网页元数据', {
        type: 'CUSTOM',
        name: 'tool_result_metadata',
        value: { tool_call_id: fetch, web_fetch: { title: 'Vue Transitions', host: 'vuejs.org' } },
      })
      result(fetch, 'CSS transitions and JavaScript hooks are supported.')
    } else if (scenario === 'outputs') {
      const output = tool('exec_command', { cmd: 'cat large-output.txt' })
      event('输出外存引用', {
        type: 'CUSTOM',
        name: 'tool_result_metadata',
        value: {
          tool_call_id: output,
          tool_output: {
            path: '/mock/output.txt',
            original_bytes: 50000,
            saved_bytes: 50000,
            complete: true,
            preview: '结果摘要',
          },
        },
      })
      result(output, exec('输出过长，已保存到 /mock/output.txt'))
      const cloud = tool('cloud_push', { path: '/workspace/dist' })
      for (const done of [1, 3, 5])
        event('文件传输', {
          type: 'CUSTOM',
          name: 'tool_progress',
          value: { tool_call_id: cloud, done, total: 5, bytes: done * 1024, total_bytes: 5120 },
        })
      result(cloud, '5 files uploaded')
      result(tool('CustomTool', { operation: 'inspect' }), '{"ok":true,"items":3}')
    } else {
      const first = tool('exec_command', { cmd: 'bun run test' })
      if (scenario === 'queue') {
        add('插话进入真实队列', () => mock.queue('完成后给我一个总结'))
        add('第二条插话，可撤回或立即发送', () => mock.queue('这条稍后撤回'))
        add(
          '撤回第二条，回填输入框',
          () => {
            if (mock.rows[1]) mock.withdraw(mock.rows[1])
          },
          1600
        )
        result(first, exec('Tests passed'))
        add('第一条排队消息送达', () => {
          if (mock.rows[0]) mock.deliver(mock.rows[0])
        })
      } else if (scenario === 'error') {
        result(first, exec('Test failed', 1))
        event('显示完整错误原文（模拟）', {
          type: 'RUN_ERROR',
          message: [
            'failed to create response: POST "https://api.example.com/v1/responses": 502 Bad Gateway',
            '{"error":{"message":"The upstream server closed the connection before sending a complete response.","type":"upstream_error","code":"upstream_connection_closed"},"request_id":"demo-request-001"}',
          ].join('\n'),
          code: 'upstream_error',
        })
        return done()
      } else {
        const second = tool('exec_command', { cmd: 'bun run type-check' })
        result(second, exec('Type check passed'))
        result(first, exec('24 tests passed'))
      }
    }
  }
  if (
    ['background', 'automatic', 'failed', 'cancelled', 'timed_out', 'interrupted'].includes(
      scenario
    )
  ) {
    const call = tool('exec_command', {
      cmd: 'sleep 120; echo done',
      ...(scenario === 'automatic' ? {} : { yield_time_ms: 250 }),
    })
    add(
      scenario === 'automatic' ? '默认等待时间结束，原调用转后台' : '短等待后返回会话回执',
      () => mock.background(call),
      scenario === 'automatic' ? 1800 : 300
    )
    text('任务正在后台运行，完成后我会继续。')
    add('当前轮结束，后台任务继续', mock.finish)
    if (scenario === 'background') {
      add('后台期间继续对话', () => mock.user('17 加 25 等于多少？'))
      add('新一轮开始', mock.start)
      text('等于 42。')
      add('当前轮结束', mock.finish)
    }
    const taskStatus: Exclude<BackgroundTask['status'], 'running'> =
      scenario === 'background' || scenario === 'automatic'
        ? 'completed'
        : (scenario as Exclude<BackgroundTask['status'], 'running'>)
    add('任务进入终态', () => mock.settleTask(taskStatus), 1500)
    add('完成通知唤醒', mock.start)
    notice('后台通知入队并送达', {
      role: 'user',
      content: `<system-reminder kind="task_notification" status="${taskStatus}">后台任务已结束，请报告结果。</system-reminder>`,
      extra: {
        _display: {
          system_reminder: {
            type: 'background_task',
            task_id: mock.tasks[0]?.id ?? 'task',
            status: taskStatus,
            output: '后台任务已结束，请报告结果。',
          },
        },
      },
    })
    text('后台任务已经结束，结果已收到。')
  } else if (scenario === 'interactive') {
    const call = tool('exec_command', {
      cmd: "printf 'Continue? [y/N] '; read x; echo got $x",
      tty: true,
    })
    add('等待时间结束，停在提示符转后台', () => mock.background(call, 'Continue? [y/N] '), 1500)
    const task = () => mock.tasks[0]?.id ?? ''
    const poll = (args: Record<string, unknown>, output: string, exited?: number) => {
      const id = tool('write_stdin', { session_id: task(), ...args })
      add('write_stdin 返回', () =>
        mock.emit({
          type: 'TOOL_CALL_RESULT',
          toolCallId: id,
          messageId: mock.uid('result'),
          content:
            'Wall time: 0.2500 seconds\n' +
            (exited === undefined
              ? `Process running with session ID ${task()}\n`
              : `Process exited with code ${exited}\n`) +
            'Output:\n' +
            output,
        })
      )
    }
    poll({ chars: 'y\n' }, 'Continue? [y/N] y\ngot y\n', 0)
    text('已回答 y，命令正常结束。')
    add('当前轮结束', mock.finish)
    add('第二条命令在后台等待输入', mock.start)
    const second = tool('exec_command', { cmd: 'python3 -q', tty: true, yield_time_ms: 250 })
    add('会话回执', () => mock.background(second, '>>> '), 300)
    add('当前轮结束，后台命令继续', mock.finish)
    add('等输入通知唤醒', mock.start, 1500)
    notice('等输入通知送达', {
      role: 'user',
      content: '<system-reminder>后台命令可能在等待输入。</system-reminder>',
      extra: {
        _display: {
          system_reminder: {
            type: 'background_task_input',
            task_id: mock.tasks[1]?.id ?? 'task',
            tail: '>>> ',
          },
        },
      },
    })
    poll({ chars: '\x03' }, 'KeyboardInterrupt\n>>> ')
    poll({}, '')
    text('解释器仍在运行，已发送 ^C。')
  } else if (scenario.startsWith('ask_')) {
    const multi = scenario === 'ask_engaged'
    const questions = multi
      ? [
          {
            question: '数据库用哪个？',
            header: '数据库',
            multiSelect: false,
            options: [
              { label: 'Postgres (Recommended)', description: '团队已有运维经验' },
              { label: 'MySQL', description: '另一个项目在用' },
            ],
          },
          {
            question: '首版要做哪些功能？',
            header: '功能',
            multiSelect: true,
            options: [
              { label: '登录', description: 'OIDC 单点登录' },
              { label: '计费', description: '按量计费' },
            ],
          },
        ]
      : [
          {
            question: '部署到哪个环境？',
            header: '环境',
            multiSelect: false,
            options: [
              { label: '预发 (Recommended)', description: '先在预发验证' },
              { label: '生产', description: '直接上线' },
            ],
          },
        ]
    text('动手之前先确认一下。')
    const call = tool('AskUserQuestion', { questions })
    add('服务端挂起问题，卡片强制展开', () =>
      mock.ask(
        call,
        questions.map((q) => q.question)
      )
    )
    // The person clicks the real card; the card's own requests reach the server.
    const pick = (label: string) => mock.click('[data-testid="ask-user"] input', label)
    const leave = (label: string) => add(label, () => mock.away(call), 1400)
    const back = (label: string) => add(label, () => mock.back(call), 2600)
    if (scenario === 'ask_answer') {
      leave('页面失焦，倒计时展开进场')
      back('回到页面，倒计时收起')
      add(
        '点选「预发」，点提交',
        () => {
          pick('预发 (Recommended)')
          mock.click('[data-testid="ask-user"] .ask-user-submit')
          mock.answer(call, [{ selected: ['预发 (Recommended)'] }])
        },
        1400
      )
      add('结果到达，卡片只读', () => undefined, 900)
      text('好的，部署到预发。')
    } else if (scenario === 'ask_timeout') {
      leave('页面失焦，倒计时展开进场')
      add('剩 10 秒，进入警示色', () => undefined, ASK_USER_LAB_TIMEOUT_MS - 10_000)
      add('到点不自动提交，等服务端结算', () => undefined, 10_000)
      add(
        '不作答结算，选项都不勾',
        () => {
          mock.settle(call)
          mock.back(call)
        },
        700
      )
      text('没收到回答，我先按预发处理，稍后再确认。')
    } else {
      add(
        '勾选第一题，开始作答',
        () => {
          pick('Postgres (Recommended)')
          mock.engage(call)
        },
        1400
      )
      leave('作答中失焦，不出倒计时')
      back('回到页面')
      add('勾选第二题', () => pick('登录'), 1200)
      add(
        '点提交',
        () => {
          mock.click('[data-testid="ask-user"] .ask-user-submit')
          mock.answer(call, [{ selected: ['Postgres (Recommended)'] }, { selected: ['登录'] }])
        },
        1000
      )
      add('结果到达，卡片只读', () => undefined, 900)
      text('好的，用 Postgres，首版先做登录。')
    }
  } else if (scenario === 'markdown') {
    const fence = String.fromCharCode(96).repeat(3)
    text(
      '## 检查结果\n\n- 消息入场正常\n- 工具状态正确\n\n| 项目 | 结果 |\n| --- | --- |\n| 测试 | 通过 |\n| 构建 | 通过 |\n\n' +
        fence +
        'ts\nconst task = { status: "completed" }\nconsole.log(task)\n' +
        fence +
        '\n\n> 内容逐渐变长时，观察气泡与滚动是否平滑。'
    )
  } else if (scenario === 'retry') {
    result(tool('list_environments', {}), '{"environments":[{"name":"我的电脑"}]}')
    event('等待电脑重连', {
      type: 'CUSTOM',
      name: 'run_retry',
      value: { reason: 'machine_disconnected', attempt: 1, phase: 'waiting' },
    })
    add('保持等待状态', () => undefined, 3000)
    event('重试当前请求', {
      type: 'CUSTOM',
      name: 'run_retry',
      value: { reason: 'machine_disconnected', attempt: 1, phase: 'retrying' },
    })
    add('等待请求响应', () => undefined, 2000)
    event('请求恢复', {
      type: 'CUSTOM',
      name: 'run_retry',
      value: { reason: 'machine_disconnected', attempt: 1, phase: 'recovered' },
    })
    event('请求重试', {
      type: 'CUSTOM',
      name: 'run_retry',
      value: { reason: 'transient', attempt: 1 },
    })
    event('切换备用服务', {
      type: 'CUSTOM',
      name: 'provider_fallback',
      value: {
        from_provider_name: '模拟服务 A',
        to_provider_name: '模拟服务 B',
        reason: 'timeout',
        attempt: 2,
      },
    })
    text('已恢复连接，继续回答。')
  } else if (scenario === 'stop') {
    text('我正在整理检查结果，接下来')
    add('用户停止当前轮', mock.cancel)
    add('停止后再次输入', () => mock.user('先给我简短结论。'))
    add('重新开始', mock.start)
    text('结论：这是一段可控的模拟回复。')
  } else if (scenario === 'images') {
    text('收到图片，这是模拟生成的预览。')
    event('图片结果到达', {
      type: 'CUSTOM',
      name: 'image_content',
      value: { messageId: mock.uid('image'), url: picture },
    })
  } else {
    text(
      scenario === 'scroll'
        ? '这是新到达的内容。向上滚动查看历史，检查是否保持阅读位置。'
        : '消息与工具处理完成。现在可以检查气泡出现、文本增长和结束时的过渡。',
      answer
    )
  }
  add('本轮结束', mock.finish, 700)
  if (scenario === 'text') {
    add('第二轮用户气泡', () => mock.user('再补充一句。'))
    add('第二轮等待', mock.start)
    text('这里是第二轮回复。')
    add('第二轮结束', mock.finish)
  }
  if (scenario === 'history') {
    add('模拟重新连接后的历史快照', mock.persist)
    add('恢复完成，保持原消息身份', () => undefined)
  }
  if (scenario === 'branch') {
    add('显示分支选择器，可编辑或重试', mock.branch)
    add('通过真实 API 切换到第二个分支', () => mock.switchBranch('mock-branch-b'), 1200)
  }
  return done()
}
