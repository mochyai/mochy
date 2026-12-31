// @vitest-environment node
import { createHash } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { relative, resolve, sep } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import {
  buildComponentGraphs,
  checkFrontendDocRefs,
  collectFiles,
  extractImports,
  findCycles,
} from './architectureChecks'

const root = resolve(fileURLToPath(new URL('../', import.meta.url)))
const webRoot = resolve(root, '..')

describe('dependency boundaries', () => {
  it('keeps shared below features, features below the application shell, and render helpers free of API adapters', () => {
    const violations: string[] = []
    for (const file of collectFiles(root)) {
      const source = relative(root, file).split(sep).join('/')
      for (const dependency of extractImports(root, file)) {
        if (!dependency.startsWith(root)) continue
        const target = relative(root, dependency).split(sep).join('/')
        // Static assets carry no dependency on application behavior.
        if (target.startsWith('assets/')) continue
        if (!source.startsWith('dev/') && target.startsWith('dev/'))
          violations.push(`${source} -> ${target}`)
        if (source.startsWith('shared/') && !target.startsWith('shared/'))
          violations.push(`${source} -> ${target}`)
        if (source.startsWith('features/') && !/^(features|shared)\//.test(target))
          violations.push(`${source} -> ${target}`)
        if (source.startsWith('components/chat/messageBubble/') && /(^|\/)api(\/|$)/.test(target))
          violations.push(`${source} -> ${target}`)
        // Tool call views render; protocol and transport live in features.
        if (
          /^components\/chat\/(ToolCall|toolCall\/)/.test(source) &&
          /(^|\/)api(\/|$)/.test(target)
        )
          violations.push(`${source} -> ${target}`)
      }
    }
    expect(violations).toEqual([])
  })
})

describe('feature dependencies', () => {
  // Every feature-to-feature import that exists today. The list may only shrink: a new edge
  // means shared code belongs in shared/ or the shell should wire the two together. chat and
  // machines never import each other (machines mounts devices into conversations; the app
  // shell wires the mount hooks). The feature graph must stay acyclic.
  const allowed = [
    'chat -> agent',
    'chat -> provider',
    'container-terminal -> container-inspector',
    'settings -> agent',
    'settings -> machines',
    'settings -> provider',
  ]
  const feature = (path: string) => /^features\/([^/]+)(?:\/|$)/.exec(path)?.[1]
  const edges = new Map<string, string>()
  const graph = new Map<string, Set<string>>()
  for (const file of collectFiles(root)) {
    const source = relative(root, file).split(sep).join('/')
    const from = feature(source)
    if (!from) continue
    let neighbors = graph.get(from)
    if (!neighbors) {
      neighbors = new Set()
      graph.set(from, neighbors)
    }
    for (const dependency of extractImports(root, file)) {
      const to = feature(relative(root, dependency).split(sep).join('/'))
      if (to && to !== from) {
        neighbors.add(to)
        if (!graph.has(to)) graph.set(to, new Set())
        if (!edges.has(`${from} -> ${to}`))
          edges.set(`${from} -> ${to}`, `${source} -> ${relative(root, dependency)}`)
      }
    }
  }

  it('adds no feature-to-feature import beyond the recorded ones', () => {
    expect(
      [...edges].filter(([edge]) => !allowed.includes(edge)).map(([, example]) => example)
    ).toEqual([])
  })

  it('drops recorded edges that no longer exist', () => {
    expect(allowed.filter((edge) => !edges.has(edge))).toEqual([])
  })

  it('keeps the feature dependency graph acyclic', () => {
    expect(findCycles(graph)).toEqual([])
  })
})

describe('component domain boundaries and cycles', () => {
  // settings and environments must not pull in chat components; shared primitives belong in
  // shared/ui. Recorded legacy edges may only shrink as remaining controls migrate to shared/ui.
  const allowedChatImports = [
    'components/settings/agents/AgentDetailPage.vue -> components/chat/agent/ThinkingControl.vue',
  ]
  // Exact top-level component-domain SCCs that exist today (solely due to allowedChatImports
  // above). Any new 2+ domain cycle or expansion of {chat, settings} fails immediately.
  const allowedDomainCycles: string[][] = [['chat', 'settings']]
  const chatImports = new Set<string>()
  for (const file of collectFiles(root)) {
    const source = relative(root, file).split(sep).join('/')
    if (!/^components\/(settings|environments)\//.test(source)) continue
    for (const dependency of extractImports(root, file)) {
      if (!dependency.startsWith(root)) continue
      const target = relative(root, dependency).split(sep).join('/')
      if (target.startsWith('components/chat/')) chatImports.add(`${source} -> ${target}`)
    }
  }

  const { fileGraph, domainGraph } = buildComponentGraphs(root)

  it('keeps components/settings and components/environments free of new components/chat imports', () => {
    expect([...chatImports].filter((edge) => !allowedChatImports.includes(edge)).sort()).toEqual([])
  })

  it('drops recorded component chat-import debt once removed', () => {
    expect(allowedChatImports.filter((edge) => !chatImports.has(edge))).toEqual([])
  })

  it('keeps the components/ file-level import graph strictly acyclic', () => {
    expect(findCycles(fileGraph)).toEqual([])
  })

  it('keeps top-level component-domain SCCs confined to recorded legacy cycles', () => {
    expect(findCycles(domainGraph)).toEqual(allowedDomainCycles)
  })

  it('keeps the remaining chat compatibility shim as a pure wrapper over shared/ui', () => {
    const shims = ['components/chat/agent/AgentAvatar.vue']
    const violations: string[] = []
    for (const shim of shims) {
      for (const dependency of extractImports(root, resolve(root, shim))) {
        if (!dependency.startsWith(root)) continue
        const target = relative(root, dependency).split(sep).join('/')
        if (!target.startsWith('shared/ui/')) violations.push(`${shim} -> ${target}`)
      }
    }
    expect(violations).toEqual([])
  })
})

describe('frontend living documentation references', () => {
  it('keeps every file path and markdown link in web/AGENTS.md and active web/docs/ valid', () => {
    expect(checkFrontendDocRefs(webRoot)).toEqual([])
  })
})

// The production minifier keeps only the last of a backdrop-filter pair, so writing the
// standard one first ships a rule Chrome cannot read (Safari still blurs via -webkit-).
// a4c9a8f fixed this once for the .glass utility alone; this keeps every rule from regressing.
describe('backdrop-filter pairs', () => {
  it('puts -webkit-backdrop-filter before backdrop-filter in every rule', () => {
    const violations: string[] = []
    for (const file of collectFiles(root, (f) => /\.(css|vue)$/.test(f))) {
      const source = readFileSync(file, 'utf8')
      for (const block of source.matchAll(/\{([^{}]*)\}/g)) {
        const body = block[1] ?? ''
        const standard = body.search(/(?<![-\w])backdrop-filter\s*:/)
        const prefixed = body.search(/-webkit-backdrop-filter\s*:/)
        if (standard !== -1 && prefixed > standard) {
          const line = source.slice(0, (block.index ?? 0) + standard).split('\n').length
          violations.push(`${relative(root, file).split(sep).join('/')}:${line}`)
        }
      }
    }
    expect(violations).toEqual([])
  })
})

describe('content security policy and self-hosted assets', () => {
  it('authorizes every inline script in web/index.html by exact SHA-256 hash in web/Caddyfile', () => {
    const html = readFileSync(resolve(webRoot, 'index.html'), 'utf8')
    const expectedHashes: string[] = []
    for (const match of html.matchAll(/<script\b([^>]*)>([\s\S]*?)<\/script\b[^>]*>/gi)) {
      if (/\bsrc\s*=/.test(match[1] ?? '')) continue
      const digest = createHash('sha256')
        .update(match[2] ?? '', 'utf8')
        .digest('base64')
      expectedHashes.push(`'sha256-${digest}'`)
    }
    expect(expectedHashes.length).toBeGreaterThan(0)

    const caddyfile = readFileSync(resolve(webRoot, 'Caddyfile'), 'utf8')
    expect(caddyfile).toMatch(/@backend\s+path\s+\/api\s+\/api\/\*\s+\/readyz\s+\/livez/)
    expect(caddyfile).toMatch(/handle\s+@backend\s*\{/)

    const headerBlockMatch = caddyfile.match(/\bheader\s*\{([\s\S]*?)\}/)
    expect(headerBlockMatch).not.toBeNull()
    const headerBlock = headerBlockMatch?.[1] ?? ''

    const cspMatches = [...caddyfile.matchAll(/Content-Security-Policy\s+"([^"]+)"/g)]
    expect(cspMatches.length).toBe(1)
    const csp = cspMatches[0]?.[1] ?? ''
    expect(headerBlock).toContain(`Content-Security-Policy "${csp}"`)
    expect(headerBlock).toContain('X-Content-Type-Options "nosniff"')
    expect(headerBlock).toContain('Referrer-Policy "strict-origin-when-cross-origin"')
    expect(headerBlock).toContain('X-Frame-Options "SAMEORIGIN"')
    expect(headerBlock).toContain(
      'Permissions-Policy "camera=(), microphone=(), geolocation=(), payment=(), usb=()"'
    )

    expect(csp).toContain("default-src 'self'")
    expect(csp).toContain('connect-src *')
    expect(csp).not.toContain("'unsafe-eval'")
    expect(csp).not.toContain('unpkg.com')
    for (const hash of expectedHashes) {
      expect(csp).toContain(hash)
    }
  })

  it('keeps production source free of unpkg.com and confines third-party favicon aggregators to ToolCallFavicon', () => {
    const globallyForbidden = ['unpkg.com']
    const faviconOwner = 'components/chat/toolCall/ToolCallFavicon.vue'
    const faviconAggregators = ['cn.cravatar.com', 'favicon.im', 'icons.duckduckgo.com']
    const hits: string[] = []
    for (const file of collectFiles(root, (f) => /\.(ts|tsx|js|mjs|vue|css)$/.test(f))) {
      const rel = relative(root, file).split(sep).join('/')
      if (rel.includes('.test.') || rel.startsWith('test/')) continue
      const content = readFileSync(file, 'utf8')
      const disallowed =
        rel === faviconOwner ? globallyForbidden : [...globallyForbidden, ...faviconAggregators]
      for (const host of disallowed) {
        if (content.includes(host)) hits.push(`${rel}: ${host}`)
      }
    }
    expect(hits).toEqual([])
  })
})
