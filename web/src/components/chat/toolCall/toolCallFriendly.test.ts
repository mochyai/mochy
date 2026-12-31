import { afterEach, describe, expect, it } from 'vitest'
import { setLocalePreference } from '@/shared/i18n'
import { parseToolArgs } from './toolCallFormat'
import { buildFriendlyToolView } from './toolCallFriendly'

describe('buildFriendlyToolView', () => {
  it('renders TodoWrite as a friendly plan update view', () => {
    const view = buildFriendlyToolView('TodoWrite', {
      todos: [
        { content: '调研当前 UI', status: 'completed' },
        { content: '实现 TodoWrite 展示', status: 'in_progress' },
        { content: '补测试', status: 'pending' },
      ],
    })

    expect(view).toEqual({
      kind: 'todo-write',
      displayName: '更新计划',
      todos: [
        { id: '0', content: '调研当前 UI', status: 'completed' },
        { id: '1', content: '实现 TodoWrite 展示', status: 'in_progress' },
        { id: '2', content: '补测试', status: 'pending' },
      ],
    })
  })

  it('keeps a useful partial todo list while args are streaming', () => {
    const parsed = parseToolArgs(
      '{"todos":[{"content":"调研当前 UI","status":"completed"},{"content":"实现 TodoWrite'
    )
    const view = buildFriendlyToolView('TodoWrite', parsed)

    expect(view?.kind).toBe('todo-write')
    if (view?.kind !== 'todo-write') throw new Error('Expected TodoWrite view')
    expect(view.todos).toEqual([
      { id: '0', content: '调研当前 UI', status: 'completed' },
      { id: '1', content: '实现 TodoWrite', status: 'pending' },
    ])
  })

  it('returns an empty friendly todo view instead of throwing when args are invalid', () => {
    const view = buildFriendlyToolView('TodoWrite', 'not json')

    expect(view).toEqual({
      kind: 'todo-write',
      displayName: '更新计划',
      todos: [],
    })
  })

  it('keeps an empty final TodoWrite payload in the friendly view', () => {
    const view = buildFriendlyToolView('TodoWrite', { todos: [] }, undefined, {
      status: 'done',
      resultAvailable: true,
    })

    expect(view).toEqual({
      kind: 'todo-write',
      displayName: '更新计划',
      todos: [],
    })
  })

  it('renders an incremental TodoWrite call from todoMeta once settled', () => {
    const todoMeta = {
      action: 'advance' as const,
      todos: [
        { content: 'Inspect auth handler', status: 'completed' as const },
        { content: 'Update tests', status: 'in_progress' as const },
      ],
      active: { step: 2, content: 'Update tests' },
      completed: [{ step: 1, content: 'Inspect auth handler' }],
    }

    const view = buildFriendlyToolView('TodoWrite', { advance: true }, undefined, {
      status: 'done',
      resultAvailable: true,
      todoMeta,
    })

    expect(view).toEqual({
      kind: 'todo-write',
      displayName: '更新计划',
      todos: [
        { id: '0', content: 'Inspect auth handler', status: 'completed' },
        { id: '1', content: 'Update tests', status: 'in_progress' },
      ],
    })
  })

  it('renders a done/start incremental TodoWrite call and clear metadata from todoMeta', () => {
    const updateView = buildFriendlyToolView('TodoWrite', { done: [1], start: 3 }, undefined, {
      status: 'done',
      resultAvailable: true,
      todoMeta: {
        action: 'update',
        todos: [
          { content: 'Step one', status: 'completed' },
          { content: 'Step two', status: 'pending' },
          { content: 'Step three', status: 'in_progress' },
        ],
        active: { step: 3, content: 'Step three' },
        completed: [{ step: 1, content: 'Step one' }],
      },
    })

    expect(updateView).toEqual({
      kind: 'todo-write',
      displayName: '更新计划',
      todos: [
        { id: '0', content: 'Step one', status: 'completed' },
        { id: '1', content: 'Step two', status: 'pending' },
        { id: '2', content: 'Step three', status: 'in_progress' },
      ],
    })

    const clearView = buildFriendlyToolView('TodoWrite', {}, undefined, {
      status: 'done',
      resultAvailable: true,
      todoMeta: { action: 'clear', todos: [] },
    })

    expect(clearView).toEqual({
      kind: 'todo-write',
      displayName: '更新计划',
      todos: [],
    })
  })

  it('prefers parsedArgs.todos over todoMeta when both are present', () => {
    const view = buildFriendlyToolView(
      'TodoWrite',
      { todos: [{ content: 'From args', status: 'in_progress' }] },
      undefined,
      {
        status: 'done',
        resultAvailable: true,
        todoMeta: {
          action: 'init',
          todos: [{ content: 'From meta', status: 'completed' }],
        },
      }
    )

    expect(view).toEqual({
      kind: 'todo-write',
      displayName: '更新计划',
      todos: [{ id: '0', content: 'From args', status: 'in_progress' }],
    })
  })

  it('falls back to raw for invalid final friendly tool payloads', () => {
    expect(
      buildFriendlyToolView('TodoWrite', 'not json', undefined, {
        status: 'done',
        resultAvailable: true,
      })
    ).toBeNull()

    expect(
      buildFriendlyToolView('TodoWrite', { advance: true }, undefined, {
        status: 'error',
        errorAvailable: true,
      })
    ).toBeNull()

    expect(
      buildFriendlyToolView('exec_command', 'not json', 'output without a command', {
        status: 'done',
        resultAvailable: true,
      })
    ).toBeNull()

    expect(
      buildFriendlyToolView('Grep', {}, 'Found 1 file\nsrc/App.vue', {
        status: 'done',
        resultAvailable: true,
      })
    ).toBeNull()

    expect(
      buildFriendlyToolView('Grep', { pattern: 'friendlyView' }, 'not json', {
        status: 'done',
        resultAvailable: true,
      })
    ).toBeNull()

    expect(
      buildFriendlyToolView('Glob', {}, ['src/App.vue'], {
        status: 'done',
        resultAvailable: true,
      })
    ).toBeNull()

    expect(
      buildFriendlyToolView('Read', {}, '', { status: 'done', resultAvailable: true })
    ).toBeNull()

    expect(
      buildFriendlyToolView('Write', { file_path: '/workspace/src/App.vue' }, 'created', {
        status: 'done',
        resultAvailable: true,
      })
    ).toBeNull()

    expect(
      buildFriendlyToolView('Edit', {}, 'updated', {
        status: 'done',
        resultAvailable: true,
      })
    ).toBeNull()
  })

  it('keeps friendly views during the done-before-result stream gap', () => {
    const grepView = buildFriendlyToolView(
      'Grep',
      {
        pattern: 'friendlyView',
        output_mode: 'content',
      },
      undefined,
      { status: 'done', resultAvailable: false }
    )

    expect(grepView).toMatchObject({
      kind: 'grep',
      displayName: '搜索关键词',
      pattern: 'friendlyView',
    })

    const globView = buildFriendlyToolView(
      'Glob',
      {
        pattern: 'src/components/chat/**/*.vue',
        path: '/workspace',
      },
      undefined,
      { status: 'done', resultAvailable: false }
    )

    expect(globView).toMatchObject({
      kind: 'glob',
      displayName: '查找文件',
      pattern: 'src/components/chat/**/*.vue',
      path: '/workspace',
    })

    const readView = buildFriendlyToolView(
      'Read',
      {
        file_path: '/workspace/src/App.vue',
        offset: 10,
      },
      undefined,
      { status: 'done', resultAvailable: false }
    )

    expect(readView).toMatchObject({
      kind: 'read',
      displayName: '读取文件',
      filePath: '/workspace/src/App.vue',
    })

    const writeView = buildFriendlyToolView(
      'Write',
      {
        file_path: '/workspace/src/App.vue',
        content: 'export const value = true',
      },
      undefined,
      { status: 'done', resultAvailable: false }
    )

    expect(writeView).toMatchObject({
      kind: 'write',
      displayName: '写入文件',
      filePath: '/workspace/src/App.vue',
      lineCount: 1,
    })

    const editView = buildFriendlyToolView(
      'Edit',
      {
        file_path: '/workspace/src/App.vue',
        old_string: 'const value = false',
        new_string: 'const value = true',
      },
      undefined,
      { status: 'done', resultAvailable: false }
    )

    expect(editView).toMatchObject({
      kind: 'edit',
      displayName: '编辑文件',
      filePath: '/workspace/src/App.vue',
      editCount: 1,
    })
  })

  it('renders Grep content results as a friendly search view', () => {
    const view = buildFriendlyToolView(
      'Grep',
      {
        pattern: 'friendlyView',
        path: 'src/components/chat',
        glob: '*.{ts,vue}',
        output_mode: 'content',
        context: 2,
        head_limit: 20,
      },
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
    )

    expect(view).toMatchObject({
      kind: 'grep',
      displayName: '搜索关键词',
      pattern: 'friendlyView',
      path: 'src/components/chat',
      glob: '*.{ts,vue}',
      mode: 'content',
      headLimit: '20',
      numFiles: 2,
    })
    expect(view?.kind).toBe('grep')
    if (view?.kind !== 'grep') throw new Error('Expected Grep view')
    expect(view.contentMatches).toMatchObject([
      {
        id: '2-src/components/chat/ToolCallBubble.vue-54',
        file: 'src/components/chat/ToolCallBubble.vue',
        lineNumber: '54',
        text: 'const friendlyView = computed(() =>',
        previewLines: [
          {
            lineNumber: '52',
            text: 'const parsedArgs = computed(() => parseToolPayload(props.toolCall.args))',
            isMatch: false,
          },
          {
            lineNumber: '53',
            text: 'const parsedResult = computed(() => parseToolPayload(props.toolCall.result))',
            isMatch: false,
          },
          {
            lineNumber: '54',
            text: 'const friendlyView = computed(() =>',
            isMatch: true,
          },
          {
            lineNumber: '55',
            text: '  buildFriendlyToolView(props.toolCall.name, parsedArgs.value, parsedResult.value)',
            isMatch: false,
          },
          {
            lineNumber: '56',
            text: ')',
            isMatch: false,
          },
        ],
      },
      {
        id: '8-src/components/chat/ToolCallBubble.vue-215',
        file: 'src/components/chat/ToolCallBubble.vue',
        lineNumber: '215',
        text: '<template v-if="friendlyView">',
      },
      {
        id: '13-src/components/chat/toolCallFriendly.ts-125',
        file: 'src/components/chat/toolCallFriendly.ts',
        lineNumber: '125',
        text: 'export function buildFriendlyToolView(',
      },
    ])
  })

  it('renders Glob file results as a friendly file list', () => {
    const view = buildFriendlyToolView(
      'Glob',
      {
        pattern: 'src/components/chat/**/*.vue',
        path: '/workspace',
      },
      {
        files: [
          'src/components/chat/ToolCallBubble.vue',
          'src/components/chat/ToolCallGrepView.vue',
        ],
        numFiles: 2,
      }
    )

    expect(view).toEqual({
      kind: 'glob',
      displayName: '查找文件',
      pattern: 'src/components/chat/**/*.vue',
      path: '/workspace',
      files: [
        {
          id: '0-src/components/chat/ToolCallBubble.vue',
          path: 'src/components/chat/ToolCallBubble.vue',
        },
        {
          id: '1-src/components/chat/ToolCallGrepView.vue',
          path: 'src/components/chat/ToolCallGrepView.vue',
        },
      ],
      fileCount: 2,
      noMatches: false,
    })
  })

  it('keeps a partial Glob query useful while args are streaming', () => {
    const parsed = parseToolArgs('{"pattern":"src/components/chat/**/*.v')
    const view = buildFriendlyToolView('Glob', parsed)

    expect(view?.kind).toBe('glob')
    expect(view).toMatchObject({
      displayName: '查找文件',
      pattern: 'src/components/chat/**/*.v',
      files: [],
      fileCount: 0,
      noMatches: false,
    })
  })

  it('renders Glob no-match results without pretending files exist', () => {
    const view = buildFriendlyToolView(
      'Glob',
      {
        pattern: 'src/legacy/**/*.vue',
      },
      'No files found'
    )

    expect(view).toEqual({
      kind: 'glob',
      displayName: '查找文件',
      pattern: 'src/legacy/**/*.vue',
      path: '',
      files: [],
      fileCount: 0,
      noMatches: true,
    })
  })

  it('renders Glob newline results and strips list markers', () => {
    const view = buildFriendlyToolView(
      'Glob',
      {
        pattern: 'src/**/*.{ts,vue}',
      },
      '- src/main.ts\n2. src/App.vue\nFound 2 files'
    )

    expect(view?.kind).toBe('glob')
    if (view?.kind !== 'glob') throw new Error('Expected Glob view')
    expect(view.files).toEqual([
      {
        id: '0-src/main.ts',
        path: 'src/main.ts',
      },
      {
        id: '1-src/App.vue',
        path: 'src/App.vue',
      },
    ])
    expect(view.fileCount).toBe(2)
  })

  it('renders LS object results as a friendly directory list', () => {
    const view = buildFriendlyToolView(
      'LS',
      {
        path: '/workspace/src/components/chat',
        ignore: ['node_modules', 'dist'],
      },
      {
        entries: [
          { name: 'messageBubble', path: 'messageBubble/', type: 'directory' },
          { name: 'ToolCallBubble.vue', path: 'ToolCallBubble.vue', type: 'file' },
        ],
        entryCount: 2,
      }
    )

    expect(view).toEqual({
      kind: 'list',
      displayName: '列出目录',
      path: '/workspace/src/components/chat',
      ignore: ['node_modules', 'dist'],
      entries: [
        {
          id: '0-messageBubble/',
          name: 'messageBubble',
          path: 'messageBubble/',
          isDirectory: true,
          depth: 0,
        },
        {
          id: '1-ToolCallBubble.vue',
          name: 'ToolCallBubble.vue',
          path: 'ToolCallBubble.vue',
          isDirectory: false,
          depth: 0,
        },
      ],
      entryCount: 2,
      noEntries: false,
      summary: '',
    })
  })

  it('keeps a partial LS path useful while args are streaming', () => {
    const parsed = parseToolArgs('{"path":"/workspace/src/components')
    const view = buildFriendlyToolView('LS', parsed)

    expect(view?.kind).toBe('list')
    expect(view).toMatchObject({
      displayName: '列出目录',
      path: '/workspace/src/components',
      entries: [],
      entryCount: 0,
      noEntries: false,
    })
  })

  it('renders LS empty directory results without pretending entries exist', () => {
    const view = buildFriendlyToolView(
      'LS',
      {
        path: '/workspace/src/empty',
      },
      {
        entries: [],
        entryCount: 0,
      }
    )

    expect(view).toMatchObject({
      kind: 'list',
      displayName: '列出目录',
      path: '/workspace/src/empty',
      entries: [],
      entryCount: 0,
      noEntries: true,
    })
  })

  it('renders LS tree string results and strips tree markers', () => {
    const view = buildFriendlyToolView(
      'LS',
      {
        path: '/workspace/src',
      },
      '├── components/\n│   └── App.vue\n- main.ts\nFound 3 entries'
    )

    expect(view?.kind).toBe('list')
    if (view?.kind !== 'list') throw new Error('Expected LS view')
    expect(view.entries).toEqual([
      {
        id: '0-components/',
        name: 'components',
        path: 'components/',
        isDirectory: true,
        depth: 0,
      },
      {
        id: '1-App.vue',
        name: 'App.vue',
        path: 'App.vue',
        isDirectory: false,
        depth: 1,
      },
      {
        id: '2-main.ts',
        name: 'main.ts',
        path: 'main.ts',
        isDirectory: false,
        depth: 0,
      },
    ])
    expect(view.entryCount).toBe(3)
  })

  it('falls back to raw LS details when a finished call has no path', () => {
    const view = buildFriendlyToolView(
      'LS',
      {},
      {
        entries: ['src/'],
        entryCount: 1,
      },
      { status: 'done', resultAvailable: true }
    )

    expect(view).toBeNull()
  })

  it('renders Read output as a friendly file preview', () => {
    const view = buildFriendlyToolView(
      'Read',
      {
        file_path: '/workspace/src/components/chat/toolCallFriendly.ts',
        offset: 120,
        limit: 4,
      },
      {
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
      }
    )

    expect(view).toEqual({
      kind: 'read',
      displayName: '读取文件',
      filePath: '/workspace/src/components/chat/toolCallFriendly.ts',
      offset: '120',
      limit: '4',
      type: 'text',
      startLine: 120,
      numLines: 4,
      totalLines: 389,
      content:
        '120\tfunction normalizeGrepMode(value: string): FriendlyGrepMode {\n' +
        "121\t  if (value === 'content' || value === 'count') return value\n" +
        "122\t  return 'files_with_matches'\n" +
        '123\t}',
      lines: [
        {
          id: '0-120-function normalizeGrepMode(value: string): FriendlyGrepMode {',
          lineNumber: '120',
          text: 'function normalizeGrepMode(value: string): FriendlyGrepMode {',
        },
        {
          id: "1-121-  if (value === 'content' || value === 'count') return value",
          lineNumber: '121',
          text: "  if (value === 'content' || value === 'count') return value",
        },
        {
          id: "2-122-  return 'files_with_matches'",
          lineNumber: '122',
          text: "  return 'files_with_matches'",
        },
        {
          id: '3-123-}',
          lineNumber: '123',
          text: '}',
        },
      ],
      unchanged: false,
    })
  })

  it('renders Read string results while args are still the source of file metadata', () => {
    const view = buildFriendlyToolView(
      'read_file',
      {
        file_path: '/workspace/src/App.vue',
        offset: 10,
      },
      '10\t<script setup lang="ts">\n11\timport ChatCard from "./components/chat/ChatCard.vue"'
    )

    expect(view?.kind).toBe('read')
    if (view?.kind !== 'read') throw new Error('Expected Read view')
    expect(view.filePath).toBe('/workspace/src/App.vue')
    expect(view.startLine).toBe(10)
    expect(view.lines).toMatchObject([
      { lineNumber: '10', text: '<script setup lang="ts">' },
      { lineNumber: '11', text: 'import ChatCard from "./components/chat/ChatCard.vue"' },
    ])
  })

  it('renders Write args as a friendly file preview', () => {
    const view = buildFriendlyToolView(
      'Write',
      {
        file_path: '/workspace/src/components/chat/ToolCallWriteView.vue',
        content:
          '<script setup lang="ts">\n' +
          "import type { FriendlyWriteView } from './toolCallFriendly'\n" +
          '</script>\n',
      },
      'Created ToolCallWriteView.vue'
    )

    expect(view).toEqual({
      kind: 'write',
      displayName: '写入文件',
      filePath: '/workspace/src/components/chat/ToolCallWriteView.vue',
      fileName: 'ToolCallWriteView.vue',
      content:
        '<script setup lang="ts">\n' +
        "import type { FriendlyWriteView } from './toolCallFriendly'\n" +
        '</script>\n',
      lineCount: 3,
      lines: [
        {
          id: '1',
          lineNumber: '1',
          text: '<script setup lang="ts">',
        },
        {
          id: '2',
          lineNumber: '2',
          text: "import type { FriendlyWriteView } from './toolCallFriendly'",
        },
        {
          id: '3',
          lineNumber: '3',
          text: '</script>',
        },
      ],
      hasContent: true,
      resultSummary: 'Created ToolCallWriteView.vue',
    })
  })

  it('keeps Write line ids stable while content streams on line 1', () => {
    const first = buildFriendlyToolView('Write', {
      file_path: '/workspace/a.ts',
      content: 'const x',
    })
    const second = buildFriendlyToolView('Write', {
      file_path: '/workspace/a.ts',
      content: 'const x = 1',
    })
    expect(first?.kind).toBe('write')
    expect(second?.kind).toBe('write')
    if (first?.kind !== 'write' || second?.kind !== 'write') {
      throw new Error('Expected Write view')
    }
    expect(first.lines[0]?.id).toBe('1')
    expect(second.lines[0]?.id).toBe(first.lines[0]?.id)
  })

  it('renders MultiEdit as a friendly edit summary view', () => {
    const view = buildFriendlyToolView(
      'MultiEdit',
      {
        file_path: '/workspace/src/components/chat/ToolCallBubble.vue',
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
            new_string: '<PencilLine v-else-if="friendlyView.kind === \'edit\'" />',
            replace_all: true,
          },
        ],
      },
      'Applied 2 edits'
    )

    expect(view).toMatchObject({
      kind: 'edit',
      displayName: '编辑文件',
      filePath: '/workspace/src/components/chat/ToolCallBubble.vue',
      fileName: 'ToolCallBubble.vue',
      editCount: 2,
      resultSummary: 'Applied 2 edits',
    })
    expect(view?.kind === 'edit' ? view.edits : []).toEqual([
      expect.objectContaining({
        index: 1,
        startLine: 72,
        oldPreview: 'const readView = computed(() => null)',
        newPreview: expect.stringContaining('const readView = computed(() => null)'),
        summary: '1 行改为 2 行',
        oldLines: [
          {
            id: '0-old-0',
            lineNumber: '72',
            text: 'const readView = computed(() => null)',
          },
        ],
        newLines: [
          {
            id: '0-new-0',
            lineNumber: '72',
            text: 'const readView = computed(() => null)',
          },
          {
            id: '0-new-1',
            lineNumber: '73',
            text: 'const editView = computed(() => null)',
          },
        ],
        replaceAll: false,
      }),
      expect.objectContaining({
        index: 2,
        startLine: 246,
        oldPreview: '<Search v-else />',
        newPreview: '<PencilLine v-else-if="friendlyView.kind === ...',
        summary: '1 行替换',
        replaceAll: true,
      }),
    ])
  })

  it('counts pure insert edits without a fake removed line', () => {
    const view = buildFriendlyToolView('Edit', {
      file_path: '/workspace/src/components/chat/newFriendlyView.ts',
      line_number: 10,
      old_string: '',
      new_string: 'export const first = true\nexport const second = true',
    })

    expect(view?.kind).toBe('edit')
    if (view?.kind !== 'edit') throw new Error('Expected Edit view')
    expect(view.edits[0]).toMatchObject({
      summary: '插入 2 行',
      oldLines: [],
      newLines: [
        {
          lineNumber: '10',
          text: 'export const first = true',
        },
        {
          lineNumber: '11',
          text: 'export const second = true',
        },
      ],
    })
  })

  it('renders WebFetch string results as a friendly web preview', () => {
    const view = buildFriendlyToolView(
      'WebFetch',
      {
        url: 'https://example.com/docs/friendly-tools',
        prompt: '总结工具调用 UI 约定',
      },
      'Friendly tool call views show the target, current status, and a concise result preview.'
    )

    expect(view).toEqual({
      kind: 'web-fetch',
      displayName: '访问网页',
      url: 'https://example.com/docs/friendly-tools',
      host: 'example.com',
      prompt: '总结工具调用 UI 约定',
      title: '',
      favicon: '',
      content:
        'Friendly tool call views show the target, current status, and a concise result preview.',
      excerpt:
        'Friendly tool call views show the target, current status, and a concise result preview.',
      noContent: false,
    })
  })

  it('renders WebFetch object results with title and final URL', () => {
    const view = buildFriendlyToolView(
      'WebFetch',
      {
        url: 'https://docs.example.com/page',
      },
      {
        title: 'Friendly tools',
        code: 200,
        result: 'Line one.\n\nLine two.',
        url: 'https://docs.example.com/final',
        bytes: 24,
      }
    )

    expect(view).toMatchObject({
      kind: 'web-fetch',
      displayName: '访问网页',
      url: 'https://docs.example.com/final',
      host: 'docs.example.com',
      title: 'Friendly tools',
      content: 'Line one.\nLine two.',
      noContent: false,
    })
  })

  it('keeps a partial WebFetch URL useful while args are streaming', () => {
    const parsed = parseToolArgs('{"url":"https://example.com/doc')
    const view = buildFriendlyToolView('WebFetch', parsed)

    expect(view?.kind).toBe('web-fetch')
    expect(view).toMatchObject({
      displayName: '访问网页',
      url: 'https://example.com/doc',
      host: 'example.com',
      content: '',
      excerpt: '',
      noContent: false,
    })
  })

  it('renders WebFetch empty content as an empty result instead of raw fallback', () => {
    const view = buildFriendlyToolView(
      'WebFetch',
      {
        url: 'https://example.com/empty',
      },
      {
        result: '',
      },
      { status: 'done', resultAvailable: true }
    )

    expect(view).toMatchObject({
      kind: 'web-fetch',
      url: 'https://example.com/empty',
      noContent: true,
    })
  })

  it('falls back to raw WebFetch details when a finished call has no URL', () => {
    const view = buildFriendlyToolView(
      'WebFetch',
      {},
      {
        result: 'Fetched content',
      },
      { status: 'done', resultAvailable: true }
    )

    expect(view).toBeNull()
  })

  it('prefers backend webFetchMeta for title/favicon/url over result/args', () => {
    const view = buildFriendlyToolView(
      'WebFetch',
      { url: 'https://example.com/args' },
      { title: 'Result Title', url: 'https://example.com/result', result: '# H1 Title\n\nbody' },
      {
        status: 'done',
        resultAvailable: true,
        webFetchMeta: {
          title: 'Meta Title',
          url: 'https://example.com/meta',
          host: 'example.com',
          favicon: 'https://example.com/favicon.png',
        },
      }
    )

    expect(view).toMatchObject({
      kind: 'web-fetch',
      title: 'Meta Title',
      url: 'https://example.com/meta',
      favicon: 'https://example.com/favicon.png',
      host: 'example.com',
    })
  })

  it('falls back to the first H1 in content when no backend/result title exists', () => {
    const view = buildFriendlyToolView(
      'WebFetch',
      { url: 'https://example.com/page' },
      {
        result: 'intro line\n\n#   Real Page Heading   \n\nmore body',
      }
    )

    expect(view).toMatchObject({
      kind: 'web-fetch',
      title: 'Real Page Heading',
      favicon: '',
    })
  })

  it('keeps existing result/args behavior when no meta is supplied', () => {
    const view = buildFriendlyToolView(
      'WebFetch',
      { url: 'https://example.com/args' },
      { title: 'Result Title', url: 'https://example.com/result', result: 'body' }
    )

    expect(view).toMatchObject({
      title: 'Result Title',
      url: 'https://example.com/result',
      favicon: '',
    })
  })

  it('renders WebSearch object results as a friendly search preview', () => {
    const view = buildFriendlyToolView(
      'web_search',
      {
        query: 'Eino framework docs',
        allowed_domains: ['cloudwego.io'],
      },
      {
        query: 'Eino framework docs',
        results: [
          {
            content: [
              {
                title: 'Eino overview',
                url: 'https://www.cloudwego.io/docs/eino/',
                snippet: 'Eino is a Go framework for LLM applications.',
              },
            ],
          },
        ],
        durationSeconds: 0.42,
      },
      { status: 'done', resultAvailable: true }
    )

    expect(view).toMatchObject({
      kind: 'web-search',
      displayName: '搜索网页',
      query: 'Eino framework docs',
      allowedDomains: ['cloudwego.io'],
      blockedDomains: [],
      resultCount: 1,
      noResults: false,
      results: [
        {
          title: 'Eino overview',
          url: 'https://www.cloudwego.io/docs/eino/',
          host: 'www.cloudwego.io',
          snippet: 'Eino is a Go framework for LLM applications.',
        },
      ],
    })
  })

  it('renders WebSearch backend text results with Links blocks', () => {
    const result =
      'Web search results for query: "latest Go release"\n\n' +
      'Links: [{"title":"Go 1.25 Release Notes","url":"https://go.dev/doc/go1.25","snippet":"Release notes for Go 1.25."}]\n\n' +
      'REMINDER: You MUST include the sources above in your response to the user using markdown hyperlinks.'

    const view = buildFriendlyToolView(
      'WebSearch',
      { query: 'latest Go release', blocked_domains: ['example.com'] },
      result,
      { status: 'done', resultAvailable: true }
    )

    expect(view).toMatchObject({
      kind: 'web-search',
      query: 'latest Go release',
      blockedDomains: ['example.com'],
      results: [
        {
          title: 'Go 1.25 Release Notes',
          url: 'https://go.dev/doc/go1.25',
          host: 'go.dev',
          snippet: 'Release notes for Go 1.25.',
        },
      ],
    })
  })

  it('falls back to raw WebSearch details when finished results are not parseable', () => {
    const view = buildFriendlyToolView(
      'WebSearch',
      { query: 'latest docs' },
      'unexpected search provider output',
      { status: 'done', resultAvailable: true }
    )

    expect(view).toBeNull()
  })

  it('leaves unknown tools on the generic renderer path', () => {
    expect(buildFriendlyToolView('UnknownTool', { url: 'https://example.com' })).toBeNull()
  })

  describe('English locale', () => {
    afterEach(() => {
      setLocalePreference('zh-CN')
    })

    it('uses English display names for friendly tool views', () => {
      setLocalePreference('en')
      expect(buildFriendlyToolView('TodoWrite', { todos: [] })?.displayName).toBe('Update plan')
      expect(buildFriendlyToolView('Read', { file_path: 'README.md' })?.displayName).toBe(
        'Read file'
      )
      expect(buildFriendlyToolView('exec_command', { cmd: 'ls' })?.displayName).toBe('Run command')
    })
  })
})
