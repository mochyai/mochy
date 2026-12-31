import { describe, expect, it } from 'vitest'
import { displayMeta, parseToolDisplayMeta } from './displayMetadata'

describe('parseToolDisplayMeta', () => {
  it('accepts valid flat per-tool display payloads including Go omitempty absences', () => {
    expect(
      parseToolDisplayMeta({
        command: {
          exited: true,
          exit_code: -9,
          header_lines: 3,
          saved_path: '/tmp/out.log',
          notes: ['Killed after timeout.'],
        },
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
    expect(parseToolDisplayMeta({ command: { action: 'poll', session_id: 's1' } })).toEqual({
      kind: 'command',
      action: 'poll',
      session_id: 's1',
      exited: false,
    })

    expect(
      parseToolDisplayMeta({
        grep: {
          mode: 'content',
          matches: [{ file: 'a.ts', line: 10, text: 'hit', is_match: true }],
          num_files: 1,
          num_matches: 1,
          display_limited: true,
        },
      })
    ).toEqual({
      kind: 'grep',
      mode: 'content',
      matches: [{ file: 'a.ts', line: 10, text: 'hit', is_match: true }],
      num_files: 1,
      num_matches: 1,
      display_limited: true,
    })

    expect(parseToolDisplayMeta({ glob: { truncated: true } })).toEqual({
      kind: 'glob',
      total: 0,
      truncated: true,
    })

    expect(
      parseToolDisplayMeta({
        tree: {
          target: 'space:/docs',
          entries: [{ name: 'a.md', path: 'a.md', depth: 0, size: '10 B' }],
          total: 1,
        },
      })
    ).toEqual({
      kind: 'tree',
      target: 'space:/docs',
      entries: [{ name: 'a.md', path: 'a.md', depth: 0, size: '10 B' }],
      total: 1,
    })

    // Empty dir delete has deleted_count === 0 (distinguished from omitted).
    expect(
      parseToolDisplayMeta({ delete: { target: 'empty', is_dir: true, deleted_count: 0 } })
    ).toEqual({
      kind: 'delete',
      target: 'empty',
      is_dir: true,
      deleted_count: 0,
    })

    expect(parseToolDisplayMeta({ read: { target: 'a.ts', start_line: 1, num_lines: 0 } })).toEqual(
      {
        kind: 'read',
        target: 'a.ts',
        start_line: 1,
        num_lines: 0,
      }
    )

    expect(
      parseToolDisplayMeta({
        web_search: {
          query: 'go',
          results: [{ title: 'Go', url: 'https://go.dev', snippet: 'docs' }],
          result_count: 1,
        },
      })
    ).toEqual({
      kind: 'web_search',
      query: 'go',
      results: [{ title: 'Go', url: 'https://go.dev', snippet: 'docs' }],
      result_count: 1,
    })

    expect(
      parseToolDisplayMeta({
        web_search: {
          query: 'eino',
          results: [
            {
              title: 'CloudWeGo Eino',
              url: 'https://redirect.example/a',
              snippet: 'framework',
              site: 'cloudwego.io',
            },
          ],
          result_count: 1,
        },
      })
    ).toEqual({
      kind: 'web_search',
      query: 'eino',
      results: [
        {
          title: 'CloudWeGo Eino',
          url: 'https://redirect.example/a',
          snippet: 'framework',
          site: 'cloudwego.io',
        },
      ],
      result_count: 1,
    })

    expect(
      parseToolDisplayMeta({
        skill: {
          target: 'pdf',
          directory: '/skills/pdf',
          has_bundle: true,
          resources: ['a&b.py'],
        },
      })
    ).toEqual({
      kind: 'skill',
      target: 'pdf',
      directory: '/skills/pdf',
      has_bundle: true,
      resources: ['a&b.py'],
    })
  })

  it('rejects unknown keys, unreleased tool_display wrapper, and invalid or unsafe numeric fields', () => {
    expect(parseToolDisplayMeta(null)).toBeUndefined()
    expect(parseToolDisplayMeta({ future_kind: { ok: true } })).toBeUndefined()
    expect(
      parseToolDisplayMeta({ tool_display: { kind: 'glob', files: ['a.ts'], total: 1 } })
    ).toBeUndefined()
    expect(parseToolDisplayMeta({ command: { exit_code: 1.5 } })).toBeUndefined()
    expect(parseToolDisplayMeta({ command: { header_lines: -1 } })).toBeUndefined()
    expect(parseToolDisplayMeta({ grep: { mode: 'bad' } })).toBeUndefined()
    expect(parseToolDisplayMeta({ grep: { mode: 'content', num_files: -1 } })).toBeUndefined()
    expect(
      parseToolDisplayMeta({
        grep: {
          mode: 'content',
          matches: [{ file: 'a.ts', line: 0, text: 'bad line 0' }],
        },
      })
    ).toBeUndefined()
    expect(parseToolDisplayMeta({ glob: { total: -1 } })).toBeUndefined()
    expect(parseToolDisplayMeta({ delete: { target: '' } })).toBeUndefined()
    expect(parseToolDisplayMeta({ delete: { target: 'x', deleted_count: -1 } })).toBeUndefined()
    expect(parseToolDisplayMeta({ read: { target: 'x', num_lines: 1.2 } })).toBeUndefined()
    expect(parseToolDisplayMeta({ skill: { target: '' } })).toBeUndefined()

    // Wrong types on optional boolean/string fields must reject the payload.
    expect(parseToolDisplayMeta({ command: { aborted: 'yes' } })).toBeUndefined()
    expect(parseToolDisplayMeta({ command: { saved_path: 42 } })).toBeUndefined()
    expect(parseToolDisplayMeta({ grep: { mode: 'content', truncated: 1 } })).toBeUndefined()
    expect(
      parseToolDisplayMeta({
        grep: {
          mode: 'content',
          matches: [{ file: 'a.ts', line: 1, text: 'x', is_match: 'true' }],
        },
      })
    ).toBeUndefined()
    expect(parseToolDisplayMeta({ glob: { no_matches: 'no' } })).toBeUndefined()
    expect(
      parseToolDisplayMeta({
        tree: {
          entries: [{ name: 'a', path: 'a', is_dir: 1 }],
        },
      })
    ).toBeUndefined()
    expect(parseToolDisplayMeta({ delete: { target: 'x', is_dir: 'true' } })).toBeUndefined()
    expect(parseToolDisplayMeta({ read: { target: 'x', unchanged: 1 } })).toBeUndefined()
    expect(
      parseToolDisplayMeta({
        web_search: {
          query: 'go',
          results: [{ title: 't', url: 'https://go.dev', snippet: 99 }],
        },
      })
    ).toBeUndefined()
    expect(
      parseToolDisplayMeta({
        web_search: {
          query: 'go',
          results: [{ title: 't', url: 'https://go.dev', site: 99 }],
        },
      })
    ).toBeUndefined()
    expect(parseToolDisplayMeta({ skill: { target: 'pdf', directory: 123 } })).toBeUndefined()
  })

  it('wires flat display keys alongside background_task, tool_output, and sandbox_locked', () => {
    const toolOutput = {
      original_bytes: 50000,
      saved_bytes: 50000,
      complete: true,
      preview: 'head...',
      path: '/tmp/out.log',
    }
    expect(
      displayMeta({
        command: { session_id: 's1', header_lines: 2 },
        background_task: { task_id: 'ex_1', status: 'running' },
        tool_output: toolOutput,
        sandbox_locked: true,
      })
    ).toEqual({
      sandboxLocked: true,
      backgroundTask: { task_id: 'ex_1', status: 'running' },
      toolOutput,
      toolDisplay: { kind: 'command', session_id: 's1', header_lines: 2, exited: false },
    })

    // Structured display omitted (e.g. over size cap) or absent leaves orthogonal metadata intact.
    expect(
      displayMeta({
        background_task: { task_id: 'ex_2', status: 'running' },
      })
    ).toEqual({
      backgroundTask: { task_id: 'ex_2', status: 'running' },
    })

    // Unreleased wrapper is ignored and absent structured keys return undefined for legacy fallback.
    expect(
      displayMeta({ tool_display: { kind: 'glob', files: ['a.ts'], total: 1 } })
    ).toBeUndefined()
    expect(displayMeta({ unknown: { foo: 'bar' } })).toBeUndefined()
    expect(displayMeta({})).toBeUndefined()
  })
})
