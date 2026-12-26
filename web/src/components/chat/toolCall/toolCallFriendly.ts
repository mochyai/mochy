import { splitEditStrings } from './editDiff/editDiff'
import {
  extractToolResultError,
  isTodoWriteToolName,
  normalizeToolName,
} from '@/features/chat/utils/toolClassification'
import {
  buildGrepResultFromDisplay,
  buildGrepView,
  parseGrepResult,
  type FriendlyGrepView,
} from './grepTool/grepToolView'
import { buildSessionToolView, type SessionToolView } from './sessionTools/sessionToolView'
import {
  buildEnvironmentToolView,
  type EnvironmentToolView,
} from './environmentTools/environmentToolView'
import { buildMonitorToolView, type MonitorToolView } from './monitorTools/monitorToolView'
import {
  buildImageToolView,
  type FriendlyImageGenView,
  type ImageGenMeta,
} from '../image/imageToolView'
import {
  formatValue,
  getBooleanField,
  getNumberField,
  getStringField,
  isPlainObject,
} from './toolCallFormat'
import {
  getUrlHost,
  getWebSearchResultsFromObject,
  getWebSearchResultsFromString,
  type FriendlyWebSearchResult,
} from './webSearch/webSearchResults'
import {
  buildUnifiedFileToolView,
  type FriendlyFileDeleteView,
  type FriendlyFileMoveView,
} from './fileTransfer/fileTransferToolView'
import type {
  AskUserQuestionSpec,
  CommandToolDisplayMeta,
  GlobToolDisplayMeta,
  ReadToolDisplayMeta,
  SkillToolDisplayMeta,
  SubagentMeta,
  TodoMeta,
  ToolDisplayMeta,
  ToolProgressMeta,
  TreeToolDisplayMeta,
  WebFetchMeta,
  WebSearchToolDisplayMeta,
} from '@/features/chat/types'
import { parseAskUserQuestions } from '@/features/chat/mappers/displayMetadata'
import {
  getLegacyGlobFilesFromResult,
  getLegacyListEntriesFromResult,
  legacyGlobHasNoMatches,
  legacyResultAsExec,
  legacyResultHasNoListEntries,
  LIST_COUNT_KEYS,
  parseLegacyCloudTreeResult,
  parseLegacyExecResult,
  parseLegacyReadLines,
  parseLegacySkillResult,
  type LegacyExecResult,
} from './toolCallLegacyParsers'

export type FriendlyTodoStatus = 'completed' | 'in_progress' | 'pending'

export interface FriendlyTodoItem {
  id: string
  content: string
  status: FriendlyTodoStatus
}

export interface FriendlyTodoWriteView {
  kind: 'todo-write'
  displayName: '更新计划'
  todos: FriendlyTodoItem[]
}

export interface FriendlyCommandView {
  kind: 'command'
  displayName: '运行命令'
  // The model's short label for the command, used as the card title when set.
  description: string
  command: string
  workdir: string
  // Lines the server put before the result header (auto-created environment, kill notice).
  notes: string[]
  exited: boolean
  exitCode: string
  output: string
  // Where the server saved the full output when it had to cut the middle.
  savedPath: string
  aborted?: boolean
  lost?: boolean
}

export interface FriendlyReadLine {
  id: string
  lineNumber: string
  text: string
}

export interface FriendlyReadView {
  kind: 'read'
  displayName: '读取文件'
  filePath: string
  offset: string
  limit: string
  type: string
  startLine: number
  numLines: number
  totalLines: number
  content: string
  lines: FriendlyReadLine[]
  unchanged: boolean
}

export interface FriendlyWriteLine {
  id: string
  lineNumber: string
  text: string
}

export interface FriendlyWriteView {
  kind: 'write'
  displayName: '写入文件'
  filePath: string
  fileName: string
  content: string
  lineCount: number
  lines: FriendlyWriteLine[]
  hasContent: boolean
  resultSummary: string
}

export interface FriendlyEditItem {
  id: string
  index: number
  startLine: number
  oldString: string
  newString: string
  oldLines: FriendlyEditLine[]
  newLines: FriendlyEditLine[]
  oldPreview: string
  newPreview: string
  summary: string
  replaceAll: boolean
}

export interface FriendlyEditLine {
  id: string
  lineNumber: string
  text: string
}

export interface FriendlyEditView {
  kind: 'edit'
  displayName: '编辑文件'
  filePath: string
  fileName: string
  editCount: number
  edits: FriendlyEditItem[]
  resultSummary: string
}

export interface FriendlyGlobFile {
  id: string
  path: string
}

export interface FriendlyGlobView {
  kind: 'glob'
  displayName: '查找文件'
  pattern: string
  path: string
  files: FriendlyGlobFile[]
  fileCount: number
  noMatches: boolean
  truncated?: boolean
  displayLimited?: boolean
}

export interface FriendlyListEntry {
  id: string
  name: string
  path: string
  isDirectory: boolean
  depth: number
  size?: string
}

export interface FriendlyListView {
  kind: 'list'
  displayName: '列出目录' | '查看云端文件'
  path: string
  ignore: string[]
  entries: FriendlyListEntry[]
  entryCount: number
  noEntries: boolean
  // Replaces the entry count in the footer when the result states its own totals.
  summary: string
  truncated?: boolean
  displayLimited?: boolean
}

export interface FriendlyWebFetchView {
  kind: 'web-fetch'
  displayName: '访问网页'
  url: string
  host: string
  prompt: string
  title: string
  favicon: string
  content: string
  excerpt: string
  noContent: boolean
}

export interface FriendlyWebSearchView {
  kind: 'web-search'
  displayName: '搜索网页'
  query: string
  allowedDomains: string[]
  blockedDomains: string[]
  results: FriendlyWebSearchResult[]
  resultCount: number
  noResults: boolean
  truncated?: boolean
  displayLimited?: boolean
}

export interface FriendlyAskUserView {
  kind: 'ask-user'
  displayName: string
  questions: AskUserQuestionSpec[]
}

export type FriendlyCloudSyncDirection = 'pull' | 'push' | 'copy'

export interface FriendlyCloudSyncView {
  kind: 'cloud-sync'
  displayName: '拉取云端文件' | '推送到云端' | '复制文件'
  direction: FriendlyCloudSyncDirection
  source: string
  target: string
  scopeBadge?: '文件空间' | '会话附件' | ''
  hasResult: boolean
  newCount: number
  updatedCount: number
  unchangedCount: number
  errorCount: number
  files: string[]
  createdEnvironment: boolean
  progress?: ToolProgressMeta
}

export type FriendlyStdinAction = 'write' | 'poll' | 'stop'

export interface FriendlySkillView {
  kind: 'skill'
  displayName: '启用技能'
  name: string
  directory: string
  resources: string[]
  hasResult: boolean
  // An instruction-only skill brings no directory or files along.
  hasBundle: boolean
}

export type FriendlyCloudObjectAction = 'link' | 'info' | 'delete'

export interface FriendlyCloudObjectView {
  kind: 'cloud-object'
  displayName: '生成下载链接' | '查看云端文件信息' | '查看文件信息' | '删除云端文件'
  action: FriendlyCloudObjectAction
  path: string
  scopeBadge?: '文件空间' | '会话附件' | ''
  fileId?: string
  // Only http(s) or app-relative /api links; anything else is not rendered as a link.
  url: string
  host: string
  expiresInSeconds: number
  permanent?: boolean
  size: number
  contentType: string
  modTime: string
  hasResult: boolean
}

export interface FriendlyTaskStopView {
  kind: 'task-stop'
  displayName: '停止后台任务'
  taskId: string
  shortId: string
  tool: string
  /** A background task's status, or a monitor's (see `tool`); empty before the result. */
  status: string
  cancelRequested: boolean
}

export interface FriendlyStdinView {
  kind: 'stdin'
  action: FriendlyStdinAction
  displayName: '向后台命令输入' | '查看后台命令输出' | '停止后台命令'
  sessionId: string
  shortId: string
  // Input made visible: newline as ⏎, control bytes in caret notation.
  input: string
  hasInput: boolean
  exited: boolean
  exitCode: string
  output: string
  savedPath: string
  aborted?: boolean
  lost?: boolean
}

export type FriendlyAgentStatus =
  | 'running'
  | 'completed'
  | 'max_iterations'
  | 'cancelled'
  | 'error'
  | 'unknown'

export interface FriendlyAgentView {
  kind: 'agent'
  displayName: '子 Agent' | '发消息'
  description: string
  prompt: string
  agentId: string
  // Continues the parent's conversation on a new branch.
  fork: boolean
  continuedSessionId: string
  backgroundWorkPending: boolean
  status: FriendlyAgentStatus
  round: number
  agentName: string
  result: string
  error: string
}

export type { FriendlyWebSearchResult, FriendlyFileMoveView, FriendlyFileDeleteView }

export type FriendlyToolView =
  | SessionToolView
  | FriendlyTodoWriteView
  | FriendlyStdinView
  | FriendlyCommandView
  | FriendlyReadView
  | FriendlyWriteView
  | FriendlyEditView
  | FriendlyGrepView
  | FriendlyGlobView
  | FriendlyListView
  | FriendlyWebFetchView
  | FriendlyWebSearchView
  | FriendlyCloudSyncView
  | FriendlyFileMoveView
  | FriendlyFileDeleteView
  | EnvironmentToolView
  | FriendlySkillView
  | FriendlyCloudObjectView
  | FriendlyTaskStopView
  | FriendlyAskUserView
  | FriendlyAgentView
  | FriendlyImageGenView
  | MonitorToolView

export interface FriendlyToolBuildOptions {
  status?: 'running' | 'done' | 'error' | string
  resultAvailable?: boolean
  errorAvailable?: boolean
  // WebFetch 展示元数据(favicon/标题),由 tool call 透传;缺失时回退正文/host 解析
  webFetchMeta?: WebFetchMeta
  // cloud_pull / cloud_push 的实时传输进度（仅 live 通道）
  progress?: ToolProgressMeta
  // Agent 工具的子会话元数据（live 进度 + 持久化终态）
  subagentMeta?: SubagentMeta
  // A server prompt (a mount approval) gated the call; a text result is the prompt's answer.
  gated?: boolean
  imageGenMeta?: ImageGenMeta
  todoMeta?: TodoMeta
  // Structured backend tool display metadata (display.tool_display).
  toolDisplay?: ToolDisplayMeta
}

const TASK_STOP_TOOL_NAME = 'taskstop'
const CLOUD_PULL_TOOL_NAME = 'cloud_pull'
const CLOUD_PUSH_TOOL_NAME = 'cloud_push'
const CLOUD_DEFAULT_DIR = '/cloud'
const CLOUD_TREE_TOOL_NAME = 'cloud_tree'
const CLOUD_OBJECT_ACTIONS = new Map<string, FriendlyCloudObjectAction>([
  ['get_download_url', 'link'],
  ['get_object_info', 'info'],
  ['delete_object', 'delete'],
])
const CLOUD_OBJECT_DISPLAY_NAMES: Record<
  FriendlyCloudObjectAction,
  FriendlyCloudObjectView['displayName']
> = {
  link: '生成下载链接',
  info: '查看云端文件信息',
  delete: '删除云端文件',
}
const SKILL_TOOL_NAME = 'activate_skill'

// Bash is the shell tool exec_command replaced; history still holds its calls.
const COMMAND_TOOL_NAMES = new Set(['exec_command', 'bash'])
const STDIN_TOOL_NAMES = new Set(['write_stdin', 'writestdin', 'write-stdin'])
const READ_TOOL_NAMES = new Set(['read', 'readfile', 'read_file', 'read-file'])
const WRITE_TOOL_NAMES = new Set(['write', 'writefile', 'write_file', 'write-file'])
const EDIT_TOOL_NAMES = new Set(['edit', 'multiedit', 'multi_edit', 'multi-edit'])
const GREP_TOOL_NAMES = new Set(['grep'])
const GLOB_TOOL_NAMES = new Set(['glob'])
const LIST_TOOL_NAMES = new Set([
  'tree',
  'ls',
  'list',
  'listdir',
  'list_dir',
  'list-dir',
  'listfiles',
  'list_files',
  'list-files',
  'listdirectory',
  'list_directory',
  'list-directory',
])
const WEB_FETCH_TOOL_NAMES = new Set([
  'webfetch',
  'web_fetch',
  'web-fetch',
  'fetchurl',
  'fetch_url',
  'fetch-url',
])
const WEB_SEARCH_TOOL_NAMES = new Set([
  'websearch',
  'web_search',
  'web-search',
  'searchweb',
  'search_web',
  'search-web',
])
const ASK_USER_TOOL_NAMES = new Set(['askuserquestion', 'ask_user_question'])

function isCommandTool(name: string): boolean {
  return COMMAND_TOOL_NAMES.has(normalizeToolName(name))
}

function isStdinTool(name: string): boolean {
  return STDIN_TOOL_NAMES.has(normalizeToolName(name))
}

function isReadTool(name: string): boolean {
  return READ_TOOL_NAMES.has(normalizeToolName(name))
}

export function isReadToolName(name: string): boolean {
  return isReadTool(name)
}

function isWriteTool(name: string): boolean {
  return WRITE_TOOL_NAMES.has(normalizeToolName(name))
}

export function isWriteToolName(name: string): boolean {
  return isWriteTool(name)
}

function isEditTool(name: string): boolean {
  return EDIT_TOOL_NAMES.has(normalizeToolName(name))
}

export function isEditToolName(name: string): boolean {
  return isEditTool(name)
}

function isGrepTool(name: string): boolean {
  return GREP_TOOL_NAMES.has(normalizeToolName(name))
}

function isGlobTool(name: string): boolean {
  return GLOB_TOOL_NAMES.has(normalizeToolName(name))
}

function isListTool(name: string): boolean {
  return LIST_TOOL_NAMES.has(normalizeToolName(name))
}

function isWebFetchTool(name: string): boolean {
  return WEB_FETCH_TOOL_NAMES.has(normalizeToolName(name))
}

function isWebSearchTool(name: string): boolean {
  return WEB_SEARCH_TOOL_NAMES.has(normalizeToolName(name))
}

function getFlexibleStringArrayField(data: Record<string, unknown>, keys: string[]): string[] {
  for (const key of keys) {
    const value = data[key]
    if (Array.isArray(value)) {
      return value
        .filter((item): item is string => typeof item === 'string')
        .map((item) => item.trim())
        .filter(Boolean)
    }
    if (typeof value === 'string') {
      return value
        .split(/[\n,]/)
        .map((item) => item.trim())
        .filter(Boolean)
    }
  }
  return []
}

function normalizeTodoStatus(value: unknown): FriendlyTodoStatus {
  if (value === 'completed' || value === 'done') return 'completed'
  if (value === 'in_progress' || value === 'active' || value === 'running') return 'in_progress'
  return 'pending'
}

function getTodoWritePayload(parsedArgs: unknown): unknown[] | null {
  if (!isPlainObject(parsedArgs) || !Array.isArray(parsedArgs.todos)) return null
  return parsedArgs.todos
}

function buildTodoWriteView(parsedArgs: unknown, todoMeta?: TodoMeta): FriendlyTodoWriteView {
  const argTodos = getTodoWritePayload(parsedArgs)
  const todos: FriendlyTodoItem[] =
    argTodos !== null
      ? argTodos
          .filter(isPlainObject)
          .map((todo, index) => {
            const content = getStringField(todo, ['content', 'title', 'task', 'text']).trim()
            // The backend has no ids: the position is the item's identity. Its text grows
            // while the plan streams, so keying on it would remount the row every chunk.
            const id = getStringField(todo, ['id']).trim() || String(index)
            return {
              id,
              content,
              status: normalizeTodoStatus(todo.status),
            }
          })
          .filter((todo) => todo.content.length > 0)
      : (todoMeta?.todos ?? [])
          .map((todo, index) => ({
            id: String(index),
            content: todo.content.trim(),
            status: todo.status,
          }))
          .filter((todo) => todo.content.length > 0)

  return {
    kind: 'todo-write',
    displayName: '更新计划',
    todos,
  }
}

function buildGlobView(
  parsedArgs: unknown,
  parsedResult: unknown,
  toolDisplay?: GlobToolDisplayMeta
): FriendlyGlobView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  if (toolDisplay) {
    // Never pass structured backend paths through legacy bullet/prefix cleaners.
    const files = (toolDisplay.files ?? []).map((path, index) => ({
      id: `${index}-${path}`,
      path,
    }))
    return {
      kind: 'glob',
      displayName: '查找文件',
      pattern: getStringField(args, ['pattern', 'glob']).trim(),
      path: getStringField(args, ['path']).trim(),
      files,
      fileCount: toolDisplay.total,
      noMatches: toolDisplay.no_matches === true,
      ...(toolDisplay.truncated ? { truncated: true } : {}),
      ...(toolDisplay.display_limited ? { displayLimited: true } : {}),
    }
  }

  const files = getLegacyGlobFilesFromResult(parsedResult)
  const fileCountFromResult = isPlainObject(parsedResult)
    ? getNumberField(parsedResult, ['numFiles', 'fileCount', 'count', 'total'])
    : 0
  const noMatches = legacyGlobHasNoMatches(parsedResult, fileCountFromResult)

  return {
    kind: 'glob',
    displayName: '查找文件',
    pattern: getStringField(args, ['pattern', 'glob']).trim(),
    path: getStringField(args, ['path']).trim(),
    files: files.map((path, index) => ({
      id: `${index}-${path}`,
      path,
    })),
    fileCount: fileCountFromResult || files.length,
    noMatches,
  }
}

function formatListPath(
  rawPath: string,
  forceCloud: boolean
): { displayName: FriendlyListView['displayName']; path: string } {
  if (rawPath.startsWith('space:/')) {
    return { displayName: '查看云端文件', path: cloudLabel(rawPath.slice('space:/'.length)) }
  }
  if (forceCloud) {
    return { displayName: '查看云端文件', path: cloudLabel(rawPath) }
  }
  return { displayName: '列出目录', path: rawPath }
}

function buildListView(
  parsedArgs: unknown,
  parsedResult: unknown,
  options: { isTree?: boolean; forceCloud?: boolean; toolDisplay?: TreeToolDisplayMeta } = {}
): FriendlyListView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  const ignore = getFlexibleStringArrayField(args, ['ignore', 'ignores', 'exclude', 'excludes'])

  if (options.toolDisplay) {
    const td = options.toolDisplay
    const rawPath =
      td.target ||
      getStringField(args, ['path', 'dir', 'directory']).trim() ||
      (options.isTree ? '.' : '')
    const { displayName, path } = formatListPath(rawPath, !!options.forceCloud)
    const entries: FriendlyListEntry[] = (td.entries ?? []).map((entry, index) => ({
      id: `${index}-${entry.path}`,
      name: entry.name,
      path: entry.path,
      isDirectory: entry.is_dir === true,
      depth: entry.depth ?? 0,
      ...(entry.size ? { size: entry.size } : {}),
    }))
    return {
      kind: 'list',
      displayName,
      path,
      ignore,
      entries,
      entryCount: td.total,
      noEntries: td.total === 0 && entries.length === 0 && td.truncated !== true,
      summary: '',
      ...(td.truncated ? { truncated: true } : {}),
      ...(td.display_limited ? { displayLimited: true } : {}),
    }
  }

  const rawPath =
    getStringField(args, ['path', 'dir', 'directory']).trim() || (options.isTree ? '.' : '')
  const { displayName, path } = formatListPath(rawPath, !!options.forceCloud)
  const entries = getLegacyListEntriesFromResult(parsedResult)
  const entryCountFromResult = isPlainObject(parsedResult)
    ? getNumberField(parsedResult, LIST_COUNT_KEYS)
    : 0

  return {
    kind: 'list',
    displayName,
    path,
    ignore,
    entries,
    entryCount: entryCountFromResult || entries.length,
    noEntries: legacyResultHasNoListEntries(parsedResult),
    summary: '',
  }
}

// A failed tool reaches the model as {"error": msg} (the backend's toolErrorHandler),
// shown as text the way the raw result view shows it.
export function getToolResultError(parsedResult: unknown): string {
  return formatValue(extractToolResultError(parsedResult))
}

/** A call's failure: its own error, else an {error} result (how the backend reports a tool error). */
export function getToolCallFailure(
  toolCall: { status: string; error?: string },
  parsedResult: unknown
): string {
  return (toolCall.status === 'error' && toolCall.error) || getToolResultError(parsedResult)
}

function buildCloudTreeView(
  parsedArgs: unknown,
  parsedResult: unknown,
  toolDisplay?: TreeToolDisplayMeta
): FriendlyListView {
  if (toolDisplay) {
    return buildListView(parsedArgs, parsedResult, { forceCloud: true, toolDisplay })
  }
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  const legacy = parseLegacyCloudTreeResult(parsedResult)
  return {
    kind: 'list',
    displayName: '查看云端文件',
    path: cloudLabel(getStringField(args, ['path'])),
    ignore: [],
    entries: legacy?.entries ?? [],
    entryCount: legacy?.entryCount ?? 0,
    noEntries: legacy?.noEntries ?? false,
    summary: legacy?.summary ?? '',
  }
}

function compactWebContent(value: string): string {
  return value
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean)
    .join('\n')
    .trim()
}

function getWebFetchContent(parsedResult: unknown): string {
  if (isPlainObject(parsedResult)) {
    return compactWebContent(
      getStringField(parsedResult, [
        'result',
        'content',
        'text',
        'markdown',
        'body',
        'summary',
        'output',
      ])
    )
  }

  if (typeof parsedResult === 'string' || typeof parsedResult === 'number') {
    return compactWebContent(String(parsedResult))
  }

  return ''
}

function getWebSearchQuery(parsedArgs: unknown, parsedResult: unknown): string {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  const result = isPlainObject(parsedResult) ? parsedResult : {}
  const fromObject =
    getStringField(result, ['query']).trim() || getStringField(args, ['query']).trim()
  if (fromObject) return fromObject

  if (typeof parsedResult !== 'string') return ''
  const match = /^Web search results for query:\s*"([^"]+)"/im.exec(parsedResult)
  return match?.[1]?.trim() ?? ''
}

function resultHasNoWebSearchResults(parsedResult: unknown): boolean {
  if (isPlainObject(parsedResult)) {
    const count = getNumberField(parsedResult, ['count', 'total', 'resultCount', 'numResults'])
    const hasCount = ['count', 'total', 'resultCount', 'numResults'].some(
      (key) => key in parsedResult
    )
    if (hasCount && count === 0) return true
    return getWebSearchResultsFromObject(parsedResult).length === 0 && hasCount
  }

  if (typeof parsedResult === 'string') {
    // Hits come on a Links line; older answers with none just left it out.
    return (
      /No links found|No results found|Found 0 results/i.test(parsedResult) ||
      (/^Web search results for query:/i.test(parsedResult) && !/^Links:/im.test(parsedResult))
    )
  }

  return false
}

function buildWebSearchView(
  parsedArgs: unknown,
  parsedResult: unknown,
  toolDisplay?: WebSearchToolDisplayMeta
): FriendlyWebSearchView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  if (toolDisplay) {
    // Reuse getWebSearchResultsFromObject so HTTP(S) sanitization and URL deduplication apply uniformly.
    const results = getWebSearchResultsFromObject({ results: toolDisplay.results ?? [] })
    return {
      kind: 'web-search',
      displayName: '搜索网页',
      query: toolDisplay.query || getStringField(args, ['query']).trim(),
      allowedDomains: getFlexibleStringArrayField(args, ['allowed_domains', 'allowedDomains']),
      blockedDomains: getFlexibleStringArrayField(args, ['blocked_domains', 'blockedDomains']),
      results,
      resultCount: toolDisplay.result_count,
      noResults: toolDisplay.result_count === 0 && results.length === 0,
      ...(toolDisplay.truncated ? { truncated: true } : {}),
      ...(toolDisplay.display_limited ? { displayLimited: true } : {}),
    }
  }

  const results = isPlainObject(parsedResult)
    ? getWebSearchResultsFromObject(parsedResult)
    : typeof parsedResult === 'string'
      ? getWebSearchResultsFromString(parsedResult)
      : []

  const resultCountFromObject = isPlainObject(parsedResult)
    ? getNumberField(parsedResult, ['count', 'total', 'resultCount', 'numResults'])
    : 0

  return {
    kind: 'web-search',
    displayName: '搜索网页',
    query: getWebSearchQuery(parsedArgs, parsedResult),
    allowedDomains: getFlexibleStringArrayField(args, ['allowed_domains', 'allowedDomains']),
    blockedDomains: getFlexibleStringArrayField(args, ['blocked_domains', 'blockedDomains']),
    results,
    resultCount: resultCountFromObject || results.length,
    noResults: resultHasNoWebSearchResults(parsedResult),
  }
}

function buildWebExcerpt(content: string): string {
  if (content.length <= 360) return content
  return `${content.slice(0, 357).trimEnd()}...`
}

// 标题保底：从正文 markdown 提取首个 H1（# 标题 或 setext === 下划线）。
// 零网络、对所有 fetch backend 通用 —— 后端没给 title 时用它,再不行才回退 host。
function extractTitleFromContent(content: string): string {
  for (const raw of content.split('\n')) {
    const line = raw.trim()
    const atx = /^#\s+(.+?)\s*#*$/.exec(line)
    if (atx?.[1]) return atx[1].trim()
  }
  return ''
}

function resultHasNoWebContent(parsedResult: unknown): boolean {
  if (isPlainObject(parsedResult)) {
    const hasContentKey = [
      'result',
      'content',
      'text',
      'markdown',
      'body',
      'summary',
      'output',
    ].some((key) => key in parsedResult)
    return hasContentKey && getWebFetchContent(parsedResult) === ''
  }

  return typeof parsedResult === 'string' && parsedResult.trim() === ''
}

function buildWebFetchView(
  parsedArgs: unknown,
  parsedResult: unknown,
  meta?: WebFetchMeta
): FriendlyWebFetchView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  const result = isPlainObject(parsedResult) ? parsedResult : {}
  const argUrl = getStringField(args, ['url', 'uri', 'href']).trim()
  const resultUrl = getStringField(result, ['url']).trim()
  // 优先级:后端元数据 → 结果 JSON → 入参
  const url = meta?.url?.trim() || resultUrl || argUrl
  const content = getWebFetchContent(parsedResult)

  // 标题优先级:后端 title → 结果 JSON title → 正文首个 H1 → ''(组件再回退 host)
  const title =
    meta?.title?.trim() ||
    getStringField(result, ['title']).trim() ||
    extractTitleFromContent(content)

  return {
    kind: 'web-fetch',
    displayName: '访问网页',
    url,
    host: meta?.host?.trim() || getUrlHost(url),
    prompt: getStringField(args, ['prompt', 'query', 'instruction', 'instructions']).trim(),
    title,
    favicon: meta?.favicon?.trim() || '',
    content,
    excerpt: buildWebExcerpt(content),
    noContent: resultHasNoWebContent(parsedResult),
  }
}

// Walks headerLines newlines in O(headerLines) without allocating a split array.
// Returns null when a spilled preview ended before the full header completed.
// Preserves trailing whitespace and CRLF verbatim.
function sliceAfterHeaderLines(text: string, headerLines: number): string | null {
  if (headerLines <= 0) return text
  let pos = 0
  for (let i = 0; i < headerLines; i++) {
    const nl = text.indexOf('\n', pos)
    if (nl < 0) return null
    pos = nl + 1
  }
  return text.slice(pos)
}

interface CommandOutcomeFields extends LegacyExecResult {
  aborted?: boolean
  lost?: boolean
}

function execResultFromDisplay(
  display: CommandToolDisplayMeta,
  parsedResult: unknown
): CommandOutcomeFields {
  const text = typeof parsedResult === 'string' ? parsedResult : ''
  let output: string
  if (display.header_lines !== undefined) {
    output = sliceAfterHeaderLines(text, display.header_lines) ?? text
  } else {
    output = parseLegacyExecResult(text)?.output ?? text
  }
  return {
    notes: display.notes ? [...display.notes] : [],
    exited: display.exited,
    exitCode: display.exit_code !== undefined ? String(display.exit_code) : '',
    output,
    savedPath: display.saved_path ?? '',
    ...(display.aborted ? { aborted: true } : {}),
    ...(display.lost ? { lost: true } : {}),
  }
}

function buildCommandView(
  parsedArgs: unknown,
  parsedResult: unknown,
  toolDisplay?: CommandToolDisplayMeta
): FriendlyCommandView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  return {
    kind: 'command',
    displayName: '运行命令',
    description: getStringField(args, ['description']).trim(),
    command: getStringField(args, ['cmd', 'command']).trim(),
    workdir: getStringField(args, ['workdir']).trim(),
    ...(toolDisplay
      ? execResultFromDisplay(toolDisplay, parsedResult)
      : legacyResultAsExec(parsedResult)),
  }
}

// escapeStdin renders what was typed: ⏎ for Enter (\r, \n or \r\n), ^C-style
// for other control bytes, so a bare interrupt is still visible.
export function escapeStdin(chars: string): string {
  let out = ''
  for (const ch of chars.replace(/\r\n/g, '\n')) {
    const code = ch.charCodeAt(0)
    if (ch === '\n' || ch === '\r') out += '⏎'
    else if (ch === '\t') out += '⇥'
    else if (code < 0x20) out += `^${String.fromCharCode(code + 0x40)}`
    else if (code === 0x7f) out += '^?'
    else out += ch
  }
  return out
}

const STDIN_DISPLAY_NAMES: Record<FriendlyStdinAction, FriendlyStdinView['displayName']> = {
  write: '向后台命令输入',
  poll: '查看后台命令输出',
  stop: '停止后台命令',
}

function buildSessionView(
  action: FriendlyStdinAction,
  sessionId: string,
  chars: string,
  result: CommandOutcomeFields
): FriendlyStdinView {
  return {
    kind: 'stdin',
    action,
    displayName: STDIN_DISPLAY_NAMES[action],
    sessionId,
    shortId: sessionId.slice(0, 8),
    input: escapeStdin(chars),
    hasInput: chars !== '',
    exited: result.exited,
    exitCode: result.exitCode,
    output: result.output,
    savedPath: result.savedPath,
    ...(result.aborted ? { aborted: true } : {}),
    ...(result.lost ? { lost: true } : {}),
  }
}

function buildStdinView(
  parsedArgs: unknown,
  parsedResult: unknown,
  toolDisplay?: CommandToolDisplayMeta
): FriendlyStdinView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  const chars = typeof args.chars === 'string' ? args.chars : ''
  if (toolDisplay) {
    const action: FriendlyStdinAction =
      toolDisplay.action === 'write' || toolDisplay.action === 'poll'
        ? toolDisplay.action
        : chars
          ? 'write'
          : 'poll'
    const sessionId = toolDisplay.session_id || getStringField(args, ['session_id']).trim()
    return buildSessionView(
      action,
      sessionId,
      chars,
      execResultFromDisplay(toolDisplay, parsedResult)
    )
  }
  return buildSessionView(
    chars ? 'write' : 'poll',
    getStringField(args, ['session_id']).trim(),
    chars,
    legacyResultAsExec(parsedResult)
  )
}

// Only a stopped exec_command session answers in the exec layout; any other
// task's TaskStop result is a task record (buildTaskStopView).
function buildSessionStopView(
  parsedArgs: unknown,
  parsedResult: unknown,
  toolDisplay?: CommandToolDisplayMeta
): FriendlyStdinView | null {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  if (toolDisplay?.action === 'stop') {
    const sessionId = toolDisplay.session_id || getStringField(args, ['task_id']).trim()
    return buildSessionView('stop', sessionId, '', execResultFromDisplay(toolDisplay, parsedResult))
  }
  const result = typeof parsedResult === 'string' ? parseLegacyExecResult(parsedResult) : null
  if (!result) return null
  return buildSessionView('stop', getStringField(args, ['task_id']).trim(), '', result)
}

const READ_TRUNCATED_BANNER = '[Truncated: PARTIAL view'

// Strips ONLY the exact expected "${startLine + idx}\t" prefix per line without
// trimEnd() dropping trailing blank lines, capped at expectedLines.
function parseStructuredReadLines(
  rawContent: string,
  startLine: number,
  expectedLines: number
): FriendlyReadLine[] {
  if (!rawContent || expectedLines <= 0) return []
  const rawLines = rawContent.split(/\r?\n/)
  if (rawLines.length > expectedLines && rawLines.at(-1) === '') {
    rawLines.pop()
  }
  const lines: FriendlyReadLine[] = []
  const baseLine = startLine > 0 ? startLine : 1
  for (let i = 0; i < rawLines.length && lines.length < expectedLines; i++) {
    const line = rawLines[i] ?? ''
    if (line.startsWith(READ_TRUNCATED_BANNER)) break
    const lineNumber = String(baseLine + lines.length)
    const exactPrefix = `${lineNumber}\t`
    if (line.startsWith(exactPrefix)) {
      const text = line.slice(exactPrefix.length)
      lines.push({ id: `${lines.length}-${lineNumber}-${text}`, lineNumber, text })
    } else {
      lines.push({ id: `${lines.length}--${line}`, lineNumber: '', text: line })
    }
  }
  return lines
}

function buildReadView(
  parsedArgs: unknown,
  parsedResult: unknown,
  toolDisplay?: ReadToolDisplayMeta
): FriendlyReadView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  if (toolDisplay) {
    const rawContent = typeof parsedResult === 'string' ? parsedResult : ''
    const startLine = toolDisplay.start_line ?? getNumberField(args, ['offset'])
    const unchanged = toolDisplay.unchanged === true
    const numLines = toolDisplay.num_lines ?? 0
    const lines = unchanged ? [] : parseStructuredReadLines(rawContent, startLine, numLines)
    return {
      kind: 'read',
      displayName: '读取文件',
      filePath:
        toolDisplay.target || getStringField(args, ['file_path', 'filePath', 'path']).trim(),
      offset: getStringField(args, ['offset']).trim(),
      limit: getStringField(args, ['limit']).trim(),
      type: unchanged ? 'file_unchanged' : '',
      startLine,
      numLines,
      totalLines: toolDisplay.total_lines ?? 0,
      content: rawContent,
      lines,
      unchanged,
    }
  }

  const result = isPlainObject(parsedResult) ? parsedResult : null

  const resultContent = result ? getStringField(result, ['content']).trimEnd() : ''
  const stringContent = typeof parsedResult === 'string' ? parsedResult.trimEnd() : ''
  const content = resultContent || stringContent
  const startLine =
    (result ? getNumberField(result, ['start_line', 'startLine']) : 0) ||
    getNumberField(args, ['offset'])
  const lines = content ? parseLegacyReadLines(content, startLine) : []
  const type = result ? getStringField(result, ['type']).trim() : ''

  return {
    kind: 'read',
    displayName: '读取文件',
    filePath:
      (result ? getStringField(result, ['file_path', 'filePath']).trim() : '') ||
      getStringField(args, ['file_path', 'filePath', 'path']).trim(),
    offset: getStringField(args, ['offset']).trim(),
    limit: getStringField(args, ['limit']).trim(),
    type,
    startLine,
    numLines: (result ? getNumberField(result, ['num_lines', 'numLines']) : 0) || lines.length,
    totalLines: result ? getNumberField(result, ['total_lines', 'totalLines']) : 0,
    content,
    lines,
    unchanged: type === 'file_unchanged' || /^File unchanged/i.test(content),
  }
}

function getWriteContent(args: Record<string, unknown>): { content: string; hasContent: boolean } {
  for (const key of ['content', 'body', 'text', 'data']) {
    if (!(key in args)) continue
    const value = args[key]
    if (typeof value === 'string') return { content: value, hasContent: true }
    if (typeof value === 'number') return { content: String(value), hasContent: true }
  }
  return { content: '', hasContent: false }
}

export function buildWriteLines(content: string): FriendlyWriteLine[] {
  if (!content) return []
  const normalizedContent = content.replace(/\r\n/g, '\n').replace(/\n$/, '')
  if (!normalizedContent) return []
  return normalizedContent.split('\n').map((text, index) => ({
    id: String(index + 1),
    lineNumber: String(index + 1),
    text,
  }))
}

function buildWriteView(parsedArgs: unknown, parsedResult: unknown): FriendlyWriteView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  const filePath = getStringField(args, ['file_path', 'filePath', 'path']).trim()
  const { content, hasContent } = getWriteContent(args)
  const lines = buildWriteLines(content)
  const resultSummary = isPlainObject(parsedResult)
    ? getStringField(parsedResult, ['message', 'summary', 'content']).trim()
    : typeof parsedResult === 'string'
      ? parsedResult.trim()
      : ''

  return {
    kind: 'write',
    displayName: '写入文件',
    filePath,
    fileName: getFileName(filePath),
    content,
    lineCount: lines.length,
    lines,
    hasContent,
    resultSummary,
  }
}

function getFileName(path: string): string {
  const parts = path.split(/[\\/]+/).filter(Boolean)
  return parts.at(-1) || path
}

function compactEditSnippet(value: string): string {
  const text = value
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean)
    .join(' ')
    .replace(/\s+/g, ' ')
    .trim()

  if (!text) return ''
  return text.length > 48 ? `${text.slice(0, 45)}...` : text
}

function buildEditSummary(oldLines: number, newLines: number): string {
  if (oldLines > 0 && newLines > 0) {
    return oldLines === newLines ? `${oldLines} 行替换` : `${oldLines} 行改为 ${newLines} 行`
  }
  if (newLines > 0) return `插入 ${newLines} 行`
  if (oldLines > 0) return `删除 ${oldLines} 行`
  return '修改内容'
}

export function toEditLines(lines: string[], start: number, prefix: string): FriendlyEditLine[] {
  return lines.map((text, index) => ({
    id: `${prefix}-${index}`,
    lineNumber: start > 0 ? String(start + index) : '',
    text,
  }))
}

function normalizeEditItem(rawEdit: Record<string, unknown>, index: number): FriendlyEditItem {
  const oldString = getStringField(rawEdit, ['old_string', 'oldString', 'old'])
  const newString = getStringField(rawEdit, ['new_string', 'newString', 'new'])
  const hasNew = ['new_string', 'newString', 'new'].some((key) => typeof rawEdit[key] === 'string')
  const { oldLines, newLines } = splitEditStrings(oldString, newString, { hasNew })
  const oldPreview = compactEditSnippet(oldString)
  const newPreview = compactEditSnippet(newString)
  const startLine = getNumberField(rawEdit, [
    'line_number',
    'lineNumber',
    'start_line',
    'startLine',
    'line',
  ])

  return {
    id: `${index}-${oldPreview}-${newPreview}`,
    index: index + 1,
    startLine,
    oldString,
    newString,
    oldLines: toEditLines(oldLines, startLine, `${index}-old`),
    newLines: toEditLines(newLines, startLine, `${index}-new`),
    oldPreview,
    newPreview,
    summary: buildEditSummary(oldLines.length, newLines.length),
    replaceAll: getBooleanField(rawEdit, ['replace_all', 'replaceAll']),
  }
}

function buildEditView(parsedArgs: unknown, parsedResult: unknown): FriendlyEditView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  const rawEdits = Array.isArray(args.edits) ? args.edits.filter(isPlainObject) : [args]
  const edits = rawEdits
    .map(normalizeEditItem)
    .filter((edit) => edit.oldString.length > 0 || edit.newString.length > 0)
  const filePath = getStringField(args, ['file_path', 'filePath', 'path']).trim()
  const resultSummary = isPlainObject(parsedResult)
    ? getStringField(parsedResult, ['message', 'summary', 'content']).trim()
    : typeof parsedResult === 'string'
      ? parsedResult.trim()
      : ''

  return {
    kind: 'edit',
    displayName: '编辑文件',
    filePath,
    fileName: getFileName(filePath),
    editCount: edits.length,
    edits,
    resultSummary,
  }
}

export function isAskUserTool(name: string): boolean {
  return ASK_USER_TOOL_NAMES.has(normalizeToolName(name))
}

function buildAskUserView(parsedArgs: unknown): FriendlyAskUserView {
  return { kind: 'ask-user', displayName: '提问', questions: parseAskUserQuestions(parsedArgs) }
}

// Bytes track real transfer time better than file counts (one large file vs many small ones).
export function cloudSyncPercent(progress: ToolProgressMeta | undefined): number | null {
  if (!progress) return null
  const ratio =
    progress.total_bytes > 0
      ? progress.bytes / progress.total_bytes
      : progress.total > 0
        ? progress.done / progress.total
        : null
  return ratio === null ? null : Math.min(100, Math.max(0, Math.round(ratio * 100)))
}

function getCloudSyncDirection(name: string): FriendlyCloudSyncDirection | null {
  const normalized = normalizeToolName(name)
  if (normalized === CLOUD_PULL_TOOL_NAME) return 'pull'
  if (normalized === CLOUD_PUSH_TOOL_NAME) return 'push'
  return null
}

function cloudLabel(path: string): string {
  const trimmed = path.trim().replace(/^\/+/, '')
  return trimmed ? `云端/${trimmed}` : '云端'
}

// Mirrors doCloudPush: paths under /cloud/ map to the same cloud path, others to their base name.
function inferCloudPushDest(path: string): string {
  const prefix = `${CLOUD_DEFAULT_DIR}/`
  if (path.startsWith(prefix)) return path.slice(prefix.length)
  return path.split('/').filter(Boolean).at(-1) ?? ''
}

function buildCloudSyncView(
  direction: FriendlyCloudSyncDirection,
  parsedArgs: unknown,
  parsedResult: unknown,
  progress: ToolProgressMeta | undefined
): FriendlyCloudSyncView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  const result = isPlainObject(parsedResult) ? parsedResult : null
  const path = getStringField(args, ['path']).trim()
  const dest = getStringField(args, ['dest']).trim()

  let source: string
  let target: string
  if (direction === 'pull') {
    source = cloudLabel(path)
    target = (result && getStringField(result, ['dest']).trim()) || dest || CLOUD_DEFAULT_DIR
  } else {
    source = path
    const cloudPath =
      (result && getStringField(result, ['cloud_path']).trim()) ||
      dest ||
      (path ? inferCloudPushDest(path) : '')
    target = cloudLabel(cloudPath)
  }

  const files = result
    ? getStringField(result, ['details'])
        .split('\n')
        .map((line) => line.trim())
        .filter((line) => line && !line.startsWith('... and '))
    : []

  return {
    kind: 'cloud-sync',
    displayName: direction === 'pull' ? '拉取云端文件' : '推送到云端',
    direction,
    source,
    target,
    hasResult: result !== null,
    newCount: result ? getNumberField(result, ['new']) : 0,
    updatedCount: result ? getNumberField(result, ['updated']) : 0,
    unchangedCount: result ? getNumberField(result, ['unchanged']) : 0,
    errorCount: result ? getNumberField(result, ['errors']) : 0,
    files,
    createdEnvironment: !!result && !!getStringField(result, ['created_env_id']),
    ...(progress ? { progress } : {}),
  }
}

// Structured skill metadata is used directly (never XML-unescaped); legacy results
// fall back to parsing the <skill_content> XML document.
function buildSkillView(
  parsedArgs: unknown,
  parsedResult: unknown,
  toolDisplay?: SkillToolDisplayMeta
): FriendlySkillView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  if (toolDisplay) {
    const directory = toolDisplay.directory ?? ''
    const resources = toolDisplay.resources ? [...toolDisplay.resources] : []
    return {
      kind: 'skill',
      displayName: '启用技能',
      name: toolDisplay.target || getStringField(args, ['name']),
      directory,
      resources,
      hasResult: true,
      hasBundle: toolDisplay.has_bundle === true || !!directory || resources.length > 0,
    }
  }

  const view: FriendlySkillView = {
    kind: 'skill',
    displayName: '启用技能',
    name: getStringField(args, ['name']),
    directory: '',
    resources: [],
    hasResult: false,
    hasBundle: false,
  }
  const legacy = parseLegacySkillResult(parsedResult)
  if (!legacy) return view
  view.hasResult = true
  view.name = legacy.name || view.name
  view.directory = legacy.directory
  view.resources = legacy.resources
  view.hasBundle = !!view.directory || view.resources.length > 0
  return view
}

// The model may pass the full key; the user's "u/<id>/" prefix is not theirs to see.
function stripUserS3Prefix(key: string): string {
  return key.trim().replace(/^u\/[^/]+\//, '')
}

function getSafeHttpUrl(value: string): string {
  try {
    const url = new URL(value)
    return url.protocol === 'https:' || url.protocol === 'http:' ? url.href : ''
  } catch {
    return ''
  }
}

// Results: link {url, expires_in}, info {key, size, content_type, mod_time},
// delete {success}; any of them may be {error}.
function buildCloudObjectView(
  action: FriendlyCloudObjectAction,
  parsedArgs: unknown,
  parsedResult: unknown
): FriendlyCloudObjectView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  const result = isPlainObject(parsedResult) ? parsedResult : {}
  const url = getSafeHttpUrl(getStringField(result, ['url']))
  const key = getStringField(result, ['key']) || getStringField(args, ['s3_key'])
  const hasResult =
    action === 'link'
      ? !!url
      : action === 'info'
        ? 'size' in result && 'key' in result
        : result.success === true
  return {
    kind: 'cloud-object',
    displayName: CLOUD_OBJECT_DISPLAY_NAMES[action],
    action,
    path: key ? cloudLabel(stripUserS3Prefix(key)) : '',
    url,
    host: getUrlHost(url),
    expiresInSeconds: getNumberField(result, ['expires_in']),
    size: getNumberField(result, ['size']),
    contentType: getStringField(result, ['content_type']),
    modTime: getStringField(result, ['mod_time']),
    hasResult,
  }
}

// Result is the BackgroundTask {id, tool, status, cancel_requested_at?, ...}, or {error}.
function buildTaskStopView(parsedArgs: unknown, parsedResult: unknown): FriendlyTaskStopView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  const result = isPlainObject(parsedResult) ? parsedResult : {}
  const taskId = getStringField(result, ['id']) || getStringField(args, ['task_id'])
  return {
    kind: 'task-stop',
    displayName: '停止后台任务',
    taskId,
    shortId: taskId.slice(0, 8),
    tool: getStringField(result, ['tool']),
    status: getStringField(result, ['status']),
    cancelRequested: !!getStringField(result, ['cancel_requested_at']),
  }
}

const AGENT_TOOL_NAME = 'agent'
const AGENT_STATUSES = new Set<FriendlyAgentStatus>([
  'completed',
  'max_iterations',
  'cancelled',
  'error',
])

function toAgentStatus(value: string | undefined): FriendlyAgentStatus | null {
  return value && AGENT_STATUSES.has(value as FriendlyAgentStatus)
    ? (value as FriendlyAgentStatus)
    : null
}

// The Agent tool result is written for the model; the card shows only its final
// message (<result>) and error line. Status and links come from the metadata.
export function parseAgentResult(text: string): { result: string; error: string } {
  const result = /<result>\n?([\s\S]*?)\n?<\/result>/.exec(text)?.[1] ?? ''
  const error = /^error: (.*)$/m.exec(text.split('\n\n')[0] ?? '')?.[1] ?? ''
  return { result: result.trim(), error: error.trim() }
}

function buildAgentView(
  parsedArgs: unknown,
  parsedResult: unknown,
  options: FriendlyToolBuildOptions
): FriendlyAgentView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  const meta = options.subagentMeta
  const parsed =
    typeof parsedResult === 'string' ? parseAgentResult(parsedResult) : { result: '', error: '' }
  let status: FriendlyAgentStatus
  if (options.status === 'running') status = 'running'
  else if (options.status === 'error') status = 'error'
  else status = toAgentStatus(meta?.status) ?? 'unknown'
  const session = getStringField(args, ['session_id']).trim()
  return {
    kind: 'agent',
    displayName: session ? '发消息' : '子 Agent',
    description: getStringField(args, ['description']).trim(),
    prompt: getStringField(args, ['prompt']).trim(),
    agentId: getStringField(args, ['agent_id']).trim(),
    fork: args.fork === true,
    continuedSessionId: session,
    backgroundWorkPending: meta?.background_work_pending === true,
    status,
    round: options.progress?.round ?? 0,
    agentName: meta?.agent_name ?? '',
    result: parsed.result,
    error: parsed.error,
  }
}

export function buildFriendlyToolView(
  toolName: string,
  parsedArgs: unknown,
  parsedResult?: unknown,
  options: FriendlyToolBuildOptions = {}
): FriendlyToolView | null {
  const requireComplete =
    (options.status === 'error' && options.errorAvailable === true) ||
    (options.status === 'done' && options.resultAvailable === true)
  const hasResultError = !!getToolResultError(parsedResult)
  // A done call whose result is neither its contract nor {error} falls back to raw.
  const settled = requireComplete && options.status === 'done' && !hasResultError
  // Only settled, non-error calls consume structured toolDisplay metadata so
  // streaming args and error states keep exact lifecycle precedence.
  const toolDisplay = settled ? options.toolDisplay : undefined

  if (isTodoWriteToolName(toolName)) {
    const view = buildTodoWriteView(parsedArgs, options.todoMeta)
    return requireComplete && getTodoWritePayload(parsedArgs) === null && !options.todoMeta
      ? null
      : view
  }

  if (isCommandTool(toolName)) {
    const commandDisplay =
      toolDisplay?.kind === 'command' && !toolDisplay.action ? toolDisplay : undefined
    const view = buildCommandView(parsedArgs, parsedResult, commandDisplay)
    return requireComplete && !view.command ? null : view
  }

  if (isStdinTool(toolName)) {
    const stdinDisplay =
      toolDisplay?.kind === 'command' &&
      (toolDisplay.action === 'write' || toolDisplay.action === 'poll')
        ? toolDisplay
        : undefined
    const view = buildStdinView(parsedArgs, parsedResult, stdinDisplay)
    return requireComplete && !view.sessionId ? null : view
  }

  if (isReadTool(toolName)) {
    const readDisplay = toolDisplay?.kind === 'read' ? toolDisplay : undefined
    const view = buildReadView(parsedArgs, parsedResult, readDisplay)
    if (requireComplete && !view.filePath) return null
    // A failed read has no content but is complete: it shows as the file plus its error.
    if (settled && !readDisplay && !view.content && !view.unchanged) return null
    return view
  }

  if (isWriteTool(toolName)) {
    const view = buildWriteView(parsedArgs, parsedResult)
    if (requireComplete && (!view.filePath || !view.hasContent)) return null
    return view
  }

  if (isEditTool(toolName)) {
    const view = buildEditView(parsedArgs, parsedResult)
    if (requireComplete && (!view.filePath || view.editCount === 0)) return null
    return view
  }

  if (isGrepTool(toolName)) {
    const grepDisplay = toolDisplay?.kind === 'grep' ? toolDisplay : undefined
    const structured = grepDisplay ? buildGrepResultFromDisplay(parsedArgs, grepDisplay) : null
    const result =
      structured ??
      (typeof parsedResult === 'string' ? parseGrepResult(parsedArgs, parsedResult) : null)
    const view = buildGrepView(parsedArgs, result, structured ? grepDisplay?.mode : undefined)
    if (requireComplete && !view.pattern) return null
    if (settled && !result) return null
    return view
  }

  if (isGlobTool(toolName)) {
    const globDisplay = toolDisplay?.kind === 'glob' ? toolDisplay : undefined
    const view = buildGlobView(parsedArgs, parsedResult, globDisplay)
    if (requireComplete && !view.pattern) return null
    if (
      requireComplete &&
      options.status === 'done' &&
      !globDisplay &&
      view.files.length === 0 &&
      !view.noMatches
    ) {
      return null
    }
    return view
  }

  const normalizedName = normalizeToolName(toolName)

  if (isListTool(toolName)) {
    const treeDisplay = toolDisplay?.kind === 'tree' ? toolDisplay : undefined
    const view = buildListView(parsedArgs, parsedResult, {
      isTree: normalizedName === 'tree',
      toolDisplay: treeDisplay,
    })
    if (requireComplete && !view.path) return null
    if (
      requireComplete &&
      options.status === 'done' &&
      !treeDisplay &&
      view.entries.length === 0 &&
      !view.noEntries
    ) {
      return null
    }
    return view
  }

  if (isWebFetchTool(toolName)) {
    const view = buildWebFetchView(parsedArgs, parsedResult, options.webFetchMeta)
    if (requireComplete && !view.url) return null
    if (settled && !view.content && !view.noContent) return null
    return view
  }

  if (isAskUserTool(toolName)) {
    const view = buildAskUserView(parsedArgs)
    return requireComplete && view.questions.length === 0 ? null : view
  }

  const cloudDirection = getCloudSyncDirection(toolName)
  if (cloudDirection) {
    const view = buildCloudSyncView(cloudDirection, parsedArgs, parsedResult, options.progress)
    if (requireComplete && cloudDirection === 'push' && !view.source) return null
    if (requireComplete && options.status === 'done' && !view.hasResult) return null
    return view
  }

  if (normalizedName === CLOUD_TREE_TOOL_NAME) {
    const treeDisplay = toolDisplay?.kind === 'tree' ? toolDisplay : undefined
    const view = buildCloudTreeView(parsedArgs, parsedResult, treeDisplay)
    return settled && !treeDisplay && view.entries.length === 0 && !view.noEntries ? null : view
  }

  const cloudObjectAction = CLOUD_OBJECT_ACTIONS.get(normalizedName)
  if (cloudObjectAction) {
    const view = buildCloudObjectView(cloudObjectAction, parsedArgs, parsedResult)
    return settled && !view.hasResult ? null : view
  }

  if (normalizedName === SKILL_TOOL_NAME) {
    const skillDisplay = toolDisplay?.kind === 'skill' ? toolDisplay : undefined
    const view = buildSkillView(parsedArgs, parsedResult, skillDisplay)
    return settled && !view.hasResult ? null : view
  }

  if (normalizedName === TASK_STOP_TOOL_NAME) {
    const stopDisplay =
      toolDisplay?.kind === 'command' && toolDisplay.action === 'stop' ? toolDisplay : undefined
    const session = buildSessionStopView(parsedArgs, parsedResult, stopDisplay)
    if (session) return session
    const view = buildTaskStopView(parsedArgs, parsedResult)
    return settled && !view.status ? null : view
  }

  if (normalizedName === AGENT_TOOL_NAME) {
    const view = buildAgentView(parsedArgs, parsedResult, options)
    if (requireComplete && !view.prompt) return null
    return view
  }

  if (isWebSearchTool(toolName)) {
    const searchDisplay = toolDisplay?.kind === 'web_search' ? toolDisplay : undefined
    const view = buildWebSearchView(parsedArgs, parsedResult, searchDisplay)
    if (requireComplete && !view.query) return null
    if (settled && view.results.length === 0 && !view.noResults) return null
    return view
  }

  const unifiedFileView = buildUnifiedFileToolView(normalizedName, parsedArgs, parsedResult, {
    status: options.status,
    requireComplete,
    settled,
    progress: options.progress,
    toolDisplay,
  })
  if (unifiedFileView) return unifiedFileView

  return (
    buildEnvironmentToolView(toolName, parsedArgs, parsedResult, {
      settled,
      gated: options.gated,
    }) ??
    buildImageToolView(toolName, parsedArgs, parsedResult, options.imageGenMeta) ??
    buildSessionToolView(toolName, parsedArgs, parsedResult) ??
    buildMonitorToolView(toolName, parsedArgs, parsedResult, settled, requireComplete)
  )
}
