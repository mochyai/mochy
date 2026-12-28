import {
  CircleArrowLeft01Icon,
  Copy01Icon,
  DatabaseIcon,
  File01Icon,
  File02Icon,
  FileAudioIcon,
  FileBracesIcon,
  FileSpreadsheetIcon,
  FileTerminalIcon,
  FileVideoIcon,
  FileZipIcon,
  Image01Icon,
  PinIcon,
  PinOffIcon,
  Presentation01Icon,
  SourceCodeIcon,
  Tick02Icon,
} from '@hugeicons/core-free-icons'
import type { CustomIcon } from 'md-editor-v3'

type IconData = ReadonlyArray<readonly [string, Readonly<Record<string, string | number>>]>

const kebab = (name: string) => name.replace(/[A-Z]/g, (c) => `-${c.toLowerCase()}`)

function renderChildren(icon: IconData): string {
  return icon
    .map(([tag, attrs]) => {
      const pairs = Object.entries(attrs)
        .filter(([name]) => name !== 'key')
        .map(([name, value]) => `${kebab(name)}="${value}"`)
      return `<${tag} ${pairs.join(' ')}/>`
    })
    .join('')
}

function toSvg(icon: IconData): string {
  // md-editor sizes its injected icons by the `md-editor-icon` class.
  return `<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" class="md-editor-icon" data-icon-library="hugeicons">${renderChildren(icon)}</svg>`
}

export type DeliverableIconKind =
  | 'doc'
  | 'sheet'
  | 'slide'
  | 'code'
  | 'config'
  | 'script'
  | 'db'
  | 'archive'
  | 'image'
  | 'audio'
  | 'video'
  | 'file'

const DELIVERABLE_ICONS: Record<DeliverableIconKind, IconData> = {
  doc: File02Icon,
  sheet: FileSpreadsheetIcon,
  slide: Presentation01Icon,
  code: SourceCodeIcon,
  config: FileBracesIcon,
  script: FileTerminalIcon,
  db: DatabaseIcon,
  archive: FileZipIcon,
  image: Image01Icon,
  audio: FileAudioIcon,
  video: FileVideoIcon,
  file: File01Icon,
}

const COMPOUND_ARCHIVE_SUFFIXES = ['.tar.gz', '.tar.bz2', '.tar.xz', '.tar.zst'] as const
const CONFIG_FILENAMES = new Set([
  'dockerfile',
  'containerfile',
  'makefile',
  'gnumakefile',
  'cmakelists.txt',
  'justfile',
  'procfile',
  'vagrantfile',
  'gemfile',
  'rakefile',
  'podfile',
  'go.mod',
  'go.sum',
  '.gitignore',
  '.gitattributes',
  '.dockerignore',
  '.editorconfig',
  '.prettierrc',
  '.eslintrc',
  '.npmrc',
  '.yarnrc',
  '.env',
])
const SCRIPT_FILENAMES = new Set(['.bashrc', '.zshrc', '.zprofile', '.profile', '.bash_profile'])

const SHEET_EXTS = new Set([
  'xls',
  'xlsx',
  'xlsm',
  'xlsb',
  'xltx',
  'csv',
  'tsv',
  'ods',
  'numbers',
  'parquet',
  'feather',
  'arrow',
])
const SLIDE_EXTS = new Set(['ppt', 'pptx', 'pptm', 'pps', 'ppsx', 'odp', 'key'])
const DOC_EXTS = new Set([
  'md',
  'markdown',
  'mdown',
  'mkd',
  'mdx',
  'pdf',
  'doc',
  'docx',
  'docm',
  'dotx',
  'rtf',
  'odt',
  'pages',
  'txt',
  'text',
  'log',
  'tex',
  'bib',
  'rst',
  'adoc',
  'asciidoc',
  'org',
  'epub',
])
const DB_EXTS = new Set(['sql', 'sqlite', 'sqlite3', 'db', 'db3', 'mdb', 'accdb', 'prisma', 'cql'])
const SCRIPT_EXTS = new Set([
  'sh',
  'bash',
  'zsh',
  'fish',
  'ksh',
  'csh',
  'ps1',
  'psm1',
  'bat',
  'cmd',
  'awk',
  'sed',
])
const CONFIG_EXTS = new Set([
  'json',
  'jsonc',
  'json5',
  'jsonl',
  'ndjson',
  'yaml',
  'yml',
  'toml',
  'xml',
  'plist',
  'ini',
  'conf',
  'config',
  'cfg',
  'env',
  'properties',
  'hcl',
  'tf',
  'tfvars',
  'nix',
  'lock',
  'gradle',
  'cmake',
  'mk',
])
const CODE_EXTS = new Set([
  'js',
  'mjs',
  'cjs',
  'jsx',
  'ts',
  'mts',
  'cts',
  'tsx',
  'vue',
  'svelte',
  'astro',
  'html',
  'htm',
  'css',
  'scss',
  'sass',
  'less',
  'styl',
  'py',
  'pyi',
  'pyw',
  'ipynb',
  'go',
  'rs',
  'java',
  'kt',
  'kts',
  'scala',
  'groovy',
  'clj',
  'cljs',
  'c',
  'h',
  'cc',
  'cpp',
  'cxx',
  'hh',
  'hpp',
  'hxx',
  'm',
  'mm',
  'cs',
  'fs',
  'fsx',
  'vb',
  'swift',
  'dart',
  'rb',
  'erb',
  'php',
  'lua',
  'pl',
  'pm',
  'r',
  'rmd',
  'jl',
  'ex',
  'exs',
  'erl',
  'hrl',
  'hs',
  'ml',
  'mli',
  'zig',
  'nim',
  'v',
  'd',
  'pas',
  'f90',
  'f95',
  'asm',
  's',
  'wasm',
  'wat',
  'sol',
  'move',
  'cairo',
  'proto',
  'thrift',
  'avsc',
  'graphql',
  'gql',
  'wgsl',
  'glsl',
  'hlsl',
  'metal',
  'diff',
  'patch',
])
const IMAGE_EXTS = new Set([
  'png',
  'jpg',
  'jpeg',
  'gif',
  'webp',
  'avif',
  'bmp',
  'ico',
  'svg',
  'tif',
  'tiff',
  'heic',
  'heif',
])
const AUDIO_EXTS = new Set([
  'mp3',
  'wav',
  'flac',
  'aac',
  'm4a',
  'ogg',
  'oga',
  'opus',
  'wma',
  'mid',
  'midi',
  'aiff',
])
const VIDEO_EXTS = new Set(['mp4', 'webm', 'mov', 'mkv', 'avi', 'm4v', 'flv', 'wmv', 'mpeg', 'mpg'])
const ARCHIVE_EXTS = new Set([
  'zip',
  'tar',
  'gz',
  'tgz',
  'bz2',
  'tbz2',
  'xz',
  'txz',
  '7z',
  'rar',
  'zst',
  'lz4',
  'jar',
  'war',
  'apk',
  'ipa',
  'dmg',
  'iso',
  'deb',
  'rpm',
  'whl',
])

/** Unified file-type icon classifier shared across inline links, file cards, and File Space. */
export function classifyDeliverableIcon(name: string, contentType = ''): DeliverableIconKind {
  const base = name.trim().replace(/\/+$/, '').split('/').pop()?.toLowerCase() ?? ''
  const mime = contentType.toLowerCase().split(';', 1)[0]?.trim() ?? ''

  if (COMPOUND_ARCHIVE_SUFFIXES.some((suffix) => base.endsWith(suffix))) return 'archive'
  if (SCRIPT_FILENAMES.has(base)) return 'script'
  if (CONFIG_FILENAMES.has(base) || base.startsWith('.env.')) return 'config'

  const dot = base.lastIndexOf('.')
  const ext = dot > 0 && dot < base.length - 1 ? base.slice(dot + 1) : ''

  if (SHEET_EXTS.has(ext)) return 'sheet'
  if (SLIDE_EXTS.has(ext)) return 'slide'
  if (DOC_EXTS.has(ext)) return 'doc'
  if (DB_EXTS.has(ext)) return 'db'
  if (SCRIPT_EXTS.has(ext)) return 'script'
  if (CONFIG_EXTS.has(ext)) return 'config'
  if (CODE_EXTS.has(ext)) return 'code'
  if (IMAGE_EXTS.has(ext)) return 'image'
  if (AUDIO_EXTS.has(ext)) return 'audio'
  if (VIDEO_EXTS.has(ext)) return 'video'
  if (ARCHIVE_EXTS.has(ext)) return 'archive'

  if (
    mime === 'text/csv' ||
    mime === 'text/tab-separated-values' ||
    mime.includes('spreadsheet') ||
    mime.includes('ms-excel')
  ) {
    return 'sheet'
  }
  if (mime.includes('powerpoint') || mime.includes('presentation')) return 'slide'
  if (
    mime === 'application/pdf' ||
    mime === 'text/markdown' ||
    mime.includes('msword') ||
    mime.includes('wordprocessing') ||
    mime.includes('opendocument.text') ||
    mime === 'application/rtf'
  ) {
    return 'doc'
  }
  if (mime.includes('sql') || mime.includes('sqlite')) return 'db'
  if (mime.includes('shellscript') || mime === 'application/x-sh') return 'script'
  if (
    mime.includes('json') ||
    mime.includes('yaml') ||
    mime.includes('toml') ||
    ((mime === 'application/xml' || mime === 'text/xml') && ext !== 'svg' && ext !== 'html')
  ) {
    return 'config'
  }
  if (mime.startsWith('image/')) return 'image'
  if (mime.startsWith('audio/')) return 'audio'
  if (mime.startsWith('video/')) return 'video'
  if (
    mime === 'application/zip' ||
    mime === 'application/gzip' ||
    mime === 'application/x-tar' ||
    mime === 'application/x-7z-compressed' ||
    mime === 'application/vnd.rar'
  ) {
    return 'archive'
  }
  if (mime.startsWith('text/')) return 'doc'
  return 'file'
}

/** Inline file-type icon injected into sanitized `a.deliverable-inline-link` buttons. */
export function deliverableIconSvg(kind: DeliverableIconKind): string {
  return `<svg xmlns="http://www.w3.org/2000/svg" width="14" height="14" viewBox="0 0 24 24" fill="none" aria-hidden="true" class="deliverable-inline-icon" data-icon-library="hugeicons" data-deliverable-icon="${kind}">${renderChildren(DELIVERABLE_ICONS[kind])}</svg>`
}

/** md-editor injects these as HTML strings (code copy, mermaid copy/zoom); its defaults are Lucide. */
export const markdownIcons: CustomIcon = {
  copy: toSvg(Copy01Icon),
  check: toSvg(Tick02Icon),
  pin: toSvg(PinIcon),
  'pin-off': toSvg(PinOffIcon),
  'collapse-tips': toSvg(CircleArrowLeft01Icon),
}
