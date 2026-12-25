<script setup lang="ts">
import { ref, computed, nextTick, onBeforeUnmount, onMounted, provide } from 'vue'
import { createWireStreamHandler } from '@/features/chat/composables/wireStreamHandler'
import type { WireStreamHandler } from '@/features/chat/composables/wireStreamHandler'
import { groupFriendlyToolCallMessages } from '@/features/chat/groupToolCallMessages'
import MessageBubble from '@/components/chat/MessageBubble.vue'
import { webFetchIconCacheBustKey } from '@/components/chat/toolCall/webFetchIconCache'
import type { Message } from '@/features/chat/types'
import type { WireEvent } from '@/shared/types'

// ---------------------------------------------------------------------------
// Reactive state
// ---------------------------------------------------------------------------

const CONV_ID = 'debug-conv'
const messagesMap = ref<Record<string, Message[]>>({ [CONV_ID]: [] })
const eventLog = ref<{ idx: number; type: string; raw: WireEvent }[]>([])
const autoPlaySpeed = ref(400) // ms between steps
const isAutoPlaying = ref(false)
const currentPreset = ref<string | null>(null)
const presetStep = ref(0)
const iconCacheBustKey = ref('')
const cacheClearStatus = ref('')

let eventCounter = 0
let tcCounter = 0
let msgCounter = 0
let autoPlayTimer: ReturnType<typeof setTimeout> | null = null
let cacheClearStatusTimer: ReturnType<typeof setTimeout> | null = null

provide(webFetchIconCacheBustKey, iconCacheBustKey)

// ---------------------------------------------------------------------------
// Handler creation
// ---------------------------------------------------------------------------

let handler: WireStreamHandler = createHandler()

function createHandler(): WireStreamHandler {
  return createWireStreamHandler({
    getConversationId: () => CONV_ID,
    messagesMap,
    onRunComplete: () => {
      eventLog.value.push({
        idx: ++eventCounter,
        type: '--- onRunComplete ---',
        raw: { type: 'RUN_FINISHED' } as WireEvent,
      })
    },
  })
}

function reset() {
  stopAutoPlay()
  messagesMap.value = { [CONV_ID]: [] }
  eventLog.value = []
  eventCounter = 0
  tcCounter = 0
  msgCounter = 0
  currentPreset.value = null
  presetStep.value = 0
  handler = createHandler()
}

function setCacheClearStatus(message: string) {
  cacheClearStatus.value = message
  if (cacheClearStatusTimer) clearTimeout(cacheClearStatusTimer)
  cacheClearStatusTimer = setTimeout(() => {
    cacheClearStatus.value = ''
    cacheClearStatusTimer = null
  }, 2500)
}

async function clearDebugIconCache() {
  iconCacheBustKey.value = `${Date.now()}`

  if (!('caches' in window)) {
    setCacheClearStatus('Icon URLs refreshed')
    return
  }

  try {
    const keys = await caches.keys()
    await Promise.all(keys.map((key) => caches.delete(key)))
    setCacheClearStatus(keys.length ? `Cleared ${keys.length} cache(s)` : 'Icon URLs refreshed')
  } catch {
    setCacheClearStatus('Icon URLs refreshed')
  }
}

// ---------------------------------------------------------------------------
// Fire event
// ---------------------------------------------------------------------------

const messageListRef = ref<HTMLElement | null>(null)

function fire(event: WireEvent) {
  eventLog.value.push({ idx: ++eventCounter, type: event.type, raw: event })
  handler.handleEvent(event)
  nextTick(() => {
    if (messageListRef.value) {
      messageListRef.value.scrollTop = messageListRef.value.scrollHeight
    }
  })
}

// ---------------------------------------------------------------------------
// Single-step event helpers
// ---------------------------------------------------------------------------

function fireRunStarted() {
  fire({ type: 'RUN_STARTED', threadId: 'debug-thread' })
}
function fireReasoningStart() {
  fire({ type: 'REASONING_START', messageId: `msg-${++msgCounter}` })
}
function fireReasoningContent(text = '思考中...') {
  fire({ type: 'REASONING_MESSAGE_CONTENT', messageId: `msg-${msgCounter}`, delta: text })
}
function fireReasoningEnd() {
  fire({ type: 'REASONING_END', messageId: `msg-${msgCounter}` })
}
function fireTextStart() {
  fire({
    type: 'TEXT_MESSAGE_START',
    messageId: `msg-${++msgCounter}`,
    role: 'assistant',
  })
}
function fireTextContent(text = '回复内容') {
  fire({ type: 'TEXT_MESSAGE_CONTENT', messageId: `msg-${msgCounter}`, delta: text })
}
function fireTCStart(name = 'search') {
  fire({ type: 'TOOL_CALL_START', toolCallId: `tc-${++tcCounter}`, toolCallName: name })
}
function fireTCArgs(args = '{"query":"test"}') {
  fire({ type: 'TOOL_CALL_ARGS', toolCallId: `tc-${tcCounter}`, delta: args })
}
function fireTCEnd() {
  fire({ type: 'TOOL_CALL_END', toolCallId: `tc-${tcCounter}` })
}
function fireTCResult(content = 'tool result here') {
  fire({ type: 'TOOL_CALL_RESULT', toolCallId: `tc-${tcCounter}`, content })
}
function fireTCMetadata(meta: { title?: string; url?: string; host?: string; favicon?: string }) {
  // 模拟后端在 TOOL_CALL_RESULT 之后补发的展示元数据旁路事件
  fire({
    type: 'CUSTOM',
    name: 'tool_result_metadata',
    value: { tool_call_id: `tc-${tcCounter}`, web_fetch: meta },
  })
}
function fireRunFinished() {
  fire({ type: 'RUN_FINISHED' } as WireEvent)
}
function fireRetry(attempt: number, error: string) {
  fire({
    type: 'CUSTOM',
    name: 'run_retry',
    value: {
      reason: 'request_failed',
      attempt,
      max_retries: 10,
      switchable: true,
      channel: 'A',
      error,
      delay_ms: 2000,
    },
  })
}
const LONG_ERROR =
  'Post "https://api.example.com/v1/chat/completions": stream error: stream ID 7; INTERNAL_ERROR; received from peer — upstream closed the connection before the first byte, retrying with backoff'
function fireRunError(msg = 'something went wrong') {
  fire({ type: 'RUN_ERROR', message: msg } as WireEvent)
}

// ---------------------------------------------------------------------------
// Presets
// ---------------------------------------------------------------------------

interface PresetStep {
  label: string
  fn: () => void
}

interface MultiFileEditDemo {
  label: string
  result: string
  chunks: string[]
}

interface MultiFileReadDemo {
  label: string
  result: Record<string, unknown>
  chunks: string[]
}

interface MultiFileWriteDemo {
  label: string
  result: string
  chunks: string[]
}

function splitDemoArgs(args: string, chunkSize = 180): string[] {
  const chunks: string[] = []
  for (let index = 0; index < args.length; index += chunkSize) {
    chunks.push(args.slice(index, index + chunkSize))
  }
  return chunks
}

function makeMultiFileEditDemo(
  label: string,
  args: Record<string, unknown>,
  result: string
): MultiFileEditDemo {
  return {
    label,
    result,
    chunks: splitDemoArgs(JSON.stringify(args)),
  }
}

function buildMultiFileEditSteps(demo: MultiFileEditDemo): PresetStep[] {
  return [
    { label: `TC_START(${demo.label})`, fn: () => fireTCStart('MultiEdit') },
    ...demo.chunks.map((chunk, index) => ({
      label: `TC_ARGS ${demo.label} ${index + 1}`,
      fn: () => fireTCArgs(chunk),
    })),
    { label: `TC_END(${demo.label})`, fn: fireTCEnd },
    { label: `TC_RESULT(${demo.label})`, fn: () => fireTCResult(demo.result) },
  ]
}

function makeMultiFileReadDemo(
  label: string,
  args: Record<string, unknown>,
  result: Record<string, unknown>
): MultiFileReadDemo {
  return {
    label,
    result,
    chunks: splitDemoArgs(JSON.stringify(args), 120),
  }
}

function buildMultiFileReadSteps(demo: MultiFileReadDemo): PresetStep[] {
  return [
    { label: `TC_START(${demo.label})`, fn: () => fireTCStart('Read') },
    ...demo.chunks.map((chunk, index) => ({
      label: `TC_ARGS ${demo.label} ${index + 1}`,
      fn: () => fireTCArgs(chunk),
    })),
    { label: `TC_END(${demo.label})`, fn: fireTCEnd },
    { label: `TC_RESULT(${demo.label})`, fn: () => fireTCResult(JSON.stringify(demo.result)) },
  ]
}

function makeMultiFileWriteDemo(
  label: string,
  args: Record<string, unknown>,
  result: string
): MultiFileWriteDemo {
  return {
    label,
    result,
    chunks: splitDemoArgs(JSON.stringify(args), 140),
  }
}

function buildMultiFileWriteSteps(demo: MultiFileWriteDemo): PresetStep[] {
  return [
    { label: `TC_START(${demo.label})`, fn: () => fireTCStart('Write') },
    ...demo.chunks.map((chunk, index) => ({
      label: `TC_ARGS ${demo.label} ${index + 1}`,
      fn: () => fireTCArgs(chunk),
    })),
    { label: `TC_END(${demo.label})`, fn: fireTCEnd },
    { label: `TC_RESULT(${demo.label})`, fn: () => fireTCResult(demo.result) },
  ]
}

const editDemoArgs = JSON.stringify({
  file_path: '/workspace/src/components/chat/ToolCallBubble.vue',
  edits: [
    {
      line_number: 72,
      old_string:
        "const readView = computed(() => (friendlyView.value?.kind === 'read' ? friendlyView.value : null))",
      new_string:
        "const readView = computed(() => (friendlyView.value?.kind === 'read' ? friendlyView.value : null))\nconst editView = computed(() => (friendlyView.value?.kind === 'edit' ? friendlyView.value : null))",
    },
    {
      line_number: 246,
      old_string: '<Search v-else class="h-3 w-3 shrink-0 text-primary" />',
      new_string:
        '<PencilLine v-else-if="friendlyView.kind === \'edit\'" class="h-3 w-3 shrink-0 text-primary" />\n<Search v-else class="h-3 w-3 shrink-0 text-primary" />',
    },
  ],
})
const editDemoArgChunks = [
  editDemoArgs.slice(0, 96),
  editDemoArgs.slice(96, 244),
  editDemoArgs.slice(244, 420),
  editDemoArgs.slice(420),
]

const writeDemoArgs = JSON.stringify({
  file_path: '/workspace/src/components/chat/ToolCallWriteView.vue',
  content: [
    '<script setup lang="ts">',
    "import type { FriendlyWriteView } from './toolCallFriendly'",
    "import ToolCallWriteFileView from './ToolCallWriteFileView.vue'",
    '',
    'defineProps<{',
    '  write: FriendlyWriteView',
    '  isRunning?: boolean',
    '}>()',
    '</' + 'script>',
    '',
    '<template>',
    '  <ToolCallWriteFileView :write="write" :is-running="isRunning" />',
    '</' + 'template>',
  ].join('\n'),
})
const writeDemoArgChunks = [
  writeDemoArgs.slice(0, 100),
  writeDemoArgs.slice(100, 250),
  writeDemoArgs.slice(250, 430),
  writeDemoArgs.slice(430),
]

const multiFileEditDemos = [
  makeMultiFileEditDemo(
    'MessageBubble.layout.test.ts',
    {
      file_path: '/workspace/src/components/chat/MessageBubble.layout.test.ts',
      edits: [
        {
          line_number: 449,
          old_string: [
            "expect(wrapper.text()).toContain('ToolCallBubble.vue')",
            "expect(wrapper.text()).toContain('2 处修改')",
          ].join('\n'),
          new_string: [
            "expect(wrapper.text()).toContain('src/components/chat/ToolCallBubble.vue')",
            "expect(wrapper.text()).toContain('+3')",
            "expect(wrapper.text()).toContain('-2')",
            "expect(wrapper.text()).not.toContain('2 处修改')",
            "expect(wrapper.text()).not.toContain('1 行改为 2 行')",
            "expect(wrapper.text()).not.toContain('1 行替换')",
            "expect(wrapper.text()).not.toContain('/workspace/src/components/chat/ToolCallBubble.vue')",
          ].join('\n'),
        },
      ],
    },
    'Applied 1 edit to MessageBubble.layout.test.ts'
  ),
  makeMultiFileEditDemo(
    'ToolCallEditView.vue',
    {
      file_path: '/workspace/src/components/chat/ToolCallEditView.vue',
      edits: [
        {
          line_number: 1,
          old_string: [
            '<script setup lang="ts">',
            "import { computed } from 'vue'",
            "import type { FriendlyEditView } from './toolCallFriendly'",
            '',
            'const props = defineProps<{',
            '  edit: FriendlyEditView',
            '  isRunning?: boolean',
            '}>()',
            '',
            'const summary = computed(() => props.edit.edits.map((edit) => edit.summary))',
            '</' + 'script>',
            '',
            '<template>',
            '  <div class="mt-1.5 space-y-1.5 text-xs">',
            '    <div v-for="item in edit.edits" :key="item.id">',
            '      {{ item.summary }}',
            '    </div>',
            '  </div>',
            '</' + 'template>',
            'const legacyFooter = true',
          ].join('\n'),
          new_string: [
            '<script setup lang="ts">',
            "import { computed, ref } from 'vue'",
            "import { FileText } from 'lucide-vue-next'",
            "import type { FriendlyEditLine, FriendlyEditView } from './toolCallFriendly'",
            '',
            'const props = defineProps<{',
            '  edit: FriendlyEditView',
            '  isRunning?: boolean',
            '}>()',
            '',
            'const previewOpen = ref(false)',
            'const addedLineCount = computed(() =>',
            '  props.edit.edits.reduce((total, item) => total + item.newLines.length, 0)',
            ')',
            'const removedLineCount = computed(() =>',
            '  props.edit.edits.reduce((total, item) => total + item.oldLines.length, 0)',
            ')',
            '</' + 'script>',
          ].join('\n'),
        },
      ],
    },
    'Applied 1 edit to ToolCallEditView.vue'
  ),
  makeMultiFileEditDemo(
    'toolCallFriendly.test.ts',
    {
      file_path: '/workspace/src/components/chat/toolCallFriendly.test.ts',
      edits: [
        {
          line_number: 436,
          old_string: '',
          new_string: [
            "it('counts pure insert edits without a fake removed line', () => {",
            "  const view = buildFriendlyToolView('Edit', {",
            "    file_path: '/workspace/src/components/chat/newFriendlyView.ts',",
            '    line_number: 10,',
            "    old_string: '',",
            "    new_string: 'export const first = true\\nexport const second = true',",
            '  })',
            "  expect(view?.kind).toBe('edit')",
            '})',
          ].join('\n'),
        },
      ],
    },
    'Applied 1 edit to toolCallFriendly.test.ts'
  ),
]

const multiFileReadDemos = [
  makeMultiFileReadDemo(
    'ToolCallReadView.vue',
    {
      file_path: '/workspace/src/components/chat/ToolCallReadView.vue',
      offset: 1,
      limit: 8,
    },
    {
      type: 'text',
      file_path: '/workspace/src/components/chat/ToolCallReadView.vue',
      content: [
        '1\t<script setup lang="ts">',
        "2\timport type { FriendlyReadView } from './toolCallFriendly'",
        "3\timport ToolCallReadFileView from './ToolCallReadFileView.vue'",
        '4\t',
        '5\tdefineProps<{',
        '6\t  read: FriendlyReadView',
        '7\t  isRunning?: boolean',
        '8\t}>()',
      ].join('\n'),
      num_lines: 8,
      start_line: 1,
      total_lines: 12,
    }
  ),
  makeMultiFileReadDemo(
    'toolCallFriendly.ts',
    {
      file_path: '/workspace/src/components/chat/toolCallFriendly.ts',
      offset: 120,
      limit: 6,
    },
    {
      type: 'text',
      file_path: '/workspace/src/components/chat/toolCallFriendly.ts',
      content: [
        '120\tfunction normalizeGrepMode(value: string): FriendlyGrepMode {',
        "121\t  if (value === 'content' || value === 'count') return value",
        "122\t  return 'files_with_matches'",
        '123\t}',
        '124\t',
        "125\tfunction shouldRequireCompleteFriendlyView(status: FriendlyToolBuildOptions['status']): boolean {",
      ].join('\n'),
      num_lines: 6,
      start_line: 120,
      total_lines: 430,
    }
  ),
  makeMultiFileReadDemo(
    'MessageBubble.vue',
    {
      file_path: '/workspace/src/components/chat/MessageBubble.vue',
      offset: 440,
      limit: 7,
    },
    {
      type: 'text',
      file_path: '/workspace/src/components/chat/MessageBubble.vue',
      content: [
        '440\tinterface SingleToolCallRenderItem {',
        "441\t  kind: 'single'",
        '442\t  id: string',
        '443\t  toolCall: ToolCallState',
        '444\t  toolIndex: number',
        '445\t}',
        '446\t',
      ].join('\n'),
      num_lines: 7,
      start_line: 440,
      total_lines: 960,
    }
  ),
]

const multiFileWriteDemos = [
  makeMultiFileWriteDemo(
    'ToolCallWriteView.vue',
    {
      file_path: '/workspace/src/components/chat/ToolCallWriteView.vue',
      content: [
        '<script setup lang="ts">',
        "import type { FriendlyWriteView } from './toolCallFriendly'",
        "import ToolCallWriteFileView from './ToolCallWriteFileView.vue'",
        '',
        'defineProps<{',
        '  write: FriendlyWriteView',
        '  isRunning?: boolean',
        '}>()',
        '</' + 'script>',
        '',
        '<template>',
        '  <ToolCallWriteFileView :write="write" :is-running="isRunning" />',
        '</' + 'template>',
      ].join('\n'),
    },
    'Created ToolCallWriteView.vue'
  ),
  makeMultiFileWriteDemo(
    'ToolCallWriteGroupBubble.vue',
    {
      file_path: '/workspace/src/components/chat/ToolCallWriteGroupBubble.vue',
      content: [
        '<script setup lang="ts">',
        "import { computed, ref } from 'vue'",
        "import { Code2, FilePlus2 } from 'lucide-vue-next'",
        "import ToolCallWriteFileView from './ToolCallWriteFileView.vue'",
        '',
        'const showRawDetails = ref(false)',
        "const statusLabel = computed(() => '已完成')",
        '</' + 'script>',
      ].join('\n'),
    },
    'Created ToolCallWriteGroupBubble.vue'
  ),
  makeMultiFileWriteDemo(
    'toolCallFriendly.write.test.ts',
    {
      file_path: '/workspace/src/components/chat/toolCallFriendly.write.test.ts',
      content: [
        "import { describe, expect, it } from 'vitest'",
        "import { buildFriendlyToolView } from './toolCallFriendly'",
        '',
        "describe('Write friendly tool view', () => {",
        "  it('counts written lines', () => {",
        "    const view = buildFriendlyToolView('Write', {",
        "      file_path: '/workspace/src/App.vue',",
        "      content: '<template>\\n  <App />\\n</template>',",
        '    })',
        "    expect(view?.kind).toBe('write')",
        '  })',
        '})',
      ].join('\n'),
    },
    'Created toolCallFriendly.write.test.ts'
  ),
]

const presets: Record<string, PresetStep[]> = {
  // The line stays where it happened: heading the row, what follows below it.
  开头请求失败后重试恢复: [
    { label: 'RUN_STARTED', fn: fireRunStarted },
    { label: 'run_retry 1（长报错）', fn: () => fireRetry(1, LONG_ERROR) },
    { label: 'REASONING_START', fn: fireReasoningStart },
    { label: 'REASONING 1', fn: () => fireReasoningContent('先看看指标的变化趋势。') },
    { label: 'REASONING 2', fn: () => fireReasoningContent('再对比两次检查的结论。') },
    { label: 'REASONING_END', fn: fireReasoningEnd },
    { label: 'TEXT_START', fn: fireTextStart },
    { label: 'TEXT_CONTENT', fn: () => fireTextContent('结论：两次检查结果一致，变化不大。') },
    { label: 'RUN_FINISHED', fn: fireRunFinished },
  ],
  工具之后请求失败后重试恢复: [
    { label: 'RUN_STARTED', fn: fireRunStarted },
    { label: 'TC_START(Read)', fn: () => fireTCStart('Read') },
    { label: 'TC_ARGS', fn: () => fireTCArgs('{"file_path":"/tmp/report.md"}') },
    { label: 'TC_END', fn: fireTCEnd },
    { label: 'TC_RESULT', fn: () => fireTCResult('# 报告') },
    { label: 'run_retry 1', fn: () => fireRetry(1, '上游 503') },
    { label: 'run_retry 2（长报错）', fn: () => fireRetry(2, LONG_ERROR) },
    { label: 'TEXT_START', fn: fireTextStart },
    { label: 'TEXT_CONTENT', fn: () => fireTextContent('读完了，报告的要点如下。') },
    { label: 'RUN_FINISHED', fn: fireRunFinished },
  ],
  'update_plan friendly UI（流式输入）': [
    { label: 'RUN_STARTED', fn: fireRunStarted },
    { label: 'TC_START(update_plan)', fn: () => fireTCStart('update_plan') },
    { label: 'TC_ARGS open', fn: () => fireTCArgs('{"todos":[') },
    {
      label: 'TC_ARGS completed item',
      fn: () => fireTCArgs('{"content":"调研当前 tool call UI","status":"completed"},'),
    },
    {
      label: 'TC_ARGS in-progress content',
      fn: () => fireTCArgs('{"content":"实现 update_plan friendly UI"'),
    },
    {
      label: 'TC_ARGS in-progress status',
      fn: () => fireTCArgs(',"status":"in_progress"},'),
    },
    {
      label: 'TC_ARGS pending item',
      fn: () => fireTCArgs('{"content":"补充流式动态 demo","status":"pending"}]}'),
    },
    { label: 'TC_END', fn: fireTCEnd },
    { label: 'TC_RESULT', fn: () => fireTCResult('计划已更新') },
    { label: 'TEXT_START', fn: fireTextStart },
    {
      label: 'TEXT_CONTENT',
      fn: () => fireTextContent('我已经把 update_plan 渲染成更容易扫读的计划列表。'),
    },
    { label: 'RUN_FINISHED', fn: fireRunFinished },
  ],
  'update_plan friendly UI（空计划项）': [
    { label: 'RUN_STARTED', fn: fireRunStarted },
    { label: 'TC_START(update_plan)', fn: () => fireTCStart('update_plan') },
    { label: 'TC_ARGS empty todos', fn: () => fireTCArgs('{"todos":[]}') },
    { label: 'TC_END', fn: fireTCEnd },
    { label: 'TC_RESULT', fn: () => fireTCResult('暂无计划项') },
    { label: 'RUN_FINISHED', fn: fireRunFinished },
  ],
  'exec_command friendly UI（流式命令）': [
    { label: 'RUN_STARTED', fn: fireRunStarted },
    { label: 'TC_START(exec_command)', fn: () => fireTCStart('exec_command') },
    { label: 'TC_ARGS command line 1', fn: () => fireTCArgs('{"cmd":"set -e\\n') },
    {
      label: 'TC_ARGS command line 2',
      fn: () => fireTCArgs('bun run test -- src/components/chat/MessageBubble.layout.test.ts\\n'),
    },
    {
      label: 'TC_ARGS command line 3',
      fn: () => fireTCArgs('bun run type-check\\n'),
    },
    {
      label: 'TC_ARGS command line 4',
      fn: () => fireTCArgs('git diff -- src/components/chat/ToolCallCommandView.vue\\n'),
    },
    {
      label: 'TC_ARGS command line 5',
      fn: () => fireTCArgs('git status --short",'),
    },
    {
      label: 'TC_ARGS workdir',
      fn: () => fireTCArgs('"workdir":"/workspace/eino-flow-ui"}'),
    },
    { label: 'TC_END', fn: fireTCEnd },
    {
      label: 'TC_RESULT',
      fn: () =>
        fireTCResult(
          'Wall time: 3.1020 seconds\nProcess exited with code 0\nOutput:\ncollecting friendly tool tests\nsrc/components/chat/toolCallFriendly.test.ts passed\nsrc/components/chat/MessageBubble.layout.test.ts passed\ncommand output folding passed\n7 tests passed\n'
        ),
    },
    { label: 'TEXT_START', fn: fireTextStart },
    {
      label: 'TEXT_CONTENT',
      fn: () => fireTextContent('命令执行完成，相关 friendly tool 测试通过。'),
    },
    { label: 'RUN_FINISHED', fn: fireRunFinished },
  ],
  'Read friendly UI（流式读取）': [
    { label: 'RUN_STARTED', fn: fireRunStarted },
    { label: 'TC_START(Read)', fn: () => fireTCStart('Read') },
    {
      label: 'TC_ARGS file',
      fn: () => fireTCArgs('{"file_path":"/workspace/src/components/chat/toolCallFriendly.ts",'),
    },
    { label: 'TC_ARGS offset', fn: () => fireTCArgs('"offset":120,') },
    { label: 'TC_ARGS limit', fn: () => fireTCArgs('"limit":8}') },
    { label: 'TC_END', fn: fireTCEnd },
    {
      label: 'TC_RESULT',
      fn: () =>
        fireTCResult(
          JSON.stringify({
            type: 'text',
            file_path: '/workspace/src/components/chat/toolCallFriendly.ts',
            content:
              '120\tfunction normalizeGrepMode(value: string): FriendlyGrepMode {\n' +
              "121\t  if (value === 'content' || value === 'count') return value\n" +
              "122\t  return 'files_with_matches'\n" +
              '123\t}\n' +
              '124\t\n' +
              "125\tfunction shouldRequireCompleteFriendlyView(status: FriendlyToolBuildOptions['status']): boolean {\n" +
              "126\t  return status === 'done' || status === 'error'\n" +
              '127\t}',
            num_lines: 8,
            start_line: 120,
            total_lines: 430,
          })
        ),
    },
    { label: 'TEXT_START', fn: fireTextStart },
    {
      label: 'TEXT_CONTENT',
      fn: () => fireTextContent('我把 Read 结果整理成文件路径、行号范围和代码片段。'),
    },
    { label: 'RUN_FINISHED', fn: fireRunFinished },
  ],
  'Edit friendly UI（流式编辑）': [
    { label: 'RUN_STARTED', fn: fireRunStarted },
    { label: 'TC_START(MultiEdit)', fn: () => fireTCStart('MultiEdit') },
    { label: 'TC_ARGS file', fn: () => fireTCArgs(editDemoArgChunks[0] ?? '') },
    { label: 'TC_ARGS edit 1', fn: () => fireTCArgs(editDemoArgChunks[1] ?? '') },
    { label: 'TC_ARGS edit 2', fn: () => fireTCArgs(editDemoArgChunks[2] ?? '') },
    { label: 'TC_ARGS close', fn: () => fireTCArgs(editDemoArgChunks[3] ?? '') },
    { label: 'TC_END', fn: fireTCEnd },
    { label: 'TC_RESULT', fn: () => fireTCResult('Applied 2 edits to ToolCallBubble.vue') },
    { label: 'TEXT_START', fn: fireTextStart },
    {
      label: 'TEXT_CONTENT',
      fn: () =>
        fireTextContent('我把 MultiEdit 结果整理成文件名和修改摘要，hover 可以看 old/new。'),
    },
    { label: 'RUN_FINISHED', fn: fireRunFinished },
  ],
  'Edit friendly UI（多文件编辑）': [
    { label: 'RUN_STARTED', fn: fireRunStarted },
    ...multiFileEditDemos.flatMap(buildMultiFileEditSteps),
    { label: 'TEXT_START', fn: fireTextStart },
    {
      label: 'TEXT_CONTENT',
      fn: () => fireTextContent('我连续编辑了 3 个文件，每个文件都可以 hover 查看 diff。'),
    },
    { label: 'RUN_FINISHED', fn: fireRunFinished },
  ],
  'Read friendly UI（多文件读取）': [
    { label: 'RUN_STARTED', fn: fireRunStarted },
    ...multiFileReadDemos.flatMap(buildMultiFileReadSteps),
    { label: 'TEXT_START', fn: fireTextStart },
    {
      label: 'TEXT_CONTENT',
      fn: () => fireTextContent('我连续读取了 3 个文件，每个文件都可以 hover 预览内容。'),
    },
    { label: 'RUN_FINISHED', fn: fireRunFinished },
  ],
  'Write friendly UI（流式写入）': [
    { label: 'RUN_STARTED', fn: fireRunStarted },
    { label: 'TC_START(Write)', fn: () => fireTCStart('Write') },
    { label: 'TC_ARGS file', fn: () => fireTCArgs(writeDemoArgChunks[0] ?? '') },
    { label: 'TC_ARGS content 1', fn: () => fireTCArgs(writeDemoArgChunks[1] ?? '') },
    { label: 'TC_ARGS content 2', fn: () => fireTCArgs(writeDemoArgChunks[2] ?? '') },
    { label: 'TC_ARGS close', fn: () => fireTCArgs(writeDemoArgChunks[3] ?? '') },
    { label: 'TC_END', fn: fireTCEnd },
    { label: 'TC_RESULT', fn: () => fireTCResult('Created ToolCallWriteView.vue') },
    { label: 'TEXT_START', fn: fireTextStart },
    {
      label: 'TEXT_CONTENT',
      fn: () => fireTextContent('我写入了一个新文件，默认只展示路径和新增行数。'),
    },
    { label: 'RUN_FINISHED', fn: fireRunFinished },
  ],
  'Write friendly UI（多文件写入）': [
    { label: 'RUN_STARTED', fn: fireRunStarted },
    ...multiFileWriteDemos.flatMap(buildMultiFileWriteSteps),
    { label: 'TEXT_START', fn: fireTextStart },
    {
      label: 'TEXT_CONTENT',
      fn: () => fireTextContent('我连续写入了 3 个文件，每个文件都可以 hover 预览内容。'),
    },
    { label: 'RUN_FINISHED', fn: fireRunFinished },
  ],
  'Grep friendly UI（流式搜索）': [
    { label: 'RUN_STARTED', fn: fireRunStarted },
    { label: 'TC_START(Grep)', fn: () => fireTCStart('Grep') },
    { label: 'TC_ARGS pattern', fn: () => fireTCArgs('{"pattern":"friendlyView",') },
    {
      label: 'TC_ARGS path',
      fn: () => fireTCArgs('"path":"src/components/chat",'),
    },
    {
      label: 'TC_ARGS glob',
      fn: () => fireTCArgs('"glob":"*.{ts,vue}",'),
    },
    {
      label: 'TC_ARGS mode',
      fn: () => fireTCArgs('"output_mode":"content","context":2,"head_limit":20}'),
    },
    { label: 'TC_END', fn: fireTCEnd },
    {
      label: 'TC_RESULT',
      fn: () =>
        fireTCResult(
          'src/components/chat/ToolCallBubble.vue-52-const parsedArgs = computed(() => parseToolPayload(props.toolCall.args))\n' +
            'src/components/chat/ToolCallBubble.vue-53-const parsedResult = computed(() => parseToolPayload(props.toolCall.result))\n' +
            'src/components/chat/ToolCallBubble.vue:54:const friendlyView = computed(() =>\n' +
            'src/components/chat/ToolCallBubble.vue-55-  buildFriendlyToolView(props.toolCall.name, parsedArgs.value, parsedResult.value)\n' +
            'src/components/chat/ToolCallBubble.vue-56-)\n' +
            '--\n' +
            'src/components/chat/ToolCallBubble.vue-213-          <ToolCallCommandView\n' +
            'src/components/chat/ToolCallBubble.vue-214-          />\n' +
            'src/components/chat/ToolCallBubble.vue:215:<template v-if="friendlyView">\n' +
            'src/components/chat/ToolCallBubble.vue-216-          <ToolCallGrepView\n' +
            'src/components/chat/ToolCallBubble.vue-217-            v-else-if="grepView"\n' +
            'src/components/chat/toolCallFriendly.ts-123-  parsedArgs: unknown,\n' +
            'src/components/chat/toolCallFriendly.ts-124-  parsedResult?: unknown\n' +
            'src/components/chat/toolCallFriendly.ts:125:export function buildFriendlyToolView(\n' +
            'src/components/chat/toolCallFriendly.ts-126-): FriendlyToolView | null {\n' +
            'src/components/chat/toolCallFriendly.ts-127-  if (isTodoWriteTool(toolName)) return buildTodoWriteView(parsedArgs)'
        ),
    },
    { label: 'TEXT_START', fn: fireTextStart },
    {
      label: 'TEXT_CONTENT',
      fn: () => fireTextContent('我把 Grep 结果整理成文件和行号列表，hover 行号可以看上下文。'),
    },
    { label: 'RUN_FINISHED', fn: fireRunFinished },
  ],
  'Glob friendly UI（流式查找文件）': [
    { label: 'RUN_STARTED', fn: fireRunStarted },
    { label: 'TC_START(Glob)', fn: () => fireTCStart('Glob') },
    {
      label: 'TC_ARGS pattern open',
      fn: () => fireTCArgs('{"pattern":"src/components/chat/**/*.'),
    },
    { label: 'TC_ARGS pattern close', fn: () => fireTCArgs('vue",') },
    { label: 'TC_ARGS path', fn: () => fireTCArgs('"path":"/workspace"}') },
    { label: 'TC_END', fn: fireTCEnd },
    {
      label: 'TC_RESULT',
      fn: () =>
        fireTCResult(
          JSON.stringify({
            files: [
              'src/components/chat/ToolCallBubble.vue',
              'src/components/chat/ToolCallGrepView.vue',
              'src/components/chat/ToolCallGlobView.vue',
              'src/components/chat/ToolCallReadFileView.vue',
              'src/components/chat/ToolCallWriteFileView.vue',
            ],
            numFiles: 5,
          })
        ),
    },
    { label: 'TEXT_START', fn: fireTextStart },
    {
      label: 'TEXT_CONTENT',
      fn: () => fireTextContent('我把 Glob 结果整理成匹配条件和文件列表。'),
    },
    { label: 'RUN_FINISHED', fn: fireRunFinished },
  ],
  'LS friendly UI（流式列目录）': [
    { label: 'RUN_STARTED', fn: fireRunStarted },
    { label: 'TC_START(LS)', fn: () => fireTCStart('LS') },
    {
      label: 'TC_ARGS path open',
      fn: () => fireTCArgs('{"path":"/workspace/src/components'),
    },
    {
      label: 'TC_ARGS path close',
      fn: () => fireTCArgs('/chat","ignore":["node_modules","dist"]}'),
    },
    { label: 'TC_END', fn: fireTCEnd },
    {
      label: 'TC_RESULT',
      fn: () =>
        fireTCResult(
          JSON.stringify({
            entries: [
              { name: 'messageBubble', path: 'messageBubble/', type: 'directory' },
              { name: 'ToolCallBubble.vue', path: 'ToolCallBubble.vue', type: 'file' },
              { name: 'ToolCallGrepView.vue', path: 'ToolCallGrepView.vue', type: 'file' },
              { name: 'ToolCallGlobView.vue', path: 'ToolCallGlobView.vue', type: 'file' },
              { name: 'ToolCallListView.vue', path: 'ToolCallListView.vue', type: 'file' },
            ],
            entryCount: 14,
          })
        ),
    },
    { label: 'TEXT_START', fn: fireTextStart },
    {
      label: 'TEXT_CONTENT',
      fn: () => fireTextContent('我把 LS 结果整理成目录项列表，只展示路径和类型，不读取文件内容。'),
    },
    { label: 'RUN_FINISHED', fn: fireRunFinished },
  ],
  'WebFetch friendly UI（后端 favicon + 标题）': [
    { label: 'RUN_STARTED', fn: fireRunStarted },
    { label: 'TC_START(WebFetch)', fn: () => fireTCStart('WebFetch') },
    {
      label: 'TC_ARGS url open',
      fn: () => fireTCArgs('{"url":"https://www.cloudwego.io/docs/eino'),
    },
    {
      label: 'TC_ARGS url close',
      fn: () => fireTCArgs('/","prompt":"总结 Eino 框架的核心概念"}'),
    },
    { label: 'TC_END', fn: fireTCEnd },
    {
      label: 'TC_RESULT',
      fn: () =>
        fireTCResult(
          'Eino is a Go framework for building LLM applications, offering composable components, a graph orchestration engine, and streaming support for agent workflows.'
        ),
    },
    {
      label: 'CUSTOM tool_result_metadata（后端真实 favicon + 标题）',
      fn: () =>
        fireTCMetadata({
          title: 'CloudWeGo Eino — LLM 应用开发框架',
          url: 'https://www.cloudwego.io/docs/eino/',
          host: 'www.cloudwego.io',
          favicon: 'https://www.cloudwego.io/favicons/favicon-16x16.png',
        }),
    },
    { label: 'TEXT_START', fn: fireTextStart },
    {
      label: 'TEXT_CONTENT',
      fn: () => fireTextContent('WebFetch 卡片显示了后端返回的真实 favicon 和网页标题。'),
    },
    { label: 'RUN_FINISHED', fn: fireRunFinished },
  ],
  'WebFetch friendly UI（无后端元数据 → DDG + H1 保底）': [
    { label: 'RUN_STARTED', fn: fireRunStarted },
    { label: 'TC_START(WebFetch)', fn: () => fireTCStart('WebFetch') },
    {
      label: 'TC_ARGS url open',
      fn: () => fireTCArgs('{"url":"https://go.dev/blog'),
    },
    {
      label: 'TC_ARGS url close',
      fn: () => fireTCArgs('/intro","prompt":"这篇博客讲了什么"}'),
    },
    { label: 'TC_END', fn: fireTCEnd },
    {
      label: 'TC_RESULT（正文首个 H1 作标题保底）',
      fn: () =>
        fireTCResult(
          '# Go 1.25 Release Notes\n\nThis release introduces faster builds, improved generics inference, and new standard library utilities for structured logging.'
        ),
    },
    // 不发 tool_result_metadata —— 模拟非 Firecrawl backend：favicon 走 DDG host 派生,标题取正文 H1
    { label: 'TEXT_START', fn: fireTextStart },
    {
      label: 'TEXT_CONTENT',
      fn: () =>
        fireTextContent(
          '后端没给元数据时:favicon 用 DuckDuckGo host 派生,标题取正文首个 H1(Go 1.25 Release Notes)。'
        ),
    },
    { label: 'RUN_FINISHED', fn: fireRunFinished },
  ],
  'WebSearch friendly UI（搜索结果列表）': [
    { label: 'RUN_STARTED', fn: fireRunStarted },
    { label: 'TC_START(WebSearch)', fn: () => fireTCStart('WebSearch') },
    {
      label: 'TC_ARGS query open',
      fn: () => fireTCArgs('{"query":"Eino framework docs",'),
    },
    {
      label: 'TC_ARGS domains close',
      fn: () => fireTCArgs('"allowed_domains":["cloudwego.io"]}'),
    },
    { label: 'TC_END', fn: fireTCEnd },
    {
      label: 'TC_RESULT',
      fn: () =>
        fireTCResult(
          'Web search results for query: "Eino framework docs"\n\n' +
            'Links: [{"title":"Eino overview","url":"https://www.cloudwego.io/docs/eino/","snippet":"Eino is a Go framework for building LLM applications."},{"title":"Eino quick start","url":"https://www.cloudwego.io/docs/eino/getting_started/quick_start/","snippet":"Build your first Eino graph and run it locally."}]\n\n' +
            'REMINDER: You MUST include the sources above in your response to the user using markdown hyperlinks.'
        ),
    },
    { label: 'TEXT_START', fn: fireTextStart },
    {
      label: 'TEXT_CONTENT',
      fn: () => fireTextContent('我把 WebSearch 结果整理成标题、域名和摘要列表。'),
    },
    { label: 'RUN_FINISHED', fn: fireRunFinished },
  ],
  'Reasoning → TC → Reasoning → Text': [
    { label: 'RUN_STARTED', fn: fireRunStarted },
    { label: 'REASONING_START', fn: fireReasoningStart },
    { label: 'REASONING_CONTENT', fn: () => fireReasoningContent('第一段思考...') },
    { label: 'REASONING_END', fn: fireReasoningEnd },
    { label: 'TC_START(search)', fn: () => fireTCStart('search') },
    { label: 'TC_ARGS', fn: () => fireTCArgs('{"q":"test"}') },
    { label: 'TC_END', fn: fireTCEnd },
    { label: 'TC_RESULT', fn: () => fireTCResult('搜索结果...') },
    { label: 'REASONING_START', fn: fireReasoningStart },
    { label: 'REASONING_CONTENT', fn: () => fireReasoningContent('第二段思考...') },
    { label: 'REASONING_END', fn: fireReasoningEnd },
    { label: 'TEXT_START', fn: fireTextStart },
    { label: 'TEXT_CONTENT', fn: () => fireTextContent('最终回复') },
    { label: 'RUN_FINISHED', fn: fireRunFinished },
  ],
  '并行 TC + 交错 Reasoning': [
    { label: 'RUN_STARTED', fn: fireRunStarted },
    { label: 'REASONING_START', fn: fireReasoningStart },
    { label: 'REASONING_CONTENT', fn: () => fireReasoningContent('思考...') },
    { label: 'TC_START(fn1)', fn: () => fireTCStart('fn1') },
    { label: 'TC_START(fn2)', fn: () => fireTCStart('fn2') },
    {
      label: 'TC_END(tc-1)',
      fn: () => fire({ type: 'TOOL_CALL_END', toolCallId: 'tc-1' }),
    },
    { label: 'REASONING_START', fn: fireReasoningStart },
    { label: 'REASONING_CONTENT', fn: () => fireReasoningContent('并行TC后的思考') },
    {
      label: 'TC_END(tc-2)',
      fn: () => fire({ type: 'TOOL_CALL_END', toolCallId: 'tc-2' }),
    },
    { label: 'TEXT_CONTENT', fn: () => fireTextContent('结果') },
    { label: 'RUN_FINISHED', fn: fireRunFinished },
  ],
  'Reasoning 蓝点不变绿（bug 复现）': [
    { label: 'RUN_STARTED', fn: fireRunStarted },
    { label: 'REASONING_START', fn: fireReasoningStart },
    { label: 'REASONING_CONTENT', fn: () => fireReasoningContent('思考中...') },
    { label: 'TC_START', fn: () => fireTCStart('tool1') },
    { label: 'TC_ARGS', fn: () => fireTCArgs('{}') },
    { label: 'TC_END', fn: fireTCEnd },
    { label: 'TC_RESULT', fn: () => fireTCResult('done') },
    { label: 'REASONING_START', fn: fireReasoningStart },
    { label: 'REASONING_CONTENT', fn: () => fireReasoningContent('又在思考...') },
    { label: 'TEXT_CONTENT', fn: () => fireTextContent('最终回复') },
    { label: 'RUN_FINISHED', fn: fireRunFinished },
  ],
}

function selectPreset(name: string) {
  reset()
  currentPreset.value = name
  presetStep.value = 0
}

function stepPreset() {
  if (!currentPreset.value) return
  const steps = presets[currentPreset.value]
  if (!steps || presetStep.value >= steps.length) return
  const step = steps[presetStep.value]
  if (step) step.fn()
  presetStep.value++
}

function autoPlay() {
  if (!currentPreset.value) return
  if (isAutoPlaying.value) {
    stopAutoPlay()
    return
  }
  isAutoPlaying.value = true
  runNextStep()
}

function runNextStep() {
  if (!currentPreset.value || !isAutoPlaying.value) return
  const steps = presets[currentPreset.value]
  if (!steps || presetStep.value >= steps.length) {
    stopAutoPlay()
    return
  }
  const step = steps[presetStep.value]
  if (step) step.fn()
  presetStep.value++
  if (presetStep.value < steps.length) {
    autoPlayTimer = setTimeout(runNextStep, autoPlaySpeed.value)
  } else {
    stopAutoPlay()
  }
}

function stopAutoPlay() {
  isAutoPlaying.value = false
  if (autoPlayTimer) {
    clearTimeout(autoPlayTimer)
    autoPlayTimer = null
  }
}

onMounted(() => {
  const params = new URLSearchParams(window.location.search)
  const presetParam = params.get('preset')
  const presetAliases: Record<string, string> = {
    todo: 'update_plan friendly UI（流式输入）',
    'todo-empty': 'update_plan friendly UI（空计划项）',
    exec: 'exec_command friendly UI（流式命令）',
    read: 'Read friendly UI（流式读取）',
    'read-multi': 'Read friendly UI（多文件读取）',
    write: 'Write friendly UI（流式写入）',
    'write-multi': 'Write friendly UI（多文件写入）',
    edit: 'Edit friendly UI（流式编辑）',
    'edit-multi': 'Edit friendly UI（多文件编辑）',
    grep: 'Grep friendly UI（流式搜索）',
    glob: 'Glob friendly UI（流式查找文件）',
    ls: 'LS friendly UI（流式列目录）',
    webfetch: 'WebFetch friendly UI（后端 favicon + 标题）',
    'web-fetch': 'WebFetch friendly UI（后端 favicon + 标题）',
    'webfetch-meta': 'WebFetch friendly UI（后端 favicon + 标题）',
    'webfetch-fallback': 'WebFetch friendly UI（无后端元数据 → DDG + H1 保底）',
    websearch: 'WebSearch friendly UI（搜索结果列表）',
    'retry-start': '开头请求失败后重试恢复',
    'retry-after-tool': '工具之后请求失败后重试恢复',
    'web-search': 'WebSearch friendly UI（搜索结果列表）',
  }
  const presetName = presetParam ? (presetAliases[presetParam] ?? presetParam) : null

  if (presetName && presets[presetName]) {
    selectPreset(presetName)
    if (params.get('autoplay') === '1') {
      nextTick(autoPlay)
    }
  }
})

onBeforeUnmount(() => {
  stopAutoPlay()
  if (cacheClearStatusTimer) clearTimeout(cacheClearStatusTimer)
})

// ---------------------------------------------------------------------------
// State inspector
// ---------------------------------------------------------------------------

const handlerState = computed(() => handler.state)

const messages = computed(() => groupFriendlyToolCallMessages(messagesMap.value[CONV_ID] || []))

const messagesDebugInfo = computed(() =>
  messages.value.map((m) => ({
    id: m.id,
    role: m.role,
    status: m.status,
    reasoningStatus: m.reasoningStatus,
    hasContent: !!m.content?.trim(),
    hasReasoning: !!m.reasoning_content?.trim(),
    toolCalls: m.tool_calls?.map((tc) => ({ id: tc.id, name: tc.name, status: tc.status })),
  }))
)

// Single-step button definitions for the template
const singleStepButtons = [
  { label: 'RUN_START', fn: fireRunStarted },
  { label: 'REASON_S', fn: fireReasoningStart },
  { label: 'REASON_C', fn: () => fireReasoningContent() },
  { label: 'REASON_E', fn: fireReasoningEnd },
  { label: 'TEXT_S', fn: fireTextStart },
  { label: 'TEXT_C', fn: () => fireTextContent() },
  { label: 'TC_START', fn: () => fireTCStart() },
  { label: 'TC_ARGS', fn: () => fireTCArgs() },
  { label: 'TC_END', fn: fireTCEnd },
  { label: 'TC_RESULT', fn: () => fireTCResult() },
  { label: 'RUN_FIN', fn: fireRunFinished },
  { label: 'RUN_ERR', fn: () => fireRunError() },
]
</script>

<template>
  <div class="h-screen flex flex-col bg-gray-50 dark:bg-gray-900 text-sm">
    <!-- Top bar -->
    <div
      class="flex items-center gap-3 px-4 py-2 border-b border-gray-200 dark:border-gray-700 bg-white dark:bg-gray-800"
    >
      <span class="font-semibold text-gray-700 dark:text-gray-200">AG-UI Stream Debug</span>
      <button
        class="px-3 py-1 rounded bg-gray-200 dark:bg-gray-600 hover:bg-gray-300 dark:hover:bg-gray-500 text-gray-700 dark:text-gray-200"
        @click="reset"
      >
        Reset
      </button>
      <button
        class="px-3 py-1 rounded bg-gray-200 dark:bg-gray-600 hover:bg-gray-300 dark:hover:bg-gray-500 text-gray-700 dark:text-gray-200"
        @click="clearDebugIconCache"
      >
        Clear Icon Cache
      </button>
      <span v-if="cacheClearStatus" class="text-xs text-gray-500 dark:text-gray-400">
        {{ cacheClearStatus }}
      </span>
      <button
        class="px-3 py-1 rounded bg-blue-500 hover:bg-blue-600 text-white disabled:opacity-40"
        :disabled="!currentPreset || presetStep >= (presets[currentPreset]?.length ?? 0)"
        @click="stepPreset"
      >
        Step
      </button>
      <button
        class="px-3 py-1 rounded text-white"
        :class="isAutoPlaying ? 'bg-red-500 hover:bg-red-600' : 'bg-green-500 hover:bg-green-600'"
        :disabled="!currentPreset"
        @click="autoPlay"
      >
        {{ isAutoPlaying ? 'Stop' : 'Auto-play ▶' }}
      </button>
      <label class="flex items-center gap-2 ml-4 text-gray-600 dark:text-gray-300">
        速度:
        <input
          v-model.number="autoPlaySpeed"
          type="range"
          min="100"
          max="2000"
          step="100"
          class="w-24"
        />
        <span class="w-14 text-right tabular-nums">{{ autoPlaySpeed }}ms</span>
      </label>
      <span v-if="currentPreset" class="ml-auto text-xs text-gray-500 dark:text-gray-400">
        {{ currentPreset }} — step {{ presetStep }}/{{ presets[currentPreset]?.length ?? 0 }}
      </span>
    </div>

    <!-- Three-column layout -->
    <div class="flex-1 grid grid-cols-[280px_1fr_320px] min-h-0">
      <!-- Left: Event control panel -->
      <div
        class="border-r border-gray-200 dark:border-gray-700 overflow-y-auto p-3 space-y-4 bg-white dark:bg-gray-800"
      >
        <!-- Presets -->
        <section>
          <h3 class="text-xs font-semibold text-gray-500 dark:text-gray-400 uppercase mb-2">
            预设序列
          </h3>
          <div class="space-y-1">
            <button
              v-for="(steps, name) in presets"
              :key="name"
              class="w-full text-left px-2 py-1.5 rounded text-xs"
              :class="
                currentPreset === name
                  ? 'bg-blue-100 dark:bg-blue-900 text-blue-700 dark:text-blue-300'
                  : 'hover:bg-gray-100 dark:hover:bg-gray-700 text-gray-700 dark:text-gray-300'
              "
              @click="selectPreset(name as string)"
            >
              {{ name }}
              <span class="text-gray-400 dark:text-gray-500 ml-1">({{ steps.length }})</span>
            </button>
          </div>
        </section>

        <!-- Preset steps detail -->
        <section v-if="currentPreset && presets[currentPreset]">
          <h3 class="text-xs font-semibold text-gray-500 dark:text-gray-400 uppercase mb-2">
            预设步骤
          </h3>
          <div class="space-y-0.5">
            <div
              v-for="(step, i) in presets[currentPreset]"
              :key="i"
              class="flex items-center gap-1 px-2 py-0.5 rounded text-xs font-mono"
              :class="{
                'bg-green-100 dark:bg-green-900/40 text-green-700 dark:text-green-300':
                  i < presetStep,
                'bg-blue-100 dark:bg-blue-900/40 text-blue-700 dark:text-blue-300 font-semibold':
                  i === presetStep,
                'text-gray-500 dark:text-gray-400': i > presetStep,
              }"
            >
              <span class="w-5 text-right">{{ i + 1 }}.</span>
              {{ step.label }}
              <span v-if="i < presetStep" class="ml-auto text-green-500">✓</span>
              <span v-else-if="i === presetStep" class="ml-auto text-blue-500">→</span>
            </div>
          </div>
        </section>

        <!-- Single-step events -->
        <section>
          <h3 class="text-xs font-semibold text-gray-500 dark:text-gray-400 uppercase mb-2">
            单步事件
          </h3>
          <div class="grid grid-cols-2 gap-1">
            <button
              v-for="btn in singleStepButtons"
              :key="btn.label"
              class="px-2 py-1 rounded text-xs font-mono bg-gray-100 dark:bg-gray-700 hover:bg-gray-200 dark:hover:bg-gray-600 text-gray-700 dark:text-gray-300"
              @click="btn.fn()"
            >
              {{ btn.label }}
            </button>
          </div>
        </section>

        <!-- Event log -->
        <section>
          <h3 class="text-xs font-semibold text-gray-500 dark:text-gray-400 uppercase mb-2">
            事件日志 ({{ eventLog.length }})
          </h3>
          <div class="space-y-0.5 max-h-60 overflow-y-auto">
            <div
              v-for="log in eventLog"
              :key="log.idx"
              class="text-xs font-mono text-gray-600 dark:text-gray-400 truncate"
              :title="JSON.stringify(log.raw, null, 2)"
            >
              #{{ log.idx }} {{ log.type }}
            </div>
          </div>
        </section>
      </div>

      <!-- Center: Message rendering -->
      <div ref="messageListRef" class="overflow-y-auto p-4 space-y-3 bg-gray-50 dark:bg-gray-900">
        <div
          v-if="messages.length === 0"
          class="flex items-center justify-center h-full text-gray-400 dark:text-gray-500"
        >
          选择预设或使用单步事件开始调试
        </div>
        <MessageBubble v-for="msg in messages" :key="msg.id" :message="msg" :is-new="false" />
      </div>

      <!-- Right: State inspector -->
      <div
        class="border-l border-gray-200 dark:border-gray-700 overflow-y-auto p-3 space-y-4 bg-white dark:bg-gray-800"
      >
        <section>
          <h3 class="text-xs font-semibold text-gray-500 dark:text-gray-400 uppercase mb-2">
            Handler State
          </h3>
          <pre
            class="text-xs font-mono bg-gray-100 dark:bg-gray-700 p-2 rounded whitespace-pre-wrap break-all text-gray-700 dark:text-gray-300"
            >{{ JSON.stringify(handlerState, null, 2) }}</pre
          >
        </section>

        <section>
          <h3 class="text-xs font-semibold text-gray-500 dark:text-gray-400 uppercase mb-2">
            Messages ({{ messages.length }})
          </h3>
          <div class="space-y-2">
            <div
              v-for="info in messagesDebugInfo"
              :key="info.id"
              class="text-xs font-mono bg-gray-100 dark:bg-gray-700 p-2 rounded"
            >
              <pre class="whitespace-pre-wrap break-all text-gray-700 dark:text-gray-300">{{
                JSON.stringify(info, null, 2)
              }}</pre>
            </div>
          </div>
        </section>
      </div>
    </div>
  </div>
</template>
