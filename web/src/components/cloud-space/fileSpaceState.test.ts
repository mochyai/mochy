import { afterEach, describe, expect, it } from 'vitest'
import { BookOpenText, Code2, Download, FileText, Folder, Image, Upload, Zap } from '@/shared/icons'
import type { CloudFile } from '@/features/cloud-space'
import {
  HOME_FOLDER_ORDER,
  bumpFileSpaceTree,
  fileSpaceDetailRevision,
  fileSpaceShowHidden,
  fileSpaceTreeRevision,
  formatSpaceUri,
  getAgentSpaceKind,
  isHiddenSegment,
  isHiddenSpacePath,
  isSpaceEntryVisible,
  normalizeSpacePath,
  resolveUploadFolderTitle,
  sortSpaceEntries,
  spaceFolderIcon,
  splitSpacePath,
  toggleFileSpaceHidden,
} from './fileSpaceState'

const makeEntry = (
  overrides: Partial<CloudFile> & Pick<CloudFile, 'name' | 'path'>
): CloudFile => ({
  id: overrides.id ?? overrides.path,
  is_dir: false,
  size: 128,
  content_type: 'text/plain',
  created_at: '2026-01-01T00:00:00Z',
  ...overrides,
})

describe('fileSpaceState', () => {
  afterEach(() => {
    fileSpaceShowHidden.value = false
    fileSpaceTreeRevision.value = 0
    fileSpaceDetailRevision.value = 0
  })

  it('bumps tree and detail revisions appropriately and toggles hidden visibility state', () => {
    expect(fileSpaceTreeRevision.value).toBe(0)
    expect(fileSpaceDetailRevision.value).toBe(0)
    bumpFileSpaceTree()
    bumpFileSpaceTree({ detailSynced: true })
    expect(fileSpaceTreeRevision.value).toBe(2)
    expect(fileSpaceDetailRevision.value).toBe(1)

    expect(fileSpaceShowHidden.value).toBe(false)
    toggleFileSpaceHidden()
    expect(fileSpaceShowHidden.value).toBe(true)
    toggleFileSpaceHidden()
    expect(fileSpaceShowHidden.value).toBe(false)
  })

  it('normalizes, splits, and formats space paths into canonical URIs', () => {
    expect(normalizeSpacePath()).toBe('')
    expect(normalizeSpacePath(null)).toBe('')
    expect(normalizeSpacePath('')).toBe('')
    expect(normalizeSpacePath('///')).toBe('')
    expect(normalizeSpacePath('/Documents/reports/q1.md/')).toBe('Documents/reports/q1.md')
    expect(normalizeSpacePath('Projects/app')).toBe('Projects/app')

    expect(splitSpacePath()).toEqual([])
    expect(splitSpacePath(null)).toEqual([])
    expect(splitSpacePath('/')).toEqual([])
    expect(splitSpacePath('/Documents//2026/q1.md/')).toEqual(['Documents', '2026', 'q1.md'])

    expect(formatSpaceUri()).toBe('space:/')
    expect(formatSpaceUri(null)).toBe('space:/')
    expect(formatSpaceUri('/Documents/100% draft #1?.md/')).toBe(
      'space:/Documents/100%25 draft %231%3F.md'
    )
  })

  it('detects hidden segments, hidden paths, and agent space kinds', () => {
    expect(isHiddenSegment('.env')).toBe(true)
    expect(isHiddenSegment('.agents')).toBe(true)
    expect(isHiddenSegment('notes.md')).toBe(false)
    expect(isHiddenSegment('')).toBe(false)

    expect(isHiddenSpacePath()).toBe(false)
    expect(isHiddenSpacePath('Documents/notes.md')).toBe(false)
    expect(isHiddenSpacePath('.env')).toBe(true)
    expect(isHiddenSpacePath('/Documents/.cache/data.json')).toBe(true)

    expect(getAgentSpaceKind()).toBeNull()
    expect(getAgentSpaceKind('.agents')).toBeNull()
    expect(getAgentSpaceKind('.agents/other/file.md')).toBeNull()
    expect(getAgentSpaceKind('Documents/memories/note.md')).toBeNull()
    expect(getAgentSpaceKind('.agents/memories')).toBe('memories')
    expect(getAgentSpaceKind('/.agents/memories/2026.md')).toBe('memories')
    expect(getAgentSpaceKind('.agents/skills')).toBe('skills')
    expect(getAgentSpaceKind('.agents/skills/demo/SKILL.md')).toBe('skills')
  })

  it('computes entry visibility for normal, hidden, and agent-space paths', () => {
    const dotFile = { name: '.env', path: '.env' }
    const hiddenAncestor = { name: 'data.json', path: '.cache/data.json' }
    const memoryEntry = { name: 'note.md', path: '.agents/memories/note.md' }
    const nestedHiddenMemory = { name: 'draft.md', path: '.agents/memories/.drafts/draft.md' }
    const hiddenNameMemory = { name: '.secret.md', path: '.agents/memories/.secret.md' }
    const skillEntry = { name: 'SKILL.md', path: '.agents/skills/writer/SKILL.md' }
    const regularEntry = { name: 'readme.md', path: 'Documents/readme.md' }

    expect(isSpaceEntryVisible(dotFile, true)).toBe(true)
    expect(isSpaceEntryVisible(hiddenAncestor, true)).toBe(true)
    expect(isSpaceEntryVisible(nestedHiddenMemory, true)).toBe(true)

    expect(isSpaceEntryVisible(dotFile, false)).toBe(false)
    expect(isSpaceEntryVisible(hiddenAncestor, false)).toBe(false)
    expect(isSpaceEntryVisible(memoryEntry, false)).toBe(true)
    expect(isSpaceEntryVisible(nestedHiddenMemory, false)).toBe(false)
    expect(isSpaceEntryVisible(hiddenNameMemory, false)).toBe(false)
    expect(isSpaceEntryVisible(skillEntry, false)).toBe(true)
    expect(isSpaceEntryVisible(regularEntry, false)).toBe(true)
  })

  it('sorts directories before files, visible before hidden, and pins home folders at root only', () => {
    const entries: CloudFile[] = [
      makeEntry({ name: 'zeta.txt', path: 'zeta.txt' }),
      makeEntry({ name: '.env', path: '.env' }),
      makeEntry({ name: 'alpha.txt', path: 'alpha.txt' }),
      makeEntry({ name: '.agents', path: '.agents', is_dir: true }),
      makeEntry({ name: 'Uploads', path: 'Uploads', is_dir: true }),
      makeEntry({ name: 'AlphaDir', path: 'AlphaDir', is_dir: true }),
      makeEntry({ name: 'Documents', path: 'Documents', is_dir: true }),
      makeEntry({ name: 'ZebraDir', path: 'ZebraDir', is_dir: true }),
      makeEntry({ name: 'Projects', path: 'Projects', is_dir: true }),
    ]
    const originalNames = entries.map((e) => e.name)

    const rootSorted = sortSpaceEntries(entries, true)
    expect(entries.map((e) => e.name)).toEqual(originalNames)
    expect(HOME_FOLDER_ORDER).toEqual(['Documents', 'Pictures', 'Projects', 'Downloads', 'Uploads'])
    expect(rootSorted.map((e) => e.name)).toEqual([
      'Documents',
      'Projects',
      'Uploads',
      'AlphaDir',
      'ZebraDir',
      '.agents',
      'alpha.txt',
      'zeta.txt',
      '.env',
    ])

    const subSorted = sortSpaceEntries(entries, false)
    expect(subSorted.map((e) => e.name)).toEqual([
      'AlphaDir',
      'Documents',
      'Projects',
      'Uploads',
      'ZebraDir',
      '.agents',
      'alpha.txt',
      'zeta.txt',
      '.env',
    ])
  })

  it('maps known File Space folders to dedicated icons and falls back to Folder', () => {
    expect(spaceFolderIcon('Documents')).toBe(FileText)
    expect(spaceFolderIcon('Pictures')).toBe(Image)
    expect(spaceFolderIcon('Projects')).toBe(Code2)
    expect(spaceFolderIcon('Downloads')).toBe(Download)
    expect(spaceFolderIcon('Uploads')).toBe(Upload)
    expect(spaceFolderIcon('memories')).toBe(BookOpenText)
    expect(spaceFolderIcon('skills')).toBe(Zap)
    expect(spaceFolderIcon('Custom')).toBe(Folder)
  })

  it('resolves upload folder titles from live tree activity or falls back to server snapshots', () => {
    const boundFolder = makeEntry({
      name: 'tree-1',
      path: 'Uploads/tree-1',
      is_dir: true,
      session_tree: 'tree-1',
      session_title: 'Snapshot Title',
      session_version: 3,
    })

    // Non-directories or unbound folders return empty
    expect(resolveUploadFolderTitle(makeEntry({ name: 'a.txt', path: 'a.txt' }), {})).toBe('')
    expect(
      resolveUploadFolderTitle(makeEntry({ name: 'Uploads', path: 'Uploads', is_dir: true }), {})
    ).toBe('')

    // Missing, unchanged, or older live tree falls back to session_title
    expect(resolveUploadFolderTitle(boundFolder, {})).toBe('Snapshot Title')
    expect(
      resolveUploadFolderTitle(boundFolder, {
        'tree-1': { unchanged: true, version: 5, branches: [{ primary: true, title: 'Live' }] },
      })
    ).toBe('Snapshot Title')
    expect(
      resolveUploadFolderTitle(boundFolder, {
        'tree-1': { version: 2, branches: [{ primary: true, title: 'Stale' }] },
      })
    ).toBe('Snapshot Title')
    expect(resolveUploadFolderTitle({ ...boundFolder, session_title: undefined }, {})).toBe('')

    // Deleted tree clears the resolved title
    expect(
      resolveUploadFolderTitle(boundFolder, {
        'tree-1': { deleted: true, version: 4, branches: [{ primary: true, title: 'Gone' }] },
      })
    ).toBe('')

    // Live tree prefers primary branch, else first branch, else empty
    expect(
      resolveUploadFolderTitle(boundFolder, {
        'tree-1': {
          version: 3,
          branches: [
            { primary: false, title: 'Secondary' },
            { primary: true, title: 'Primary Title' },
          ],
        },
      })
    ).toBe('Primary Title')
    expect(
      resolveUploadFolderTitle(
        { ...boundFolder, session_version: undefined },
        {
          'tree-1': {
            version: 0,
            branches: [{ title: 'First Branch' }],
          },
        }
      )
    ).toBe('First Branch')
    expect(
      resolveUploadFolderTitle(boundFolder, {
        'tree-1': { version: 4, branches: [] },
      })
    ).toBe('')
  })
})
