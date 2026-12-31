import {
  normalizeRunStartedImageParams,
  type ImageGenMeta,
  type MessageImageItem,
} from '@/shared/models/imageCapabilities'
import {
  isAskUserStatus,
  type AskUserAnswer,
  type AskUserKind,
  type AskUserMeta,
  type AskUserPrompt,
  type AskUserPromptOption,
  type AskUserQuestionOption,
  type AskUserQuestionSpec,
  type BackgroundTaskMeta,
  type CommandToolDisplayMeta,
  type DeleteToolDisplayMeta,
  type GlobToolDisplayMeta,
  type GrepCountDisplayItem,
  type GrepLineDisplayItem,
  type GrepToolDisplayMeta,
  type ReadToolDisplayMeta,
  type SkillToolDisplayMeta,
  type SubagentMeta,
  type SystemReminder,
  type TodoActionKind,
  type TodoMeta,
  type TodoMetaItem,
  type TodoStepRef,
  type ToolCallState,
  type ToolDisplayMeta,
  type ToolOutputMeta,
  type TreeDisplayEntry,
  type TreeToolDisplayMeta,
  type WebFetchMeta,
  type WebSearchDisplayHit,
  type WebSearchToolDisplayMeta,
} from '../types'

export const displayRecord = (value: unknown): Record<string, unknown> | undefined =>
  value && typeof value === 'object' && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : undefined

export function parseBackgroundTaskMeta(value: unknown): BackgroundTaskMeta | undefined {
  const meta = displayRecord(value)
  if (meta?.status !== 'running' || typeof meta.task_id !== 'string' || !meta.task_id)
    return undefined
  return { task_id: meta.task_id, status: 'running' }
}

// An image's img src: its link, or its base64 as a data URL; '' without either.
export function imageSrc(image: unknown): string {
  const value = displayRecord(image)
  if (typeof value?.url === 'string' && value.url) return value.url
  const base64 =
    typeof value?.base64data === 'string' && value.base64data
      ? value.base64data
      : typeof value?.data === 'string' && value.data
        ? value.data
        : ''
  if (!base64) return ''
  const rawMime =
    typeof value?.mime_type === 'string' && value.mime_type
      ? value.mime_type
      : typeof value?.mime === 'string' && value.mime
        ? value.mime
        : ''
  const mime = rawMime || 'image/png'
  return `data:${mime};base64,${base64}`
}

// A tool result's images in the live event, shaped like image_content.
export function parseToolImages(value: unknown): string[] {
  return Array.isArray(value) ? value.map(imageSrc).filter(Boolean) : []
}

const optionalString = (v: unknown): string | undefined =>
  typeof v === 'string' && v.length > 0 ? v : undefined

// Reads a native wire.Image part or live image_content / tool_result_metadata image item.
// Keeps failed-sign items (empty src) when durable s3Key or ref is present so the UI can
// render a neutral expired placeholder + Refresh button instead of silently dropping them.
// The references are the server's: an image without a stored key has no ref, and the
// client never numbers one itself.
export function parseImageItem(image: unknown): MessageImageItem | undefined {
  const value = displayRecord(image)
  const src = imageSrc(image)
  const extra = displayRecord(value?.extra)
  const s3Key =
    optionalString(value?.s3_key) ?? optionalString(value?.key) ?? optionalString(extra?.s3_key)
  const fileId = optionalString(value?.file_id) ?? optionalString(extra?.file_id)
  const mimeType = optionalString(value?.mime_type) ?? optionalString(value?.mime)
  const name = optionalString(value?.name)
  const size =
    typeof value?.size === 'number' && Number.isFinite(value.size) && value.size >= 0
      ? value.size
      : undefined
  const ref = optionalString(value?.ref) ?? optionalString(extra?.ref)
  const sourceRef = optionalString(value?.source_ref) ?? optionalString(extra?.source_ref)
  const originKey = optionalString(value?.origin_key)
  const deleted = value?.deleted === true
  if (!src && !s3Key && !ref && !deleted) return undefined
  return {
    src: deleted ? '' : src,
    ...(s3Key ? { s3Key } : {}),
    ...(fileId ? { fileId } : {}),
    ...(mimeType ? { mimeType } : {}),
    ...(name ? { name } : {}),
    ...(size !== undefined ? { size } : {}),
    ...(ref ? { ref } : {}),
    ...(sourceRef ? { sourceRef } : {}),
    ...(originKey ? { originKey } : {}),
    ...(deleted ? { deleted: true } : {}),
  }
}

export function parseToolImageItems(value: unknown): MessageImageItem[] {
  if (!Array.isArray(value)) return []
  return value
    .map((item) => parseImageItem(item))
    .filter((item): item is MessageImageItem => !!item)
}

export function resolveImageItems(
  images?: readonly string[],
  imageItems?: readonly MessageImageItem[]
): MessageImageItem[] {
  if (imageItems && imageItems.length > 0) return [...imageItems]
  return (images ?? []).map((src) => ({ src }))
}

export function parseImageGenMeta(value: unknown): ImageGenMeta | undefined {
  const meta = displayRecord(value)
  if (!meta) return undefined
  const model = optionalString(meta.model)
  const modelName = optionalString(meta.model_name)
  const params = normalizeRunStartedImageParams(meta.params)
  const revisedPrompt = optionalString(meta.revised_prompt)
  const oversizedCount =
    typeof meta.oversized_count === 'number' && Number.isFinite(meta.oversized_count)
      ? meta.oversized_count
      : undefined
  const requestedCount =
    typeof meta.requested_count === 'number' && Number.isFinite(meta.requested_count)
      ? meta.requested_count
      : undefined
  const pureImage = meta.pure_image === true
  if (
    !model &&
    !modelName &&
    !params &&
    !revisedPrompt &&
    oversizedCount === undefined &&
    requestedCount === undefined &&
    !pureImage
  )
    return undefined
  return {
    ...(model ? { model } : {}),
    ...(modelName ? { model_name: modelName } : {}),
    ...(params ? { params } : {}),
    ...(revisedPrompt ? { revised_prompt: revisedPrompt } : {}),
    ...(oversizedCount !== undefined ? { oversized_count: oversizedCount } : {}),
    ...(requestedCount !== undefined ? { requested_count: requestedCount } : {}),
    ...(pureImage ? { pure_image: true } : {}),
  }
}

function parseOutputRef(value: unknown): ToolOutputMeta | undefined {
  const ref = displayRecord(value)
  if (
    !ref ||
    typeof ref.original_bytes !== 'number' ||
    typeof ref.saved_bytes !== 'number' ||
    typeof ref.complete !== 'boolean' ||
    typeof ref.preview !== 'string'
  )
    return undefined
  return {
    original_bytes: ref.original_bytes,
    saved_bytes: ref.saved_bytes,
    complete: ref.complete,
    preview: ref.preview,
    ...(typeof ref.path === 'string' ? { path: ref.path } : {}),
    ...(typeof ref.environment_id === 'string' ? { environment_id: ref.environment_id } : {}),
    ...(typeof ref.error === 'string' ? { error: ref.error } : {}),
  }
}

const MONITOR_NOTICE_STATUSES = new Set(['fired', 'check_failing', 'environment_gone', 'exited'])

function parseMonitorReminder(meta: Record<string, unknown>): SystemReminder | undefined {
  const { monitor_id: id, description, output, status, exit } = meta
  if (
    typeof id !== 'string' ||
    !id ||
    typeof description !== 'string' ||
    typeof output !== 'string' ||
    typeof status !== 'string' ||
    !MONITOR_NOTICE_STATUSES.has(status)
  )
    return undefined
  return {
    type: 'monitor',
    monitor_id: id,
    description,
    status: status as 'fired' | 'check_failing' | 'environment_gone' | 'exited',
    output,
    ...(typeof exit === 'number' ? { exit } : {}),
  }
}

export function parseSystemReminder(
  value: unknown,
  display?: Record<string, unknown>
): SystemReminder | undefined {
  if (value === true) {
    const status = typeof display?.status === 'string' ? display.status.trim() : ''
    if (!status) return undefined
    const source =
      typeof display?.source === 'string' && display.source.trim()
        ? display.source.trim()
        : undefined
    return {
      type: 'task_notification',
      status,
      ...(source ? { source } : {}),
    }
  }
  const meta = displayRecord(value)
  if (meta?.type === 'background_task_input') {
    if (typeof meta.task_id !== 'string' || !meta.task_id || typeof meta.tail !== 'string')
      return undefined
    return { type: 'background_task_input', task_id: meta.task_id, tail: meta.tail }
  }
  if (meta?.type === 'monitor') return parseMonitorReminder(meta)
  if (
    meta?.type !== 'background_task' ||
    typeof meta.task_id !== 'string' ||
    !meta.task_id ||
    typeof meta.output !== 'string'
  )
    return undefined
  const status = meta.status
  if (
    status !== 'completed' &&
    status !== 'failed' &&
    status !== 'cancelled' &&
    status !== 'timed_out' &&
    status !== 'interrupted'
  )
    return undefined
  return {
    type: 'background_task',
    task_id: meta.task_id,
    status,
    output: meta.output,
    output_ref: parseOutputRef(meta.output_ref),
  }
}

function parseAskUserAnswer(value: unknown): AskUserAnswer | undefined {
  const answer = displayRecord(value)
  if (!answer || !Array.isArray(answer.selected)) return undefined
  const selected = answer.selected.filter((s): s is string => typeof s === 'string')
  return {
    selected,
    ...(typeof answer.other === 'string' && answer.other ? { other: answer.other } : {}),
  }
}

function parsePromptOption(value: unknown): AskUserPromptOption | undefined {
  const opt = displayRecord(value)
  if (!opt || typeof opt.label !== 'string' || !opt.label) return undefined
  return {
    label: opt.label,
    description: typeof opt.description === 'string' ? opt.description : '',
  }
}

// Server-written prompt: one question, two or more options, and a default
// among them. Anything else is dropped rather than half-rendered.
export function parseAskUserPrompt(value: unknown): AskUserPrompt | undefined {
  const prompt = displayRecord(value)
  if (
    !prompt ||
    typeof prompt.kind !== 'string' ||
    typeof prompt.question !== 'string' ||
    typeof prompt.default !== 'string'
  )
    return undefined
  const options = (Array.isArray(prompt.options) ? prompt.options : []).map(parsePromptOption)
  if (options.length < 2 || options.some((o) => !o)) return undefined
  const valid = options as AskUserPromptOption[]
  if (!valid.some((o) => o.label === prompt.default)) return undefined
  return {
    kind: prompt.kind,
    question: prompt.question,
    detail: typeof prompt.detail === 'string' ? prompt.detail : '',
    header: typeof prompt.header === 'string' ? prompt.header : '',
    options: valid,
    default: prompt.default,
  }
}

// A model AskUserQuestion's parsed arguments. They stream in as partial JSON, so
// only the entries that are already usable are kept.
export function parseAskUserQuestions(args: unknown): AskUserQuestionSpec[] {
  const raws = displayRecord(args)?.questions
  const questions: AskUserQuestionSpec[] = []
  for (const value of Array.isArray(raws) ? raws : []) {
    const raw = displayRecord(value)
    if (!raw || typeof raw.question !== 'string') continue
    const options: AskUserQuestionOption[] = []
    for (const optValue of Array.isArray(raw.options) ? raw.options : []) {
      const opt = displayRecord(optValue)
      if (!opt || typeof opt.label !== 'string' || !opt.label) continue
      options.push({
        label: opt.label,
        description: typeof opt.description === 'string' ? opt.description : '',
        ...(typeof opt.preview === 'string' && opt.preview ? { preview: opt.preview } : {}),
      })
    }
    questions.push({
      question: raw.question,
      header: typeof raw.header === 'string' ? raw.header : '',
      options,
      multiSelect: raw.multiSelect === true,
    })
  }
  return questions
}

const parseAskUserKind = (value: unknown, prompt?: AskUserPrompt): AskUserKind | undefined => {
  if (value === 'approval' || value === 'question') return value
  // Live SSE ask_user_question events omit top-level kind and emit prompt iff the question is an approval.
  return prompt ? 'approval' : undefined
}

// Settled AskUserQuestion state from display.ask_user_question / tool_result_metadata.
// Answered carries the submission; the other terminal states carry none.
export function parseAskUserMeta(value: unknown): AskUserMeta | undefined {
  const meta = displayRecord(value)
  const prompt = parseAskUserPrompt(meta?.prompt)
  const kind = parseAskUserKind(meta?.kind, prompt)
  const extra = { ...(kind ? { kind } : {}), ...(prompt ? { prompt } : {}) }
  const status = meta?.status
  if (status === 'timed_out' || status === 'cancelled' || status === 'superseded')
    return { status, ...extra }
  if (status !== 'answered' || !Array.isArray(meta?.answers)) return undefined
  const answers = meta.answers.map(parseAskUserAnswer)
  if (answers.some((a) => !a)) return undefined
  return { status: 'answered', answers: answers as AskUserAnswer[], ...extra }
}

// One live question state: the ask_user_question event value, also returned by
// GET /questions. Pending carries the away clock; terminal states carry no answers
// (those arrive with tool_result_metadata).
export function parseAskUserEvent(
  value: unknown,
  receivedAt = Date.now()
): { toolCallId: string; meta: AskUserMeta } | undefined {
  const event = displayRecord(value)
  if (!event || typeof event.tool_call_id !== 'string' || !isAskUserStatus(event.status))
    return undefined
  const prompt = parseAskUserPrompt(event.prompt)
  const kind = parseAskUserKind(event.kind, prompt)
  const extra = { ...(kind ? { kind } : {}), ...(prompt ? { prompt } : {}) }
  const status = event.status
  if (status !== 'pending') return { toolCallId: event.tool_call_id, meta: { status, ...extra } }
  const questionId =
    typeof event.question_id === 'string' && event.question_id
      ? event.question_id
      : typeof event.id === 'string' && event.id
        ? event.id
        : undefined
  const expiresIn = event.expires_in_ms
  const timeout = event.timeout_ms
  return {
    toolCallId: event.tool_call_id,
    meta: {
      status,
      ...(questionId ? { questionId } : {}),
      ...extra,
      ...(event.engaged === true ? { engaged: true } : {}),
      // Present only while the server's away clock is running.
      ...(typeof expiresIn === 'number' && Number.isFinite(expiresIn)
        ? {
            expiresAt: receivedAt + Math.max(0, expiresIn),
            ...(typeof timeout === 'number' && timeout > 0 ? { timeoutMs: timeout } : {}),
          }
        : {}),
    },
  }
}

const TODO_ACTIONS = new Set<TodoActionKind>([
  'init',
  'replace',
  'advance',
  'update',
  'complete',
  'clear',
])
const TODO_STATUSES = new Set<TodoMetaItem['status']>(['pending', 'in_progress', 'completed'])

function parseTodoStepRef(value: unknown): TodoStepRef | undefined {
  const ref = displayRecord(value)
  if (
    !ref ||
    typeof ref.step !== 'number' ||
    !Number.isInteger(ref.step) ||
    ref.step < 1 ||
    typeof ref.content !== 'string' ||
    !ref.content
  )
    return undefined
  return { step: ref.step, content: ref.content }
}

function parseTodoMetaItem(value: unknown): TodoMetaItem | undefined {
  const item = displayRecord(value)
  if (
    !item ||
    typeof item.content !== 'string' ||
    !item.content ||
    typeof item.status !== 'string' ||
    !TODO_STATUSES.has(item.status as TodoMetaItem['status'])
  )
    return undefined
  return { content: item.content, status: item.status as TodoMetaItem['status'] }
}

export function parseTodoMeta(value: unknown): TodoMeta | undefined {
  const meta = displayRecord(value)
  if (
    !meta ||
    typeof meta.action !== 'string' ||
    !TODO_ACTIONS.has(meta.action as TodoActionKind) ||
    !Array.isArray(meta.todos)
  )
    return undefined
  const todos = meta.todos.map(parseTodoMetaItem)
  if (todos.some((t) => !t)) return undefined
  const active = parseTodoStepRef(meta.active)
  const started = parseTodoStepRef(meta.started)
  const completed = Array.isArray(meta.completed)
    ? meta.completed.map(parseTodoStepRef).filter((s): s is TodoStepRef => !!s)
    : []
  return {
    action: meta.action as TodoActionKind,
    todos: todos as TodoMetaItem[],
    ...(active ? { active } : {}),
    ...(started ? { started } : {}),
    ...(completed.length > 0 ? { completed } : {}),
  }
}

const isNonNegativeSafeInt = (v: unknown): v is number =>
  typeof v === 'number' && Number.isSafeInteger(v) && v >= 0

const isPositiveSafeInt = (v: unknown): v is number =>
  typeof v === 'number' && Number.isSafeInteger(v) && v >= 1

const isSafeInt = (v: unknown): v is number => typeof v === 'number' && Number.isSafeInteger(v)

const isOptionalString = (v: unknown): v is string | undefined =>
  v === undefined || typeof v === 'string'

const isOptionalBoolean = (v: unknown): v is boolean | undefined =>
  v === undefined || typeof v === 'boolean'

function parseOptionalStringArray(value: unknown): string[] | undefined | null {
  if (value === undefined) return undefined
  if (!Array.isArray(value)) return null
  const out: string[] = []
  for (const item of value) {
    if (typeof item !== 'string') return null
    out.push(item)
  }
  return out
}

function parseCommandDisplay(meta: Record<string, unknown>): CommandToolDisplayMeta | undefined {
  if (
    !isOptionalBoolean(meta.exited) ||
    !isOptionalBoolean(meta.aborted) ||
    !isOptionalBoolean(meta.lost) ||
    !isOptionalString(meta.session_id) ||
    !isOptionalString(meta.saved_path)
  ) {
    return undefined
  }
  if (
    meta.action !== undefined &&
    meta.action !== 'write' &&
    meta.action !== 'poll' &&
    meta.action !== 'stop'
  ) {
    return undefined
  }
  if (meta.exit_code !== undefined && !isSafeInt(meta.exit_code)) return undefined
  if (meta.header_lines !== undefined && !isNonNegativeSafeInt(meta.header_lines)) return undefined
  const notes = parseOptionalStringArray(meta.notes)
  if (notes === null) return undefined
  return {
    kind: 'command',
    ...(meta.action ? { action: meta.action } : {}),
    ...(meta.session_id ? { session_id: meta.session_id } : {}),
    exited: meta.exited === true,
    ...(meta.exit_code !== undefined ? { exit_code: meta.exit_code } : {}),
    ...(meta.saved_path ? { saved_path: meta.saved_path } : {}),
    ...(meta.header_lines !== undefined ? { header_lines: meta.header_lines } : {}),
    ...(notes && notes.length > 0 ? { notes } : {}),
    ...(meta.aborted === true ? { aborted: true } : {}),
    ...(meta.lost === true ? { lost: true } : {}),
  }
}

function parseGrepDisplay(meta: Record<string, unknown>): GrepToolDisplayMeta | undefined {
  const mode = meta.mode
  if (mode !== 'files_with_matches' && mode !== 'count' && mode !== 'content') return undefined
  if (
    !isOptionalBoolean(meta.truncated) ||
    !isOptionalBoolean(meta.display_limited) ||
    !isOptionalBoolean(meta.no_matches)
  ) {
    return undefined
  }
  const numFiles = meta.num_files === undefined ? 0 : meta.num_files
  const numMatches = meta.num_matches === undefined ? 0 : meta.num_matches
  if (!isNonNegativeSafeInt(numFiles) || !isNonNegativeSafeInt(numMatches)) return undefined

  const filenames = parseOptionalStringArray(meta.filenames)
  if (filenames === null) return undefined

  let counts: GrepCountDisplayItem[] | undefined
  if (meta.counts !== undefined) {
    if (!Array.isArray(meta.counts)) return undefined
    counts = []
    for (const raw of meta.counts) {
      const item = displayRecord(raw)
      if (!item || typeof item.file !== 'string' || !isNonNegativeSafeInt(item.count)) {
        return undefined
      }
      counts.push({ file: item.file, count: item.count })
    }
  }

  let matches: GrepLineDisplayItem[] | undefined
  if (meta.matches !== undefined) {
    if (!Array.isArray(meta.matches)) return undefined
    matches = []
    for (const raw of meta.matches) {
      const item = displayRecord(raw)
      if (
        !item ||
        typeof item.file !== 'string' ||
        !isPositiveSafeInt(item.line) ||
        typeof item.text !== 'string' ||
        !isOptionalBoolean(item.is_match)
      ) {
        return undefined
      }
      matches.push({
        file: item.file,
        line: item.line,
        text: item.text,
        ...(item.is_match === true ? { is_match: true } : {}),
      })
    }
  }

  return {
    kind: 'grep',
    mode,
    ...(filenames ? { filenames } : {}),
    ...(counts ? { counts } : {}),
    ...(matches ? { matches } : {}),
    num_files: numFiles,
    num_matches: numMatches,
    ...(meta.truncated === true ? { truncated: true } : {}),
    ...(meta.display_limited === true ? { display_limited: true } : {}),
    ...(meta.no_matches === true ? { no_matches: true } : {}),
  }
}

function parseGlobDisplay(meta: Record<string, unknown>): GlobToolDisplayMeta | undefined {
  if (
    !isOptionalBoolean(meta.truncated) ||
    !isOptionalBoolean(meta.display_limited) ||
    !isOptionalBoolean(meta.no_matches)
  ) {
    return undefined
  }
  const total = meta.total === undefined ? 0 : meta.total
  if (!isNonNegativeSafeInt(total)) return undefined
  const files = parseOptionalStringArray(meta.files)
  if (files === null) return undefined
  return {
    kind: 'glob',
    ...(files ? { files } : {}),
    total,
    ...(meta.truncated === true ? { truncated: true } : {}),
    ...(meta.display_limited === true ? { display_limited: true } : {}),
    ...(meta.no_matches === true ? { no_matches: true } : {}),
  }
}

function parseTreeDisplay(meta: Record<string, unknown>): TreeToolDisplayMeta | undefined {
  if (
    !isOptionalString(meta.target) ||
    !isOptionalBoolean(meta.truncated) ||
    !isOptionalBoolean(meta.display_limited)
  ) {
    return undefined
  }
  const total = meta.total === undefined ? 0 : meta.total
  if (!isNonNegativeSafeInt(total)) return undefined
  let entries: TreeDisplayEntry[] | undefined
  if (meta.entries !== undefined) {
    if (!Array.isArray(meta.entries)) return undefined
    entries = []
    for (const raw of meta.entries) {
      const item = displayRecord(raw)
      if (
        !item ||
        typeof item.name !== 'string' ||
        typeof item.path !== 'string' ||
        !isOptionalBoolean(item.is_dir) ||
        !isOptionalString(item.size) ||
        (item.depth !== undefined && !isNonNegativeSafeInt(item.depth))
      ) {
        return undefined
      }
      entries.push({
        name: item.name,
        path: item.path,
        ...(item.is_dir === true ? { is_dir: true } : {}),
        ...(item.depth !== undefined ? { depth: item.depth } : {}),
        ...(item.size ? { size: item.size } : {}),
      })
    }
  }
  return {
    kind: 'tree',
    ...(meta.target ? { target: meta.target } : {}),
    ...(entries ? { entries } : {}),
    total,
    ...(meta.truncated === true ? { truncated: true } : {}),
    ...(meta.display_limited === true ? { display_limited: true } : {}),
  }
}

function parseDeleteDisplay(meta: Record<string, unknown>): DeleteToolDisplayMeta | undefined {
  if (typeof meta.target !== 'string' || !meta.target || !isOptionalBoolean(meta.is_dir)) {
    return undefined
  }
  if (meta.deleted_count !== undefined && !isNonNegativeSafeInt(meta.deleted_count)) {
    return undefined
  }
  return {
    kind: 'delete',
    target: meta.target,
    ...(meta.is_dir === true ? { is_dir: true } : {}),
    ...(meta.deleted_count !== undefined ? { deleted_count: meta.deleted_count } : {}),
  }
}

function parseReadDisplay(meta: Record<string, unknown>): ReadToolDisplayMeta | undefined {
  if (
    typeof meta.target !== 'string' ||
    !meta.target ||
    !isOptionalBoolean(meta.truncated) ||
    !isOptionalBoolean(meta.unchanged)
  ) {
    return undefined
  }
  if (meta.start_line !== undefined && !isNonNegativeSafeInt(meta.start_line)) return undefined
  if (meta.num_lines !== undefined && !isNonNegativeSafeInt(meta.num_lines)) return undefined
  if (meta.total_lines !== undefined && !isNonNegativeSafeInt(meta.total_lines)) return undefined
  return {
    kind: 'read',
    target: meta.target,
    ...(meta.start_line !== undefined ? { start_line: meta.start_line } : {}),
    ...(meta.num_lines !== undefined ? { num_lines: meta.num_lines } : {}),
    ...(meta.total_lines !== undefined ? { total_lines: meta.total_lines } : {}),
    ...(meta.truncated === true ? { truncated: true } : {}),
    ...(meta.unchanged === true ? { unchanged: true } : {}),
  }
}

function parseWebSearchDisplay(
  meta: Record<string, unknown>
): WebSearchToolDisplayMeta | undefined {
  if (
    typeof meta.query !== 'string' ||
    !isOptionalBoolean(meta.truncated) ||
    !isOptionalBoolean(meta.display_limited)
  ) {
    return undefined
  }
  const resultCount = meta.result_count === undefined ? 0 : meta.result_count
  if (!isNonNegativeSafeInt(resultCount)) return undefined
  let results: WebSearchDisplayHit[] | undefined
  if (meta.results !== undefined) {
    if (!Array.isArray(meta.results)) return undefined
    results = []
    for (const raw of meta.results) {
      const item = displayRecord(raw)
      if (
        !item ||
        typeof item.url !== 'string' ||
        typeof item.title !== 'string' ||
        !isOptionalString(item.snippet) ||
        !isOptionalString(item.site)
      ) {
        return undefined
      }
      results.push({
        title: item.title,
        url: item.url,
        ...(item.snippet ? { snippet: item.snippet } : {}),
        ...(item.site ? { site: item.site } : {}),
      })
    }
  }
  return {
    kind: 'web_search',
    query: meta.query,
    ...(results ? { results } : {}),
    result_count: resultCount,
    ...(meta.truncated === true ? { truncated: true } : {}),
    ...(meta.display_limited === true ? { display_limited: true } : {}),
  }
}

function parseSkillDisplay(meta: Record<string, unknown>): SkillToolDisplayMeta | undefined {
  if (
    typeof meta.target !== 'string' ||
    !meta.target ||
    !isOptionalString(meta.directory) ||
    !isOptionalBoolean(meta.has_bundle) ||
    !isOptionalBoolean(meta.truncated)
  ) {
    return undefined
  }
  const resources = parseOptionalStringArray(meta.resources)
  if (resources === null) return undefined
  return {
    kind: 'skill',
    target: meta.target,
    ...(meta.directory ? { directory: meta.directory } : {}),
    ...(meta.has_bundle === true ? { has_bundle: true } : {}),
    ...(resources && resources.length > 0 ? { resources } : {}),
    ...(meta.truncated === true ? { truncated: true } : {}),
  }
}

const TOOL_DISPLAY_PARSERS: readonly [
  ToolDisplayMeta['kind'],
  (meta: Record<string, unknown>) => ToolDisplayMeta | undefined,
][] = [
  ['command', parseCommandDisplay],
  ['grep', parseGrepDisplay],
  ['glob', parseGlobDisplay],
  ['tree', parseTreeDisplay],
  ['delete', parseDeleteDisplay],
  ['read', parseReadDisplay],
  ['web_search', parseWebSearchDisplay],
  ['skill', parseSkillDisplay],
]

// Parses the first valid structured tool display sibling key from a flat
// display object, attaching its internal kind locally.
export function parseToolDisplayMeta(value: unknown): ToolDisplayMeta | undefined {
  const display = displayRecord(value)
  if (!display) return undefined
  for (const [key, parse] of TOOL_DISPLAY_PARSERS) {
    const raw = displayRecord(display[key])
    if (!raw) continue
    const parsed = parse(raw)
    if (parsed) return parsed
  }
  return undefined
}

// A tool result's display metadata as what it adds to its call's meta; undefined when it
// adds nothing. History's display, the live tool_result_metadata and a profile 3 result's
// mochy.display are the same object, so all three read here.
export function displayMeta(display: unknown): ToolCallState['meta'] {
  const value = displayRecord(display)
  const webFetch = displayRecord(value?.web_fetch) as WebFetchMeta | undefined
  const toolOutput = displayRecord(value?.tool_output) as ToolOutputMeta | undefined
  const backgroundTask = parseBackgroundTaskMeta(value?.background_task)
  const askUser = parseAskUserMeta(value?.ask_user_question)
  const subagent = displayRecord(value?.subagent) as SubagentMeta | undefined
  const imageGen = parseImageGenMeta(value?.image_gen)
  const todo = parseTodoMeta(value?.todo)
  const toolDisplay = parseToolDisplayMeta(value)
  const sandboxLocked = value?.sandbox_locked === true
  if (
    !sandboxLocked &&
    !webFetch &&
    !toolOutput &&
    !backgroundTask &&
    !askUser &&
    !subagent &&
    !imageGen &&
    !todo &&
    !toolDisplay
  )
    return undefined
  return {
    ...(sandboxLocked ? { sandboxLocked } : {}),
    ...(webFetch ? { webFetch } : {}),
    ...(toolOutput ? { toolOutput } : {}),
    ...(backgroundTask ? { backgroundTask } : {}),
    ...(askUser ? { askUser } : {}),
    ...(subagent ? { subagent } : {}),
    ...(imageGen ? { imageGen } : {}),
    ...(todo ? { todo } : {}),
    ...(toolDisplay ? { toolDisplay } : {}),
  }
}

// Applies a live question state to its tool call. A call that already has its
// result, or a question whose answers are known, is settled and stays as is.
export function applyAskUserState(
  tc: { result?: unknown; meta?: { askUser?: AskUserMeta } },
  meta: AskUserMeta
): boolean {
  const current = tc.meta?.askUser
  if (tc.result !== undefined) return false
  if (current?.status === 'answered' && current.answers !== undefined) return false
  tc.meta = { ...tc.meta, askUser: meta }
  return true
}
