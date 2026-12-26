import { describe, expect, it } from 'vitest'
import { displayMeta, parseToolDisplayMeta } from './displayMetadata'

describe('parseToolDisplayMeta', () => {
  it('accepts valid per-tool display payloads including Go omitempty absences', () => {
    expect(
      parseToolDisplayMeta({
        kind: 'command',
        exited: true,
        exit_code: -9,
        header_lines: 3,
        saved_path: '/tmp/out.log',
        notes: ['Killed after timeout.'],
      })
    ).toEqual({
      kind: 'command',
      exited: true,
      exit_code: -9,
      header_lines: 3,
      saved_path: '/tmp/out.log',
      notes: ['Killed after timeout.'],
    })

    // Go omitempty omits exited when false and exit_code when running/aborted/lost.
    expect(parseToolDisplayMeta({ kind: 'command', action: 'poll', session_id: 's1' })).toEqual({
      kind: 'command',
      action: 'poll',
      session_id: 's1',
      exited: false,
    })

    expect(
      parseToolDisplayMeta({
        kind: 'grep',
        mode: 'content',
        matches: [{ file: 'a.ts', line: 10, text: 'hit', is_match: true }],
        num_files: 1,
        num_matches: 1,
        display_limited: true,
      })
    ).toEqual({
      kind: 'grep',
      mode: 'content',
      matches: [{ file: 'a.ts', line: 10, text: 'hit', is_match: true }],
      num_files: 1,
      num_matches: 1,
      display_limited: true,
    })

    expect(parseToolDisplayMeta({ kind: 'glob', truncated: true })).toEqual({
      kind: 'glob',
      total: 0,
      truncated: true,
    })

    expect(
      parseToolDisplayMeta({
        kind: 'tree',
        target: 'space:/docs',
        entries: [{ name: 'a.md', path: 'a.md', depth: 0, size: '10 B' }],
        total: 1,
      })
    ).toEqual({
      kind: 'tree',
      target: 'space:/docs',
      entries: [{ name: 'a.md', path: 'a.md', depth: 0, size: '10 B' }],
      total: 1,
    })

    // Empty dir delete has deleted_count === 0 (distinguished from omitted).
    expect(
      parseToolDisplayMeta({ kind: 'delete', target: 'empty', is_dir: true, deleted_count: 0 })
    ).toEqual({
      kind: 'delete',
      target: 'empty',
      is_dir: true,
      deleted_count: 0,
    })

    expect(
      parseToolDisplayMeta({ kind: 'read', target: 'a.ts', start_line: 1, num_lines: 0 })
    ).toEqual({
      kind: 'read',
      target: 'a.ts',
      start_line: 1,
      num_lines: 0,
    })

    expect(
      parseToolDisplayMeta({
        kind: 'web_search',
        query: 'go',
        results: [{ title: 'Go', url: 'https://go.dev', snippet: 'docs' }],
        result_count: 1,
      })
    ).toEqual({
      kind: 'web_search',
      query: 'go',
      results: [{ title: 'Go', url: 'https://go.dev', snippet: 'docs' }],
      result_count: 1,
    })

    expect(
      parseToolDisplayMeta({
        kind: 'skill',
        target: 'pdf',
        directory: '/skills/pdf',
        has_bundle: true,
        resources: ['a&b.py'],
      })
    ).toEqual({
      kind: 'skill',
      target: 'pdf',
      directory: '/skills/pdf',
      has_bundle: true,
      resources: ['a&b.py'],
    })
  })

  it('rejects unknown kinds and invalid or unsafe numeric fields', () => {
    expect(parseToolDisplayMeta(null)).toBeUndefined()
    expect(parseToolDisplayMeta({ kind: 'future_kind' })).toBeUndefined()
    expect(parseToolDisplayMeta({ kind: 'command', exit_code: 1.5 })).toBeUndefined()
    expect(parseToolDisplayMeta({ kind: 'command', header_lines: -1 })).toBeUndefined()
    expect(parseToolDisplayMeta({ kind: 'grep', mode: 'bad' })).toBeUndefined()
    expect(parseToolDisplayMeta({ kind: 'grep', mode: 'content', num_files: -1 })).toBeUndefined()
    expect(
      parseToolDisplayMeta({
        kind: 'grep',
        mode: 'content',
        matches: [{ file: 'a.ts', line: 0, text: 'bad line 0' }],
      })
    ).toBeUndefined()
    expect(parseToolDisplayMeta({ kind: 'glob', total: -1 })).toBeUndefined()
    expect(parseToolDisplayMeta({ kind: 'delete', target: '' })).toBeUndefined()
    expect(parseToolDisplayMeta({ kind: 'delete', target: 'x', deleted_count: -1 })).toBeUndefined()
    expect(parseToolDisplayMeta({ kind: 'read', target: 'x', num_lines: 1.2 })).toBeUndefined()
    expect(parseToolDisplayMeta({ kind: 'skill', target: '' })).toBeUndefined()

    // Wrong types on optional boolean/string fields must reject the payload.
    expect(parseToolDisplayMeta({ kind: 'command', aborted: 'yes' })).toBeUndefined()
    expect(parseToolDisplayMeta({ kind: 'command', saved_path: 42 })).toBeUndefined()
    expect(parseToolDisplayMeta({ kind: 'grep', mode: 'content', truncated: 1 })).toBeUndefined()
    expect(
      parseToolDisplayMeta({
        kind: 'grep',
        mode: 'content',
        matches: [{ file: 'a.ts', line: 1, text: 'x', is_match: 'true' }],
      })
    ).toBeUndefined()
    expect(parseToolDisplayMeta({ kind: 'glob', no_matches: 'no' })).toBeUndefined()
    expect(
      parseToolDisplayMeta({
        kind: 'tree',
        entries: [{ name: 'a', path: 'a', is_dir: 1 }],
      })
    ).toBeUndefined()
    expect(parseToolDisplayMeta({ kind: 'delete', target: 'x', is_dir: 'true' })).toBeUndefined()
    expect(parseToolDisplayMeta({ kind: 'read', target: 'x', unchanged: 1 })).toBeUndefined()
    expect(
      parseToolDisplayMeta({
        kind: 'web_search',
        query: 'go',
        results: [{ title: 't', url: 'https://go.dev', snippet: 99 }],
      })
    ).toBeUndefined()
    expect(parseToolDisplayMeta({ kind: 'skill', target: 'pdf', directory: 123 })).toBeUndefined()
  })

  it('wires tool_display and sandbox_locked through displayMeta', () => {
    expect(
      displayMeta({
        tool_display: { kind: 'glob', files: ['a.ts'], total: 1 },
        sandbox_locked: true,
      })
    ).toEqual({
      sandboxLocked: true,
      toolDisplay: { kind: 'glob', files: ['a.ts'], total: 1 },
    })

    expect(displayMeta({ tool_display: { kind: 'unknown' } })).toBeUndefined()
  })
})
