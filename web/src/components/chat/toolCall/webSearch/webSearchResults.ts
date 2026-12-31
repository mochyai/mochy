// Web search hits as the search tool returns them: objects, plain URL lists, content
// blocks, or a text result with a "Links:" JSON line; deduplicated by URL.
import { t } from '@/shared/i18n'
import { getStringField, isPlainObject } from '../toolCallFormat'

export interface FriendlyWebSearchResult {
  id: string
  title: string
  url: string
  host: string
  snippet: string
}

export function getUrlHost(url: string): string {
  if (!url) return ''
  try {
    return new URL(url).host
  } catch {
    return url.replace(/^https?:\/\//i, '').split(/[/?#]/)[0] ?? ''
  }
}

function sanitizeWebSearchUrl(value: string): string {
  const trimmed = value.trim()
  if (!trimmed) return ''
  try {
    const parsed = new URL(trimmed)
    return parsed.protocol === 'http:' || parsed.protocol === 'https:' ? parsed.href : ''
  } catch {
    return ''
  }
}

function getWebSearchHitFromObject(
  item: Record<string, unknown>,
  index: number
): FriendlyWebSearchResult | null {
  const url = sanitizeWebSearchUrl(getStringField(item, ['url', 'href', 'link']))
  if (!url) return null

  const host =
    getUrlHost(getStringField(item, ['site']).trim()).replace(/^\.+|\.+$/g, '') || getUrlHost(url)
  const title =
    getStringField(item, ['title', 'name']).trim() ||
    host ||
    t('tools.webSearch.resultFallback', { index: index + 1 })
  const snippet = getStringField(item, [
    'snippet',
    'description',
    'summary',
    'content',
    'text',
    'body',
  ]).trim()

  return {
    id: `${index}-${url}`,
    title,
    url,
    host,
    snippet,
  }
}

function appendWebSearchHitsFromArray(items: unknown[], results: FriendlyWebSearchResult[]): void {
  for (const item of items) {
    if (typeof item === 'string') {
      const url = sanitizeWebSearchUrl(item)
      if (!url) continue
      results.push({
        id: `${results.length}-${url}`,
        title: getUrlHost(url) || url,
        url,
        host: getUrlHost(url),
        snippet: '',
      })
      continue
    }

    if (!isPlainObject(item)) continue
    const hit = getWebSearchHitFromObject(item, results.length)
    if (hit) results.push(hit)
  }
}

function appendWebSearchHitsFromBlocks(
  blocks: unknown[],
  results: FriendlyWebSearchResult[]
): void {
  for (const block of blocks) {
    if (Array.isArray(block)) {
      appendWebSearchHitsFromArray(block, results)
      continue
    }

    if (!isPlainObject(block)) continue
    for (const key of ['content', 'hits', 'results', 'items', 'links']) {
      const value = block[key]
      if (Array.isArray(value)) appendWebSearchHitsFromArray(value, results)
    }
  }
}

export function getWebSearchResultsFromObject(
  parsedResult: Record<string, unknown>
): FriendlyWebSearchResult[] {
  const results: FriendlyWebSearchResult[] = []

  for (const key of ['results', 'hits', 'items', 'links', 'web']) {
    const value = parsedResult[key]
    if (!Array.isArray(value)) continue

    if (value.some((item) => isPlainObject(item) && Array.isArray(item.content))) {
      appendWebSearchHitsFromBlocks(value, results)
    } else {
      appendWebSearchHitsFromArray(value, results)
    }
  }

  return dedupeWebSearchResults(results)
}

export function getWebSearchResultsFromString(parsedResult: string): FriendlyWebSearchResult[] {
  const results: FriendlyWebSearchResult[] = []
  const linkPattern = /^Links:\s*(\[[^\n]+\])\s*$/gim
  let match: RegExpExecArray | null

  while ((match = linkPattern.exec(parsedResult))) {
    const links = match[1]
    if (!links) continue
    try {
      const parsedLinks = JSON.parse(links) as unknown
      if (Array.isArray(parsedLinks)) appendWebSearchHitsFromArray(parsedLinks, results)
    } catch {
      // Ignore malformed link blocks and let the caller fall back to raw details.
    }
  }

  return dedupeWebSearchResults(results)
}

function dedupeWebSearchResults(results: FriendlyWebSearchResult[]): FriendlyWebSearchResult[] {
  const seen = new Set<string>()
  const deduped: FriendlyWebSearchResult[] = []

  for (const result of results) {
    if (seen.has(result.url)) continue
    seen.add(result.url)
    deduped.push({
      ...result,
      id: `${deduped.length}-${result.url}`,
    })
  }

  return deduped
}
