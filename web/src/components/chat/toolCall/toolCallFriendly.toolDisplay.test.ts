import { describe, expect, it } from 'vitest'
import { buildFriendlyToolView } from './toolCallFriendly'
import { parseToolResult } from './toolCallFormat'

const done = { status: 'done', resultAvailable: true } as const

describe('structured toolDisplay integration in buildFriendlyToolView', () => {
  it('gates structured toolDisplay on settled status (never while running or errored)', () => {
    const running = buildFriendlyToolView('Glob', { pattern: '*.ts' }, undefined, {
      status: 'running',
      toolDisplay: { kind: 'glob', files: ['premature.ts'], total: 1 },
    })
    expect(running).toMatchObject({ kind: 'glob', files: [], fileCount: 0 })

    const errored = buildFriendlyToolView('Glob', { pattern: '*.ts' }, undefined, {
      status: 'error',
      errorAvailable: true,
      toolDisplay: { kind: 'glob', files: ['stale.ts'], total: 1 },
    })
    expect(errored).toMatchObject({ kind: 'glob', files: [], fileCount: 0 })
  })

  it('slices command output verbatim (preserving trailing whitespace/CRLF) and handles aborted/lost and spills', () => {
    const raw =
      'Environment auto-created: env-1\nWall time: 0.1000 seconds\nProcess exited with code 0\nOutput:\nline1\r\nline2  \r\n'
    const view = buildFriendlyToolView('exec_command', { cmd: 'echo hi' }, raw, {
      ...done,
      toolDisplay: {
        kind: 'command',
        exited: true,
        exit_code: 0,
        header_lines: 4,
        notes: ['Environment auto-created: env-1'],
      },
    })
    expect(view).toMatchObject({
      kind: 'command',
      exited: true,
      exitCode: '0',
      notes: ['Environment auto-created: env-1'],
      output: 'line1\r\nline2  \r\n',
    })

    // Aborted/lost propagate flags without fabricating exitCode "0".
    const aborted = buildFriendlyToolView(
      'exec_command',
      { cmd: 'sleep 5' },
      'Wall time: 0.1 seconds\nProcess exited with code 0\nOutput:\npartial',
      {
        ...done,
        toolDisplay: { kind: 'command', exited: false, aborted: true, header_lines: 3 },
      }
    )
    expect(aborted).toMatchObject({
      kind: 'command',
      exited: false,
      exitCode: '',
      aborted: true,
      output: 'partial',
    })

    // write_stdin accepts only action === 'write' | 'poll', ignoring command metadata without action.
    const stdinLegacy = buildFriendlyToolView(
      'write_stdin',
      { session_id: 'sess-1' },
      'Wall time: 0.1 seconds\nProcess exited with code 7\nOutput:\nhi\n',
      {
        ...done,
        toolDisplay: { kind: 'command', exited: true, exit_code: 0, header_lines: 3 },
      }
    )
    expect(stdinLegacy).toMatchObject({ kind: 'stdin', exitCode: '7', output: 'hi' })

    // Spilled preview cut before all header_lines still keeps structured status/savedPath safely.
    const spilled = buildFriendlyToolView(
      'exec_command',
      { cmd: 'cat huge' },
      'Wall time: 1.0 seconds',
      {
        ...done,
        toolDisplay: {
          kind: 'command',
          exited: true,
          exit_code: 2,
          header_lines: 4,
          saved_path: '/tmp/full.log',
        },
      }
    )
    expect(spilled).toMatchObject({
      kind: 'command',
      exited: true,
      exitCode: '2',
      savedPath: '/tmp/full.log',
      output: 'Wall time: 1.0 seconds',
    })
  })

  it('strips only exact expected Read line prefixes without dropping trailing blank lines', () => {
    const view = buildFriendlyToolView(
      'Read',
      { file_path: 'a.txt' },
      '1\ta\n2\t99\tliteral\n3\t\n',
      {
        ...done,
        toolDisplay: { kind: 'read', target: 'a.txt', start_line: 1, num_lines: 3, total_lines: 3 },
      }
    )
    expect(view?.kind).toBe('read')
    if (view?.kind === 'read') {
      expect(view.lines.map((l) => [l.lineNumber, l.text])).toEqual([
        ['1', 'a'],
        ['2', '99\tliteral'],
        ['3', ''],
      ])
      expect(view.totalLines).toBe(3)
    }

    // Empty file via structured metadata stays on friendly card.
    const emptyView = buildFriendlyToolView(
      'Read',
      { file_path: 'empty.txt' },
      'Warning: the file exists but the contents are empty.',
      {
        ...done,
        toolDisplay: { kind: 'read', target: 'empty.txt', start_line: 1, num_lines: 0 },
      }
    )
    expect(emptyView).toMatchObject({ kind: 'read', numLines: 0, lines: [] })
  })

  it('handles Grep asymmetric -B/-A (including explicit 0 with -C), rejects contradictory metadata, and falls back when matches omitted', () => {
    const view = buildFriendlyToolView(
      'Grep',
      { pattern: 'hit', output_mode: 'content', '-C': 2, '-B': 0, '-A': 1 },
      'ignored legacy text',
      {
        ...done,
        toolDisplay: {
          kind: 'grep',
          mode: 'content',
          num_files: 1,
          num_matches: 1,
          display_limited: true,
          matches: [
            { file: 'a.ts', line: 9, text: 'before should be excluded by -B:0' },
            { file: 'a.ts', line: 10, text: 'the hit', is_match: true },
            { file: 'a.ts', line: 11, text: 'one after' },
            { file: 'a.ts', line: 12, text: 'two after excluded by -A:1' },
          ],
        },
      }
    )
    expect(view?.kind).toBe('grep')
    if (view?.kind === 'grep') {
      expect(view.displayLimited).toBe(true)
      expect(view.contentMatches[0]?.previewLines.map((l) => [l.lineNumber, l.isMatch])).toEqual([
        ['10', true],
        ['11', false],
      ])
    }

    // Omitted structured matches falls back cleanly to legacy text parser.
    const fallback = buildFriendlyToolView(
      'Grep',
      { pattern: 'hit', output_mode: 'content' },
      'src/a.ts:5:hit here',
      {
        ...done,
        toolDisplay: { kind: 'grep', mode: 'content', num_files: 1, num_matches: 1 },
      }
    )
    expect(fallback).toMatchObject({ kind: 'grep', numFiles: 1, numMatches: 1 })
    if (fallback?.kind === 'grep') {
      expect(fallback.contentMatches.map((m) => [m.file, m.lineNumber])).toEqual([
        ['src/a.ts', '5'],
      ])
    }

    // Contradictory metadata (no_matches with num_files > 0) falls back to legacy parser.
    const contradictory = buildFriendlyToolView(
      'Grep',
      { pattern: 'hit' },
      'Found 1 file\nsrc/ok.ts',
      {
        ...done,
        toolDisplay: {
          kind: 'grep',
          mode: 'files_with_matches',
          num_files: 1,
          num_matches: 0,
          no_matches: true,
        },
      }
    )
    expect(contradictory).toMatchObject({ kind: 'grep', numFiles: 1, filenames: ['src/ok.ts'] })
  })

  it('preserves structured Glob paths verbatim and supports truncated 0-hit cloud scan', () => {
    const view = buildFriendlyToolView('Glob', { pattern: '*' }, 'ignored', {
      ...done,
      toolDisplay: {
        kind: 'glob',
        files: ['- bullet-like-name.txt', '1. numbered.txt'],
        total: 2,
      },
    })
    expect(view?.kind).toBe('glob')
    if (view?.kind === 'glob') {
      expect(view.files.map((f) => f.path)).toEqual(['- bullet-like-name.txt', '1. numbered.txt'])
    }

    const scanLimit = buildFriendlyToolView('Glob', { pattern: '*.none' }, 'ignored', {
      ...done,
      toolDisplay: { kind: 'glob', total: 0, truncated: true },
    })
    expect(scanLimit).toMatchObject({
      kind: 'glob',
      files: [],
      noMatches: false,
      truncated: true,
    })
  })

  it('renders Tree({}) with default path and space:/ cloud label', () => {
    const localTree = buildFriendlyToolView('Tree', {}, 'ignored', {
      ...done,
      toolDisplay: {
        kind: 'tree',
        entries: [{ name: 'src', path: 'src/', is_dir: true, depth: 0 }],
        total: 1,
      },
    })
    expect(localTree).toMatchObject({
      kind: 'list',
      displayName: '列出目录',
      path: '.',
      entryCount: 1,
    })

    const cloudTree = buildFriendlyToolView('Tree', { path: 'space:/docs' }, 'ignored', {
      ...done,
      toolDisplay: {
        kind: 'tree',
        target: 'space:/docs',
        entries: [{ name: 'a.md', path: 'a.md', depth: 0, size: '12 B' }],
        total: 1,
        truncated: true,
      },
    })
    expect(cloudTree).toMatchObject({
      kind: 'list',
      displayName: '查看云端文件',
      path: '云端/docs',
      truncated: true,
    })
  })

  it('distinguishes empty-dir Delete (deleted_count === 0) from unknown (undefined) and preserves raw Skill resources', () => {
    const delEmpty = buildFriendlyToolView(
      'Delete',
      { file_path: 'empty', recursive: true },
      'ok',
      {
        ...done,
        toolDisplay: { kind: 'delete', target: 'empty', is_dir: true, deleted_count: 0 },
      }
    )
    expect(delEmpty).toMatchObject({
      kind: 'file-delete',
      displayName: '删除目录',
      isDir: true,
      deletedCount: 0,
      hasResult: true,
    })

    const delUnknown = buildFriendlyToolView('Delete', { file_path: 'a.txt' }, 'ok', {
      ...done,
      toolDisplay: { kind: 'delete', target: 'a.txt' },
    })
    expect(delUnknown).toMatchObject({
      kind: 'file-delete',
      displayName: '删除文件',
      deletedCount: undefined,
      hasResult: true,
    })

    const skill = buildFriendlyToolView('activate_skill', { name: 'pdf' }, 'elided', {
      ...done,
      toolDisplay: {
        kind: 'skill',
        target: 'pdf',
        directory: '/skills/pdf',
        has_bundle: true,
        resources: ['docs/a&amp;b.md'],
      },
    })
    expect(skill).toMatchObject({
      kind: 'skill',
      name: 'pdf',
      resources: ['docs/a&amp;b.md'],
      hasResult: true,
      hasBundle: true,
    })
  })

  it('sanitizes WebSearch URLs and enforces {error} precedence over toolDisplay', () => {
    const search = buildFriendlyToolView('WebSearch', { query: 'go' }, 'ignored', {
      ...done,
      toolDisplay: {
        kind: 'web_search',
        query: 'go',
        result_count: 2,
        results: [
          { title: 'Good', url: 'https://go.dev/', snippet: 'ok' },
          { title: 'Bad', url: 'javascript:alert(1)', snippet: 'xss' },
        ],
      },
    })
    expect(search?.kind).toBe('web-search')
    if (search?.kind === 'web-search') {
      expect(search.results.map((r) => r.url)).toEqual(['https://go.dev/'])
    }

    // {error} takes precedence over any attached toolDisplay.
    const errored = buildFriendlyToolView(
      'Grep',
      { pattern: '(' },
      parseToolResult('{"error":"bad regex"}'),
      {
        ...done,
        toolDisplay: {
          kind: 'grep',
          mode: 'files_with_matches',
          filenames: ['a.ts'],
          num_files: 1,
          num_matches: 0,
        },
      }
    )
    expect(errored).toMatchObject({ kind: 'grep', numFiles: 0, filenames: [] })
  })
})
