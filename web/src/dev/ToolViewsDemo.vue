<script setup lang="ts">
import { computed, onBeforeUnmount, provide, ref, watch } from 'vue'
import ToolCallBubble from '@/components/chat/toolCall/ToolCallBubble.vue'
import type { ToolAutoDetails } from '@/components/chat/toolCall/useToolAutoDisclosure'
import {
  backgroundTasksKey,
  type BackgroundTask,
} from '@/features/chat/composables/backgroundTasks'
import type { ToolCallState } from '@/features/chat/types'
import { createUnifiedFileDemoGroups } from './toolViewsUnifiedFileDemos'

interface DemoCase {
  title: string
  toolCall: ToolCallState
}
interface DemoGroup {
  tool: string
  // File tools render their details only under the chat's auto-disclosure.
  autoDetails?: ToolAutoDetails
  cases: DemoCase[]
}
interface DemoSection {
  title: string
  groups: DemoGroup[]
}

const originalDark = document.documentElement.classList.contains('dark')
const dark = ref(originalDark)
watch(dark, (value) => document.documentElement.classList.toggle('dark', value))
onBeforeUnmount(() => document.documentElement.classList.toggle('dark', originalDark))
const expandDetails = ref(true)

let nextId = 0
// A small screenshot-like image for the Read image case.
const demoScreenshot = `data:image/svg+xml;utf8,${encodeURIComponent(
  '<svg xmlns="http://www.w3.org/2000/svg" width="320" height="180"><rect width="320" height="180" fill="#e5e7eb"/><rect x="60" y="45" width="200" height="90" rx="8" fill="#fff" stroke="#9ca3af"/><text x="160" y="85" font-family="sans-serif" font-size="12" text-anchor="middle" fill="#111827">launch options error</text><rect x="210" y="105" width="40" height="18" rx="4" fill="#2563eb"/></svg>'
)}`

function call(
  name: string,
  args: ToolCallState['args'],
  result?: unknown,
  meta?: ToolCallState['meta']
): ToolCallState {
  return {
    id: `demo-${nextId++}`,
    name,
    args,
    status: result === undefined ? 'running' : 'done',
    ...(result === undefined
      ? {}
      : { result: typeof result === 'string' ? result : JSON.stringify(result) }),
    ...(meta ? { meta } : {}),
  }
}
const failure = (error: string) => ({ error })

const machine = (id: string, meta: Record<string, string>, workDir = '/Users/me') => ({
  ID: id,
  Kind: 'user_machine',
  WorkDir: workDir,
  Meta: meta,
})
const container = (id: string, image: string) => ({
  ID: id,
  Kind: 'container',
  WorkDir: '/workspace',
  Meta: { image },
})

const cloudTree = [
  'space:/',
  '├── docs/',
  '│   ├── drafts/',
  '│   │   └── v1.md  (812 B)',
  '│   └── plan.md  (2.4 KB)',
  '├── photos/',
  '│   └── trip.png  (3.1 MB)',
  '└── notes.txt  (128 B)',
  '',
  '4 files, 3.1 MB total',
].join('\n')
const skillDocument = [
  '<skill_content name="pdf">',
  '# PDF',
  '填写 PDF 表单前先读 reference.md。',
  '',
  'Skill directory: /skills/pdf',
  'Relative paths in this skill are relative to the skill directory.',
  '',
  '<skill_resources>',
  '  <file>scripts/fill_form.py</file>',
  '  <file>scripts/extract.py</file>',
  '  <file>reference.md</file>',
  '</skill_resources>',
  '</skill_content>',
].join('\n')
const taskId = '7c9e6679-7425-40de-944b-e07fc1f90ae7'

const sessionId = '3f2a9b1c-58d4-4e1a-9c07-2b6d1e4f8a90'
const readSource = [
  '12\texport function formatBytes(bytes: number): string {',
  '13\t  if (bytes < 1024) return `${bytes} B`',
  '14\t  const units = ["KB", "MB", "GB"]',
  '15\t  let value = bytes / 1024',
  '16\t  let unit = 0',
  '17\t  while (value >= 1024 && unit < units.length - 1) {',
  '18\t    value /= 1024',
  '19\t    unit++',
  '20\t  }',
  '21\t  return `${value.toFixed(1)} ${units[unit]}`',
  '22\t}',
].join('\n')
const writeContent = [
  '# 部署说明',
  '',
  '1. `pnpm install`',
  '2. `pnpm build`',
  '3. 把 `dist/` 上传到 CDN',
].join('\n')

// The server's exec layout: wall time, exit or session line, then the output.
const execResult = (code: number, output: string) =>
  `Wall time: 0.4000 seconds\nProcess exited with code ${code}\nOutput:\n${output}`
const sessionResult = (output: string) =>
  `Wall time: 10.0000 seconds\nProcess running with session ID ${sessionId}\nOutput:\n${output}`

const commandGroups: DemoGroup[] = [
  {
    tool: 'exec_command',
    cases: [
      {
        title: '运行中',
        toolCall: call('exec_command', { cmd: 'pnpm vitest run src/utils', description: '跑单测' }),
      },
      {
        title: '成功',
        toolCall: call(
          'exec_command',
          { cmd: 'git status --short', description: '看工作区改动' },
          execResult(0, ' M src/utils/format.ts\n?? docs/deploy.md')
        ),
      },
      {
        title: '非零退出',
        toolCall: call(
          'exec_command',
          { cmd: 'pnpm tsc --noEmit', description: '类型检查' },
          execResult(
            2,
            "src/utils/format.ts(14,9): error TS2322: Type 'string' is not assignable to type 'number'."
          )
        ),
      },
      {
        title: '失败',
        toolCall: call('exec_command', { cmd: 'ls' }, failure('sandbox unavailable')),
      },
    ],
  },
  {
    tool: 'write_stdin',
    cases: [
      {
        title: '输入并回车',
        toolCall: call(
          'write_stdin',
          { session_id: sessionId, chars: 'y\n' },
          sessionResult('Installing dependencies...\nDone in 3.2s')
        ),
      },
      {
        title: '只看输出',
        toolCall: call(
          'write_stdin',
          { session_id: sessionId, chars: '' },
          sessionResult('[vite] page reload src/App.vue')
        ),
      },
      {
        title: 'Ctrl-C 后退出',
        toolCall: call(
          'write_stdin',
          { session_id: sessionId, chars: '\u0003' },
          execResult(130, '^C')
        ),
      },
    ],
  },
]

const fileGroups: DemoGroup[] = [
  {
    tool: 'Read',
    autoDetails: 'collapsed',
    cases: [
      { title: '读取中', toolCall: call('Read', { file_path: '/workspace/src/utils/format.ts' }) },
      {
        title: '读取一段',
        toolCall: call(
          'Read',
          { file_path: '/workspace/src/utils/format.ts', offset: 12, limit: 11 },
          {
            type: 'text',
            file_path: '/workspace/src/utils/format.ts',
            content: readSource,
            num_lines: 11,
            start_line: 12,
            total_lines: 86,
          }
        ),
      },
      {
        title: '文件没变',
        toolCall: call(
          'Read',
          { file_path: '/workspace/src/utils/format.ts' },
          {
            type: 'file_unchanged',
            file_path: '/workspace/src/utils/format.ts',
            content: 'File unchanged since last read.',
          }
        ),
      },
      {
        title: '读取图片',
        toolCall: {
          ...call(
            'Read',
            { file_path: '/tmp/screenshot.png' },
            'Read image: /tmp/screenshot.png (2560x1440, 1.3MB)\n[Image: original 2560x1440, displayed at 2000x1125. Multiply coordinates by 1.28 to map to original image.]'
          ),
          images: [demoScreenshot],
        },
      },
    ],
  },
  {
    tool: 'Write',
    autoDetails: 'collapsed',
    cases: [
      {
        title: '写入中',
        toolCall: call('Write', {
          file_path: '/workspace/docs/deploy.md',
          content: writeContent.slice(0, 24),
        }),
      },
      {
        title: '已写入',
        toolCall: call(
          'Write',
          { file_path: '/workspace/docs/deploy.md', content: writeContent },
          'File created successfully at: /workspace/docs/deploy.md'
        ),
      },
    ],
  },
  {
    tool: 'Edit / MultiEdit',
    autoDetails: 'collapsed',
    cases: [
      {
        title: '单处替换',
        toolCall: call(
          'Edit',
          {
            file_path: '/workspace/src/utils/format.ts',
            old_string: '  return `${value.toFixed(1)} ${units[unit]}`',
            new_string: '  return `${value.toFixed(value < 10 ? 1 : 0)} ${units[unit]}`',
          },
          'The file /workspace/src/utils/format.ts has been updated.'
        ),
      },
      {
        title: '多处修改',
        toolCall: call(
          'MultiEdit',
          {
            file_path: '/workspace/src/App.vue',
            edits: [
              { old_string: "import Foo from './Foo.vue'", new_string: '' },
              {
                old_string: '<Foo />',
                new_string: '<Header />\n<RouterView />',
                replace_all: true,
              },
            ],
          },
          'Applied 2 edits to /workspace/src/App.vue'
        ),
      },
    ],
  },
]

const searchGroups: DemoGroup[] = [
  {
    tool: 'Grep',
    cases: [
      { title: '搜索中', toolCall: call('Grep', { pattern: 'formatBytes', path: 'src' }) },
      {
        title: '匹配的文件',
        toolCall: call(
          'Grep',
          { pattern: 'formatBytes', path: 'src', type: 'ts' },
          'Found 3 files\nsrc/utils/format.ts\nsrc/components/FileRow.vue\nsrc/pages/Cloud.vue'
        ),
      },
      {
        title: '匹配内容（带上下文）',
        toolCall: call(
          'Grep',
          { pattern: 'TODO', path: 'src', output_mode: 'content', '-n': true, '-C': 1, '-i': true },
          [
            'src/api/client.ts-41-  const res = await fetch(url)',
            'src/api/client.ts:42:  // TODO: retry on 502',
            'src/api/client.ts-43-  return res.json()',
            'src/App.vue-8-<template>',
            'src/App.vue:9:  <!-- todo: dark mode toggle -->',
            'src/App.vue-10-  <RouterView />',
          ].join('\n')
        ),
      },
      {
        title: '计数',
        toolCall: call(
          'Grep',
          { pattern: 'console\\.log', output_mode: 'count' },
          'src/main.ts:2\nsrc/api/client.ts:5\n\nFound 7 total occurrences across 2 files.'
        ),
      },
      {
        title: '没有匹配',
        toolCall: call('Grep', { pattern: 'deprecatedApi' }, 'No files found'),
      },
    ],
  },
  {
    tool: 'Glob',
    cases: [
      { title: '查找中', toolCall: call('Glob', { pattern: '**/*.vue' }) },
      {
        title: '找到文件',
        toolCall: call(
          'Glob',
          { pattern: '**/*.vue', path: 'src/pages' },
          {
            filenames: ['src/pages/Home.vue', 'src/pages/Cloud.vue', 'src/pages/Settings.vue'],
            numFiles: 3,
          }
        ),
      },
      {
        title: '没有匹配',
        toolCall: call('Glob', { pattern: '**/*.svelte' }, 'No files found'),
      },
    ],
  },
  {
    tool: 'LS',
    cases: [
      {
        title: '目录树',
        toolCall: call(
          'LS',
          { path: '/workspace/src', ignore: ['node_modules'] },
          [
            '- /workspace/src/',
            '  - api/',
            '    - client.ts',
            '  - pages/',
            '    - Home.vue',
            '    - Cloud.vue',
            '  - App.vue',
            '  - main.ts',
          ].join('\n')
        ),
      },
      {
        title: '空目录',
        toolCall: call('LS', { path: '/workspace/tmp' }, { entries: [], count: 0 }),
      },
    ],
  },
]

const webGroups: DemoGroup[] = [
  {
    tool: 'WebSearch',
    cases: [
      { title: '搜索中', toolCall: call('WebSearch', { query: 'vue 3.5 useTemplateRef' }) },
      {
        title: '搜索结果',
        toolCall: call(
          'WebSearch',
          { query: 'vue 3.5 useTemplateRef', allowed_domains: ['vuejs.org', 'github.com'] },
          {
            query: 'vue 3.5 useTemplateRef',
            results: [
              {
                title: 'Template Refs | Vue.js',
                url: 'https://vuejs.org/guide/essentials/template-refs.html',
                snippet:
                  'In Vue 3.5+, use the useTemplateRef() helper to obtain a ref to an element.',
              },
              {
                title: 'Announcing Vue 3.5',
                url: 'https://blog.vuejs.org/posts/vue-3-5',
                snippet: 'Reactive props destructure, useTemplateRef, useId and more.',
              },
            ],
          }
        ),
      },
      {
        title: '没有结果',
        toolCall: call(
          'WebSearch',
          { query: 'eino-flow-ui 不存在的词' },
          { query: 'eino-flow-ui 不存在的词', results: [], count: 0 }
        ),
      },
    ],
  },
  {
    tool: 'WebFetch',
    cases: [
      {
        title: '访问中',
        toolCall: call('WebFetch', {
          url: 'https://vuejs.org/guide/essentials/template-refs.html',
        }),
      },
      {
        title: '已读取',
        toolCall: call(
          'WebFetch',
          {
            url: 'https://vuejs.org/guide/essentials/template-refs.html',
            prompt: 'useTemplateRef 怎么用',
          },
          {
            content:
              '# Template Refs\n\nWhile Vue’s declarative rendering model abstracts away most of the direct DOM operations, there may still be cases where we need direct access to the underlying DOM elements. To achieve this, we can use the special ref attribute. In Vue 3.5+, call useTemplateRef() with a matching string key.',
          },
          { webFetch: { title: 'Template Refs | Vue.js', host: 'vuejs.org' } }
        ),
      },
      {
        title: '没有正文',
        toolCall: call('WebFetch', { url: 'https://example.com/empty' }, { content: '' }),
      },
    ],
  },
]

const otherGroups: DemoGroup[] = [
  {
    tool: 'update_plan',
    cases: [
      {
        title: '任务列表',
        toolCall: call(
          'update_plan',
          {
            todos: [
              { id: '1', content: '读现有的格式化函数', status: 'completed' },
              { id: '2', content: '改成按数量级取精度', status: 'in_progress' },
              { id: '3', content: '补单测', status: 'pending' },
            ],
          },
          'Todos have been modified successfully.'
        ),
      },
    ],
  },
  {
    tool: 'cloud_pull',
    cases: [
      {
        title: '拉取中',
        toolCall: call('cloud_pull', { path: 'docs/' }, undefined, {
          progress: { done: 3, total: 8, bytes: 1_200_000, total_bytes: 3_400_000 },
        }),
      },
      {
        title: '已拉取',
        toolCall: call(
          'cloud_pull',
          { path: 'docs/' },
          {
            dest: '/cloud',
            new: 2,
            updated: 1,
            unchanged: 4,
            errors: 0,
            details: '/cloud/docs/plan.md\n/cloud/docs/drafts/v1.md\n/cloud/docs/readme.md',
          }
        ),
      },
      {
        title: '云端为空',
        toolCall: call('cloud_pull', {}, { dest: '/cloud', new: 0, updated: 0, unchanged: 0 }),
      },
    ],
  },
  {
    tool: 'cloud_push',
    cases: [
      {
        title: '推送中',
        toolCall: call('cloud_push', { path: '/workspace/dist' }, undefined, {
          progress: { done: 12, total: 20, bytes: 5_600_000, total_bytes: 7_000_000 },
        }),
      },
      {
        title: '已推送',
        toolCall: call(
          'cloud_push',
          { path: '/cloud/docs/plan.md' },
          { cloud_path: 'docs/plan.md', new: 0, updated: 1, unchanged: 0, errors: 0 }
        ),
      },
    ],
  },
  {
    tool: 'AskUserQuestion',
    cases: [
      {
        title: '已作答',
        toolCall: call(
          'AskUserQuestion',
          {
            questions: [
              {
                question: '数据库用哪个？',
                header: '数据库',
                multiSelect: false,
                options: [
                  { label: 'Postgres', description: '团队已有运维经验' },
                  { label: 'MySQL', description: '另一个项目在用' },
                ],
              },
            ],
          },
          'User has answered your questions: "数据库用哪个？"="Postgres".',
          { askUser: { status: 'answered', answers: [{ selected: ['Postgres'] }] } }
        ),
      },
      {
        title: '无人作答，已超时',
        toolCall: call(
          'AskUserQuestion',
          {
            questions: [
              {
                question: '要顺手升级依赖吗？',
                header: '依赖',
                multiSelect: false,
                options: [
                  { label: '升级', description: '' },
                  { label: '先不动', description: '' },
                ],
              },
            ],
          },
          'No response: the user was away without answering.',
          { askUser: { status: 'timed_out' } }
        ),
      },
    ],
  },
]

const environmentGroups: DemoGroup[] = [
  {
    tool: 'use_environment',
    cases: [
      { title: '切换中', toolCall: call('use_environment', { environment_id: 'm-19c0' }) },
      {
        title: '切到我的电脑',
        toolCall: call(
          'use_environment',
          { environment_id: 'm-19c0' },
          {
            environment_id: 'm-19c0',
            info: machine('m-19c0', { name: 'MacBook Pro', os: 'darwin', arch: 'arm64' }),
          }
        ),
      },
      {
        title: '新建容器',
        toolCall: call(
          'use_environment',
          {},
          { environment_id: 'c-7f3a', info: container('c-7f3a', 'python:3.12-slim') }
        ),
      },
      {
        title: '失败',
        toolCall: call(
          'use_environment',
          { environment_id: 'm-19c0' },
          failure('machine m-19c0 is offline')
        ),
      },
    ],
  },
  {
    tool: 'query_environments',
    cases: [
      { title: '查询中', toolCall: call('query_environments', { scope: 'all' }) },
      {
        title: '本会话的环境',
        toolCall: call(
          'query_environments',
          {},
          {
            count: 3,
            environments: [
              machine('m-19c0', {
                name: 'MacBook Pro',
                os: 'darwin',
                arch: 'arm64',
                status: 'online',
                mounted: 'true',
              }),
              machine('m-2b11', {
                name: '家里的台式机',
                os: 'windows',
                arch: 'amd64',
                status: 'offline',
                mounted: 'true',
              }),
              machine('m-5e02', {
                name: 'Ubuntu 服务器',
                os: 'linux',
                arch: 'amd64',
                status: 'online',
                mounted: 'false',
              }),
              container('c-7f3a', 'python:3.12-slim'),
            ],
          }
        ),
      },
      {
        title: '空列表',
        toolCall: call('query_environments', { scope: 'all' }, { count: 0, environments: [] }),
      },
      { title: '失败', toolCall: call('query_environments', {}, failure('query failed: timeout')) },
    ],
  },
  {
    tool: 'cloud_tree',
    cases: [
      { title: '读取中', toolCall: call('cloud_tree', { path: 'docs/' }) },
      { title: '整个云端', toolCall: call('cloud_tree', {}, cloudTree) },
      {
        title: '空目录',
        toolCall: call('cloud_tree', { path: 'empty/' }, 'space:/\n\n0 files, 0 B total'),
      },
      {
        title: '失败',
        toolCall: call('cloud_tree', {}, failure('list cloud files: access denied')),
      },
    ],
  },
  {
    tool: 'get_download_url',
    cases: [
      { title: '生成中', toolCall: call('get_download_url', { s3_key: 'docs/plan.md' }) },
      {
        title: '已生成',
        toolCall: call(
          'get_download_url',
          { s3_key: 'u/42/docs/plan.md' },
          {
            url: 'https://files.example.com/u/42/docs/plan.md?X-Amz-Signature=abc',
            expires_in: 3600,
          }
        ),
      },
      {
        title: '失败',
        toolCall: call('get_download_url', { s3_key: 'missing.md' }, failure('object not found')),
      },
    ],
  },
  {
    tool: 'get_object_info',
    cases: [
      {
        title: '文件信息',
        toolCall: call(
          'get_object_info',
          { s3_key: 'photos/trip.png' },
          {
            key: 'u/42/photos/trip.png',
            size: 3_250_000,
            content_type: 'image/png',
            mod_time: '2026-08-01T10:24:00Z',
          }
        ),
      },
      {
        title: '失败',
        toolCall: call('get_object_info', { s3_key: 'gone.txt' }, failure('object not found')),
      },
    ],
  },
  {
    tool: 'delete_object',
    cases: [
      {
        title: '已删除',
        toolCall: call('delete_object', { s3_key: 'notes.txt' }, { success: true }),
      },
      {
        title: '失败',
        toolCall: call('delete_object', { s3_key: 'notes.txt' }, failure('access denied')),
      },
    ],
  },
  {
    tool: 'activate_skill',
    cases: [
      { title: '加载中', toolCall: call('activate_skill', { name: 'pdf' }) },
      { title: '带资源文件', toolCall: call('activate_skill', { name: 'pdf' }, skillDocument) },
      {
        title: '只有说明',
        toolCall: call(
          'activate_skill',
          { name: 'tone' },
          '<skill_content name="tone">\n回答保持简短。\n</skill_content>'
        ),
      },
      {
        title: '失败',
        toolCall: call('activate_skill', { name: 'nope' }, failure('skill "nope" not found')),
      },
    ],
  },
  {
    tool: 'TaskStop',
    cases: [
      { title: '停止中', toolCall: call('TaskStop', { task_id: taskId }) },
      {
        title: '已取消',
        toolCall: call(
          'TaskStop',
          { task_id: taskId },
          { id: taskId, tool: 'Bash', status: 'cancelled' }
        ),
      },
      {
        title: '已请求取消，仍在退出',
        toolCall: call(
          'TaskStop',
          { task_id: taskId },
          {
            id: taskId,
            tool: 'Bash',
            status: 'running',
            cancel_requested_at: '2026-08-01T10:00:00Z',
          }
        ),
      },
      {
        title: '已经结束',
        toolCall: call(
          'TaskStop',
          { task_id: taskId },
          { id: taskId, tool: 'Bash', status: 'completed' }
        ),
      },
      {
        title: '失败',
        toolCall: call('TaskStop', { task_id: taskId }, failure('background task not found')),
      },
    ],
  },
]

// Background calls keep the server's receipt as their result; their live state
// comes from the task list, served here from memory.
const backgroundTasks = ref<BackgroundTask[]>([])
function backgroundCall(
  name: string,
  args: ToolCallState['args'],
  status: BackgroundTask['status'],
  options: { stopping?: boolean; meta?: ToolCallState['meta'] } = {}
): ToolCallState {
  const id = `bg-${nextId}-${name.toLowerCase()}-7f3a9c2e-41d8-4b6e-9a0f-2c5d8e1b3a64`
  backgroundTasks.value.push({
    id,
    call_id: `demo-${nextId}`,
    run_id: 'run-demo',
    tool: name,
    status,
    created_at: '2026-08-01T10:00:00Z',
    started_at: '2026-08-01T10:00:00Z',
    ...(options.stopping ? { cancel_requested_at: '2026-08-01T10:01:00Z' } : {}),
  })
  const receipt = `Task started in background with ID: ${id}. You will be notified when it completes. Use TaskStop to cancel.`
  return call(name, args, receipt, {
    ...options.meta,
    backgroundTask: { task_id: id, status: 'running' },
  })
}
provide(backgroundTasksKey, {
  tasks: backgroundTasks,
  cancel: async (taskId) => {
    const task = backgroundTasks.value.find((task) => task.id === taskId)
    if (!task) return
    task.cancel_requested_at = new Date().toISOString()
    await new Promise((resolve) => setTimeout(resolve, 1200))
    task.status = 'cancelled'
  },
  running: computed(() => backgroundTasks.value.some((task) => task.status === 'running')),
})
const build = { cmd: 'npm run build', description: '构建前端' }
const backgroundGroups: DemoGroup[] = [
  {
    tool: 'exec_command',
    cases: [
      {
        title: '后台运行中（可点停止）',
        toolCall: backgroundCall('exec_command', build, 'running'),
      },
      {
        title: '正在停止',
        toolCall: backgroundCall('exec_command', build, 'running', {
          stopping: true,
        }),
      },
      {
        title: '已完成',
        toolCall: backgroundCall('exec_command', build, 'completed'),
      },
      {
        title: '失败',
        toolCall: backgroundCall('exec_command', { cmd: 'npm test' }, 'failed'),
      },
      {
        title: '已取消',
        toolCall: backgroundCall('exec_command', { cmd: 'sleep 600' }, 'cancelled'),
      },
    ],
  },
  {
    tool: 'WebFetch',
    cases: [
      {
        title: '超过 2 分钟转后台',
        toolCall: backgroundCall(
          'WebFetch',
          { url: 'https://example.com/slow-report', prompt: '总结这份报告' },
          'running'
        ),
      },
    ],
  },
  {
    tool: 'WebSearch',
    cases: [
      {
        title: '超时',
        toolCall: backgroundCall('WebSearch', { query: 'vue 3.5 useTemplateRef' }, 'timed_out'),
      },
    ],
  },
  {
    tool: 'cloud_pull',
    cases: [
      {
        title: '后台拉取中',
        toolCall: backgroundCall('cloud_pull', { path: 'docs/' }, 'running', {
          meta: { progress: { done: 3, total: 8, bytes: 1_200_000, total_bytes: 3_400_000 } },
        }),
      },
    ],
  },
  {
    tool: 'cloud_push',
    cases: [
      {
        title: '已中断',
        toolCall: backgroundCall('cloud_push', { path: '/workspace/dist' }, 'interrupted'),
      },
    ],
  },
]

const unifiedFileGroups: DemoGroup[] = createUnifiedFileDemoGroups(call)

const sections: DemoSection[] = [
  { title: '命令', groups: commandGroups },
  { title: '文件', groups: fileGroups },
  { title: '统一文件操作', groups: unifiedFileGroups },
  { title: '搜索与目录', groups: searchGroups },
  { title: '网页', groups: webGroups },
  { title: '任务、云端同步与提问', groups: otherGroups },
  { title: '环境、云端文件、Skill 与后台任务', groups: environmentGroups },
  { title: '转入后台的工具', groups: backgroundGroups },
]
</script>

<template>
  <main class="h-full overflow-y-auto bg-background text-foreground">
    <div class="mx-auto max-w-3xl px-4 py-8">
      <header class="mb-6">
        <h1 class="text-xl font-semibold">工具卡片 · 展示</h1>
        <p class="mt-2 text-sm leading-6 text-muted-foreground">
          所有带友好视图的工具卡片，用的是线上同一个组件，数据是静态样例。每个工具列出进行中、完成、空结果和失败中有意义的几种状态。提问卡片的交互流程见
          <RouterLink to="/dev/ask-user" class="underline underline-offset-4"
            >/dev/ask-user</RouterLink
          >。
        </p>
      </header>

      <div class="mb-6 flex flex-wrap items-center gap-x-5 gap-y-3 text-sm">
        <label class="flex items-center gap-2">
          <input v-model="expandDetails" type="checkbox" class="accent-primary" />展开详情
        </label>
        <label class="flex items-center gap-2">
          <input v-model="dark" type="checkbox" class="accent-primary" />深色模式
        </label>
      </div>

      <div class="flex flex-col gap-12">
        <section v-for="section in sections" :key="section.title" :aria-label="section.title">
          <h2 class="mb-4 border-b border-border pb-2 text-base font-semibold">
            {{ section.title }}
          </h2>
          <div class="flex flex-col gap-8">
            <div v-for="group in section.groups" :key="group.tool">
              <h3 class="mb-3 font-mono text-sm font-medium">{{ group.tool }}</h3>
              <div class="flex flex-col gap-3">
                <div v-for="c in group.cases" :key="c.toolCall.id">
                  <p class="mb-1 text-xs text-muted-foreground">{{ c.title }}</p>
                  <div class="demo-bubble">
                    <ToolCallBubble
                      :tool-call="c.toolCall"
                      :expand-details="expandDetails"
                      :auto-details="group.autoDetails"
                    />
                  </div>
                </div>
              </div>
            </div>
          </div>
        </section>
      </div>
    </div>
  </main>
</template>

<style scoped>
.demo-bubble {
  border-radius: var(--radius-lg);
  background: hsl(var(--muted) / 0.35);
  padding: 12px;
}
</style>
