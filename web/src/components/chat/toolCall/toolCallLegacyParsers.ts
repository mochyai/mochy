// Legacy text/regex fallback parsers for historical tool results (or results whose
// flat structured display key was omitted when over the size cap).
// Keep this module strictly leaf-level (no circular imports from toolCallFriendly.ts).
import { t } from '@/shared/i18n'
import { getBooleanField, getNumberField, getStringField, isPlainObject } from './toolCallFormat'

export interface LegacyExecResult {
  notes: string[]
  exited: boolean
  exitCode: string
  output: string
  savedPath: string
}

export interface LegacyReadLine {
  id: string
  lineNumber: string
  text: string
}

export interface LegacyListEntry {
  id: string
  name: string
  path: string
  isDirectory: boolean
  depth: number
  size?: string
}

export interface LegacyCloudTreeResult {
  entries: LegacyListEntry[]
  entryCount: number
  noEntries: boolean
  summary: string
}

export interface LegacySkillResult {
  name: string
  directory: string
  resources: string[]
}

function getFileName(path: string): string {
  const parts = path.split(/[\\/]+/).filter(Boolean)
  return parts.at(-1) || path
}

function getStringArrayField(data: Record<string, unknown>, keys: string[]): string[] {
  for (const key of keys) {
    const value = data[key]
    if (!Array.isArray(value)) continue
    return value
      .filter((item): item is string => typeof item === 'string')
      .map((item) => item.trim())
      .filter(Boolean)
  }
  return []
}

// The server answers exec_command, write_stdin and a session's TaskStop in one
// layout: optional note lines, then "Wall time", the exit or session line, an
// optional "Original token count" with the full output's saved path (or why it
// could not be saved), and "Output:" followed by the output.
const EXEC_RESULT_HEADER =
  /^Wall time: [\d.]+ seconds\n(?:Process exited with code (-?\d+)|Process running with session ID \S+)\n(?:Original token count: \d+\n)?(?:Full output saved to (.+); Read or Grep it for the omitted part\.\n|Full output could not be saved: .*\n)?Output:\n/m

export function parseLegacyExecResult(result: string): LegacyExecResult | null {
  const header = EXEC_RESULT_HEADER.exec(result)
  if (!header) return null
  return {
    notes: result
      .slice(0, header.index)
      .split('\n')
      .map((line) => line.trim())
      .filter(Boolean),
    exited: header[1] !== undefined,
    exitCode: header[1] ?? '',
    output: result.slice(header.index + header[0].length).trimEnd(),
    savedPath: header[2] ?? '',
  }
}

// A result outside the layout (an error text) is shown as plain output.
export function legacyResultAsExec(parsedResult: unknown): LegacyExecResult {
  const text = typeof parsedResult === 'string' ? parsedResult : ''
  return (
    parseLegacyExecResult(text) ?? {
      notes: [],
      exited: false,
      exitCode: '',
      output: text.trimEnd(),
      savedPath: '',
    }
  )
}

function normalizeGlobFilePath(value: string): string {
  return value
    .replace(/^\s*[-*]\s+/, '')
    .replace(/^\s*\d+[.)]\s+/, '')
    .trim()
}

export function getLegacyGlobFilesFromResult(parsedResult: unknown): string[] {
  if (Array.isArray(parsedResult)) {
    return parsedResult
      .filter((item): item is string => typeof item === 'string')
      .map(normalizeGlobFilePath)
      .filter(Boolean)
  }

  if (isPlainObject(parsedResult)) {
    const arrayFiles = getStringArrayField(parsedResult, [
      'files',
      'filenames',
      'matches',
      'paths',
      'results',
    ])
    if (arrayFiles.length) return arrayFiles.map(normalizeGlobFilePath).filter(Boolean)

    const content = getStringField(parsedResult, ['content', 'output']).trim()
    if (content) return getLegacyGlobFilesFromResult(content)
  }

  if (typeof parsedResult === 'string') {
    return parsedResult
      .split(/\r?\n/)
      .map(normalizeGlobFilePath)
      .filter((line) => line.length > 0 && !/^No files found/i.test(line))
      .filter((line) => !/^Found \d+ files?$/i.test(line))
  }

  return []
}

export function legacyGlobHasNoMatches(
  parsedResult: unknown,
  fileCountFromResult: number
): boolean {
  return (
    (isPlainObject(parsedResult) &&
      fileCountFromResult === 0 &&
      (getStringArrayField(parsedResult, ['files', 'filenames', 'matches', 'paths', 'results'])
        .length === 0 ||
        /No files found/i.test(getStringField(parsedResult, ['content', 'output'])))) ||
    (typeof parsedResult === 'string' && /No files found/i.test(parsedResult))
  )
}

const LIST_RESULT_KEYS = ['entries', 'items', 'files', 'paths', 'children', 'results']
export const LIST_COUNT_KEYS = [
  'numEntries',
  'entryCount',
  'numItems',
  'itemCount',
  'count',
  'total',
]
const NO_LIST_ENTRIES_PATTERN =
  /No (files|entries|items|children|directory entries) found|directory is empty|empty directory|Found 0 (entries|items|files|directories)/i

function shouldSkipListLine(line: string): boolean {
  const trimmed = line.trim()
  if (!trimmed) return true
  if (/^total\s+\d+$/i.test(trimmed)) return true
  if (/^Found \d+ (entries|items|files|directories|paths)$/i.test(trimmed)) return true
  return NO_LIST_ENTRIES_PATTERN.test(trimmed)
}

function getListLineDepth(line: string): number {
  const markerIndex = line.search(/├──|└──|├─|└─|`--|\+--/)
  if (markerIndex >= 0) {
    const prefix = line.slice(0, markerIndex)
    return prefix.match(/[│|]\s{2,}|\s{4}/g)?.length ?? 0
  }

  const leadingSpaces = line.match(/^\s*/)?.[0].length ?? 0
  return Math.floor(leadingSpaces / 2)
}

function normalizeListEntryPath(line: string): string {
  return line
    .replace(/^\s*(?:[-*]\s+|\d+[.)]\s+)/, '')
    .replace(/^\s*(?:(?:[│|]\s{2,})|\s{2,})*(?:├──|└──|├─|└─|`--|\+--)\s*/, '')
    .replace(/^\s*(?:[│|]\s*)+/, '')
    .trim()
}

function buildListEntryFromString(line: string, index: number): LegacyListEntry | null {
  if (shouldSkipListLine(line)) return null

  const path = normalizeListEntryPath(line)
  if (!path) return null

  return {
    id: `${index}-${path}`,
    name: getFileName(path.replace(/[\\/]+$/, '')) || path,
    path,
    isDirectory: /[\\/]$/.test(path),
    depth: getListLineDepth(line),
  }
}

function buildListEntriesFromString(content: string): LegacyListEntry[] {
  const entries: LegacyListEntry[] = []
  for (const line of content.split(/\r?\n/)) {
    const entry = buildListEntryFromString(line, entries.length)
    if (entry) entries.push(entry)
  }
  return entries
}

function buildListEntryFromObject(
  item: Record<string, unknown>,
  index: number
): LegacyListEntry | null {
  const path =
    getStringField(item, ['path', 'file_path', 'filePath', 'fullPath', 'name']).trim() ||
    getStringField(item, ['label']).trim()
  if (!path) return null

  const rawType = getStringField(item, ['type', 'kind']).trim().toLowerCase()
  const isDirectory =
    getBooleanField(item, ['isDirectory', 'is_directory', 'isDir', 'directory']) ||
    rawType === 'directory' ||
    rawType === 'dir' ||
    rawType === 'folder' ||
    /[\\/]$/.test(path)

  return {
    id: `${index}-${path}`,
    name:
      getStringField(item, ['name', 'label']).trim() || getFileName(path.replace(/[\\/]+$/, '')),
    path,
    isDirectory,
    depth: getNumberField(item, ['depth', 'level']),
  }
}

function buildListEntriesFromArray(items: unknown[]): LegacyListEntry[] {
  const entries: LegacyListEntry[] = []
  for (const item of items) {
    if (typeof item === 'string' || typeof item === 'number') {
      entries.push(...buildListEntriesFromString(String(item)))
      continue
    }

    if (!isPlainObject(item)) continue
    const entry = buildListEntryFromObject(item, entries.length)
    if (entry) entries.push(entry)
  }
  return entries.map((entry, index) => ({
    ...entry,
    id: `${index}-${entry.path}`,
  }))
}

export function getLegacyListEntriesFromResult(parsedResult: unknown): LegacyListEntry[] {
  if (Array.isArray(parsedResult)) return buildListEntriesFromArray(parsedResult)

  if (isPlainObject(parsedResult)) {
    for (const key of LIST_RESULT_KEYS) {
      const value = parsedResult[key]
      if (Array.isArray(value)) return buildListEntriesFromArray(value)
    }

    const content = getStringField(parsedResult, ['content', 'output']).trim()
    if (content) return buildListEntriesFromString(content)
  }

  if (typeof parsedResult === 'string') return buildListEntriesFromString(parsedResult)

  return []
}

export function legacyResultHasNoListEntries(parsedResult: unknown): boolean {
  if (Array.isArray(parsedResult)) return parsedResult.length === 0

  if (isPlainObject(parsedResult)) {
    for (const key of LIST_RESULT_KEYS) {
      const value = parsedResult[key]
      if (Array.isArray(value)) {
        return value.length === 0 && getNumberField(parsedResult, LIST_COUNT_KEYS) === 0
      }
    }

    const content = getStringField(parsedResult, ['content', 'output']).trim()
    if (content) return NO_LIST_ENTRIES_PATTERN.test(content) || /^total\s+0$/i.test(content)

    const hasCount = LIST_COUNT_KEYS.some((key) => key in parsedResult)
    return hasCount && getNumberField(parsedResult, LIST_COUNT_KEYS) === 0
  }

  if (typeof parsedResult === 'string') {
    const content = parsedResult.trim()
    return content === '' || NO_LIST_ENTRIES_PATTERN.test(content) || /^total\s+0$/i.test(content)
  }

  return false
}

const CLOUD_TREE_ENTRY_PATTERN = /^((?:│ {3}| {4})*)[├└]── (.+)$/
const CLOUD_TREE_FILE_PATTERN = /^(.*\S) {2}\((.+)\)$/
const CLOUD_TREE_TOTAL_PATTERN = /^(\d+) files, (.+) total$/
const CLOUD_TREE_CAP_PATTERN = /^\.\.\. (\d+) more lines/

// The result is the text doCloudTree renders: a "space:/" root ("cloud:/" in older results), one ├──/└── line per
// entry (files as "name  (size)", directories as "name/"), an optional
// "... N more lines" cap, then "N files, X total". Anything else yields no entries.
export function parseLegacyCloudTreeResult(parsedResult: unknown): LegacyCloudTreeResult | null {
  const lines = typeof parsedResult === 'string' ? parsedResult.trimEnd().split('\n') : []
  if (lines[0] !== 'space:/' && lines[0] !== 'cloud:/') return null
  // An externalized result's preview may stop before the totals line, cutting its
  // last line short; that line is dropped rather than shown as a partial name.
  const total = lines.at(-1)?.match(CLOUD_TREE_TOTAL_PATTERN)

  const entries: LegacyListEntry[] = []
  let hiddenLines = 0
  for (const line of lines.slice(1, total ? undefined : -1)) {
    const cap = line.match(CLOUD_TREE_CAP_PATTERN)
    if (cap) {
      hiddenLines = Number(cap[1])
      continue
    }
    const entry = line.match(CLOUD_TREE_ENTRY_PATTERN)
    if (!entry) continue
    const label = entry[2] ?? ''
    const file = label.match(CLOUD_TREE_FILE_PATTERN)
    const path = file?.[1] ?? label
    entries.push({
      id: `${entries.length}-${path}`,
      name: path.replace(/\/$/, ''),
      path,
      isDirectory: !file,
      depth: (entry[1] ?? '').length / 4,
      ...(file ? { size: file[2] } : {}),
    })
  }

  return {
    entries,
    entryCount: entries.length + hiddenLines,
    noEntries: total?.[1] === '0',
    summary: total
      ? t('tools.legacy.filesSummary', { count: total[1] ?? '', size: total[2] ?? '' })
      : '',
  }
}

export function parseLegacyReadLines(content: string, startLine: number): LegacyReadLine[] {
  return content
    .split(/\r?\n/)
    .filter((line) => line.length > 0)
    .map((line, index) => {
      const match = line.match(/^(\d+)\t(.*)$/)
      const fallbackLineNumber = startLine > 0 ? String(startLine + index) : ''
      const lineNumber = match?.[1] ?? fallbackLineNumber
      const text = match?.[2] ?? line
      return {
        id: `${index}-${lineNumber}-${text}`,
        lineNumber,
        text,
      }
    })
}

const SKILL_PATTERN = /^<skill_content name="([^"]*)">/
const SKILL_DIRECTORY_PATTERN = /\n\nSkill directory: (.+)/
const SKILL_RESOURCE_PATTERN = /<file>(.*?)<\/file>/g

// The backend's xmlEscape covers &, < and >.
function unescapeXml(value: string): string {
  return value.replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&amp;/g, '&')
}

export function parseLegacySkillResult(parsedResult: unknown): LegacySkillResult | null {
  if (typeof parsedResult !== 'string') return null
  const content = parsedResult.match(SKILL_PATTERN)
  if (!content) return null
  // The resource block follows the body, so only its tail is parsed.
  const resourceStart = parsedResult.lastIndexOf('<skill_resources>')
  const resources =
    resourceStart < 0
      ? []
      : [...parsedResult.slice(resourceStart).matchAll(SKILL_RESOURCE_PATTERN)].map((match) =>
          unescapeXml(match[1] ?? '')
        )
  return {
    name: content[1] ?? '',
    directory: parsedResult.match(SKILL_DIRECTORY_PATTERN)?.[1]?.trim() ?? '',
    resources,
  }
}
