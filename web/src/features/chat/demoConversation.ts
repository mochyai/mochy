import { t } from '@/shared/i18n'
import { getDemoMarkdown } from './demoContent'
import { DEMO_CONVERSATION_ID } from '@/shared/utils/conversationId'
import type { Conversation, Message, ToolCallState } from './types'

const createDemoToolCalls = (): ToolCallState[] => [
  {
    id: 'demo-tool-todo',
    name: 'update_plan',
    args: {
      todos: [
        { content: t('session.demo.todo1'), status: 'completed' },
        { content: t('session.demo.todo2'), status: 'completed' },
        { content: t('session.demo.todo3'), status: 'in_progress' },
      ],
    },
    status: 'done',
    result: t('session.demo.planUpdated'),
  },
  {
    id: 'demo-tool-exec',
    name: 'exec_command',
    args: {
      cmd: 'bun run test -- src/components/chat/toolCallFriendly.test.ts',
      workdir: '/workspace/eino-flow-ui',
    },
    status: 'done',
    result:
      'Wall time: 2.4180 seconds\nProcess exited with code 0\nOutput:\nsrc/components/chat/toolCallFriendly.test.ts passed\nsrc/components/chat/MessageBubble.layout.test.ts passed\n7 tests passed\n',
  },
  {
    id: 'demo-tool-read',
    name: 'Read',
    args: {
      file_path: '/workspace/src/components/chat/toolCallFriendly.ts',
      offset: 120,
      limit: 4,
    },
    status: 'done',
    result: JSON.stringify({
      type: 'text',
      file_path: '/workspace/src/components/chat/toolCallFriendly.ts',
      content:
        '120\tfunction normalizeGrepMode(value: string): FriendlyGrepMode {\n' +
        "121\t  if (value === 'content' || value === 'count') return value\n" +
        "122\t  return 'files_with_matches'\n" +
        '123\t}',
      num_lines: 4,
      start_line: 120,
      total_lines: 389,
    }),
  },
  {
    id: 'demo-tool-write',
    name: 'Write',
    args: {
      file_path: '/workspace/src/components/chat/ToolCallWriteView.vue',
      content:
        '<script setup lang="ts">\n' +
        "import type { FriendlyWriteView } from './toolCallFriendly'\n" +
        '</script>\n',
    },
    status: 'done',
    result: 'Created ToolCallWriteView.vue',
  },
  {
    id: 'demo-tool-edit',
    name: 'Edit',
    args: {
      file_path: '/workspace/src/components/chat/ToolCallBubble.vue',
      line_number: 246,
      old_string: '<Search v-else class="h-3 w-3 shrink-0 text-primary" />',
      new_string: '<PencilLine v-else class="h-3 w-3 shrink-0 text-primary" />',
    },
    status: 'done',
    result: 'Applied 1 edit to ToolCallBubble.vue',
  },
  {
    id: 'demo-tool-multiedit',
    name: 'MultiEdit',
    args: {
      file_path: '/workspace/src/components/chat/MessageBubble.vue',
      edits: [
        {
          line_number: 72,
          old_string: 'const readView = computed(() => null)',
          new_string:
            'const readView = computed(() => null)\nconst editView = computed(() => null)',
        },
        {
          line_number: 246,
          old_string: '<Search v-else />',
          new_string: '<PencilLine v-else />',
          replace_all: true,
        },
      ],
    },
    status: 'done',
    result: 'Applied 2 edits to MessageBubble.vue',
  },
  {
    id: 'demo-tool-grep',
    name: 'Grep',
    args: {
      pattern: 'friendlyView',
      path: 'src/components/chat',
      glob: '*.{ts,vue}',
      output_mode: 'content',
      context: 2,
      head_limit: 20,
    },
    status: 'done',
    result:
      'src/components/chat/ToolCallBubble.vue-52-const parsedArgs = computed(() => parseToolPayload(props.toolCall.args))\n' +
      'src/components/chat/ToolCallBubble.vue:54:const friendlyView = computed(() =>\n' +
      'src/components/chat/ToolCallBubble.vue-55-  buildFriendlyToolView(props.toolCall.name, parsedArgs.value, parsedResult.value)\n' +
      '--\n' +
      'src/components/chat/toolCallFriendly.ts:1296:export function buildFriendlyToolView(\n' +
      'src/components/chat/toolCallFriendly.ts-1304-  if (isTodoWriteTool(toolName)) {',
  },
  {
    id: 'demo-tool-glob',
    name: 'Glob',
    args: {
      pattern: 'src/components/chat/**/*.vue',
      path: '/workspace',
    },
    status: 'done',
    result: JSON.stringify({
      files: [
        'src/components/chat/ToolCallBubble.vue',
        'src/components/chat/ToolCallGrepView.vue',
        'src/components/chat/ToolCallGlobView.vue',
      ],
      numFiles: 3,
    }),
  },
  {
    id: 'demo-tool-ls',
    name: 'LS',
    args: {
      path: '/workspace/src/components/chat',
      ignore: ['node_modules', 'dist'],
    },
    status: 'done',
    result: JSON.stringify({
      entries: [
        { name: 'messageBubble', path: 'messageBubble/', type: 'directory' },
        { name: 'ToolCallBubble.vue', path: 'ToolCallBubble.vue', type: 'file' },
        { name: 'ToolCallWebFetchView.vue', path: 'ToolCallWebFetchView.vue', type: 'file' },
      ],
      entryCount: 3,
    }),
  },
  {
    id: 'demo-tool-webfetch',
    name: 'WebFetch',
    args: {
      url: 'https://www.cloudwego.io/docs/eino/',
    },
    status: 'done',
    result:
      'Eino is a Go framework for building LLM applications, with composable components and graph orchestration.',
    meta: {
      webFetch: {
        title: 'CloudWeGo Eino',
        url: 'https://www.cloudwego.io/docs/eino/',
        host: 'www.cloudwego.io',
        favicon: 'https://www.cloudwego.io/favicons/favicon-16x16.png',
      },
    },
  },
  {
    id: 'demo-tool-websearch',
    name: 'WebSearch',
    args: {
      query: 'Eino framework docs',
      allowed_domains: ['cloudwego.io'],
    },
    status: 'done',
    result:
      'Web search results for query: "Eino framework docs"\n\n' +
      'Links: [{"title":"Eino overview","url":"https://www.cloudwego.io/docs/eino/","snippet":"Eino is a Go framework for building LLM applications."},{"title":"Eino quick start","url":"https://www.cloudwego.io/docs/eino/getting_started/quick_start/","snippet":"Build your first Eino graph and run it locally."}]\n\n' +
      'REMINDER: You MUST include the sources above in your response to the user using markdown hyperlinks.',
  },
]

export const createLocalDemoConversations = (): Conversation[] => [
  {
    id: DEMO_CONVERSATION_ID,
    title: t('session.demo.title'),
    updatedAt: Date.now() - 500,
    unreadCount: 0,
    avatars: [{ type: 'model', id: 'Claude-3.5-Sonnet' }],
  },
]

export const createLocalDemoMessages = (): Record<string, Message[]> => {
  const now = Date.now()
  const toolCalls = createDemoToolCalls()
  return {
    [DEMO_CONVERSATION_ID]: [
      {
        id: 'demo-user-1',
        conversationId: DEMO_CONVERSATION_ID,
        role: 'user',
        content: t('session.demo.userPrompt'),
        timestamp: now - 30000,
        status: 'sent',
      },
      ...toolCalls.map<Message>((toolCall, index) => ({
        id: `demo-tool-message-${toolCall.id}`,
        conversationId: DEMO_CONVERSATION_ID,
        role: 'assistant',
        content: '',
        ...(index === 0
          ? {
              reasoning_content: t('session.demo.reasoning'),
              reasoningStatus: 'done' as const,
            }
          : {}),
        timestamp: now - (29000 - index),
        status: 'sent',
        model: 'Claude-3.5-Sonnet',
        tool_calls: [{ ...toolCall }],
      })),
      {
        id: 'demo-assistant-1',
        conversationId: DEMO_CONVERSATION_ID,
        role: 'assistant',
        content: getDemoMarkdown(),
        timestamp: now - 28000,
        status: 'sent',
        model: 'Claude-3.5-Sonnet',
      },
    ],
  }
}

/**
 * Refreshes the built-in local demo conversation's title and message copy in place
 * after a live locale switch so neither sidebar nor open demo thread stays frozen.
 */
export const syncLocalDemoLocale = (
  conversations: Conversation[],
  messagesMap: Record<string, Message[]>
): void => {
  const demo = conversations.find((c) => c.id === DEMO_CONVERSATION_ID)
  if (demo) demo.title = t('session.demo.title')
  const list = messagesMap[DEMO_CONVERSATION_ID]
  if (!list?.length) return
  const fresh = createLocalDemoMessages()[DEMO_CONVERSATION_ID] ?? []
  const byId = new Map(fresh.map((m) => [m.id, m]))
  for (const msg of list) {
    const next = byId.get(msg.id)
    if (!next) continue
    msg.content = next.content
    if (next.reasoning_content !== undefined) msg.reasoning_content = next.reasoning_content
    if (next.tool_calls && msg.tool_calls) msg.tool_calls = next.tool_calls
  }
}
