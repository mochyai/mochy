import { describe, expect, it } from 'vitest'
import { parseToolResult } from './toolCallFormat'
import { buildFriendlyToolView, getToolCallFailure } from './toolCallFriendly'

// Requirements: a fetched page shows as its page whatever its text starts with; a
// failed fetch or search keeps its card and reports the failure; a search answer
// without a Links line found nothing.
const done = { status: 'done', resultAvailable: true } as const
const failed = '{"error":"web: upstream: scrape error for https://example.com/a: Forbidden"}'

// Results go through the same parsing the tool card applies.
const call = (name: string, args: Record<string, unknown>, result: string) =>
  buildFriendlyToolView(name, args, parseToolResult(result), done)

describe('WebFetch results', () => {
  it('shows a page whose text starts with a link as its content', () => {
    const page = '[Skip to content](https://example.com/a#main)\n\n# Release notes\n\nBody'
    expect(call('WebFetch', { url: 'https://example.com/a' }, page)).toMatchObject({
      kind: 'web-fetch',
      title: 'Release notes',
      content: expect.stringContaining('Release notes'),
      noContent: false,
    })
  })

  it('keeps the card of a failed fetch and reports the failure', () => {
    expect(call('WebFetch', { url: 'https://example.com/a' }, failed)).toMatchObject({
      kind: 'web-fetch',
      url: 'https://example.com/a',
      content: '',
      noContent: false,
    })
    expect(getToolCallFailure({ status: 'done' }, parseToolResult(failed))).toContain('Forbidden')
  })
})

describe('WebSearch results', () => {
  it('keeps the card of a failed search', () => {
    expect(call('WebSearch', { query: 'release notes' }, failed)).toMatchObject({
      kind: 'web-search',
      query: 'release notes',
      results: [],
      noResults: false,
    })
  })

  it('reads an answer without a Links line as no results', () => {
    const answer =
      'Web search results for query: "release notes"\n\n\nREMINDER: You MUST include the sources above.'
    expect(call('WebSearch', { query: 'release notes' }, answer)).toMatchObject({
      noResults: true,
      results: [],
    })
  })

  it('propagates normalized site host from toolDisplay and falls back title to host when empty', () => {
    const view = buildFriendlyToolView('WebSearch', { query: 'eino' }, undefined, {
      ...done,
      toolDisplay: {
        kind: 'web_search',
        query: 'eino',
        result_count: 4,
        results: [
          {
            title: 'CloudWeGo Eino',
            url: 'https://redirect.example/a',
            site: 'cloudwego.io',
          },
          {
            title: '',
            url: 'https://redirect.example/b',
            site: 'cloudwego.io',
          },
          {
            title: 'Docs',
            url: 'https://redirect.example/c',
            site: 'https://docs.cloudwego.io/guide',
          },
          {
            title: 'Direct',
            url: 'https://example.org/page',
          },
        ],
      },
    })

    expect(view).toMatchObject({
      kind: 'web-search',
      results: [
        {
          title: 'CloudWeGo Eino',
          url: 'https://redirect.example/a',
          host: 'cloudwego.io',
        },
        {
          title: 'cloudwego.io',
          url: 'https://redirect.example/b',
          host: 'cloudwego.io',
        },
        {
          title: 'Docs',
          url: 'https://redirect.example/c',
          host: 'docs.cloudwego.io',
        },
        {
          title: 'Direct',
          url: 'https://example.org/page',
          host: 'example.org',
        },
      ],
    })
  })
})
