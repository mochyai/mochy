import type { PreviewKind } from '../types'

const MARKDOWN_EXTENSIONS = new Set(['md', 'markdown', 'mdown', 'mkd'])
const TEXT_EXTENSIONS = new Set([
  'txt',
  'text',
  'log',
  'json',
  'jsonl',
  'yaml',
  'yml',
  'toml',
  'ini',
  'cfg',
  'conf',
  'config',
  'properties',
  'csv',
  'tsv',
  'xml',
  'html',
  'htm',
  'svg',
  'css',
  'scss',
  'less',
  'js',
  'mjs',
  'cjs',
  'jsx',
  'ts',
  'tsx',
  'vue',
  'c',
  'h',
  'cc',
  'cpp',
  'cxx',
  'hpp',
  'hh',
  'py',
  'go',
  'rs',
  'java',
  'kt',
  'swift',
  'rb',
  'php',
  'sh',
  'bash',
  'zsh',
  'fish',
  'sql',
  'env',
])
const OFFICE_EXTENSIONS = new Set(['doc', 'docx', 'xls', 'xlsx', 'ppt', 'pptx'])

const extensionOf = (name: string): string => name.split('.').pop()?.toLowerCase() ?? ''

export const inferPreviewKind = (name: string, contentType: string): PreviewKind => {
  const extension = extensionOf(name)
  const normalizedType = contentType.toLowerCase().split(';', 1)[0]?.trim() ?? ''
  if (MARKDOWN_EXTENSIONS.has(extension)) return 'markdown'
  if (normalizedType === 'application/pdf' || extension === 'pdf') return 'pdf'
  if (normalizedType.startsWith('image/') && normalizedType !== 'image/svg+xml') return 'image'
  if (OFFICE_EXTENSIONS.has(extension)) return 'unsupported'
  if (
    normalizedType.startsWith('text/') ||
    normalizedType.includes('json') ||
    normalizedType.includes('yaml') ||
    normalizedType.includes('xml') ||
    normalizedType === 'image/svg+xml' ||
    TEXT_EXTENSIONS.has(extension)
  ) {
    return 'text'
  }
  return 'unsupported'
}

export const normalizePreviewKind = (
  value: string | undefined,
  name: string,
  contentType: string
): PreviewKind => {
  if (value === 'text' || value === 'markdown' || value === 'image' || value === 'pdf') {
    return value
  }
  if (value === 'unsupported') return value
  return inferPreviewKind(name, contentType)
}
