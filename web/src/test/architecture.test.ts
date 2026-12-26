// @vitest-environment node
import { readFileSync, readdirSync } from 'node:fs'
import { dirname, join, relative, resolve, sep } from 'node:path'
import { fileURLToPath } from 'node:url'
import ts from 'typescript'
import { describe, expect, it } from 'vitest'

const root = fileURLToPath(new URL('../', import.meta.url))
const isCode = (file: string) => /\.(ts|tsx|vue)$/.test(file) && !/\.(test|spec|d)\.ts$/.test(file)
function sources(dir: string, include: (file: string) => boolean = isCode): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const file = join(dir, entry.name)
    if (entry.isDirectory()) return sources(file, include)
    return include(file) ? [file] : []
  })
}
function imports(file: string): string[] {
  const source = readFileSync(file, 'utf8')
  const script = file.endsWith('.vue')
    ? [...source.matchAll(/<script\b[^>]*>([\s\S]*?)<\/script>/gi)].map((m) => m[1]).join('\n')
    : source
  const parsed = ts.createSourceFile(file, script, ts.ScriptTarget.Latest, true)
  const result: string[] = []
  function visit(node: ts.Node) {
    if (
      (ts.isImportDeclaration(node) || ts.isExportDeclaration(node)) &&
      node.moduleSpecifier &&
      ts.isStringLiteral(node.moduleSpecifier)
    )
      result.push(node.moduleSpecifier.text)
    if (
      ts.isCallExpression(node) &&
      node.expression.kind === ts.SyntaxKind.ImportKeyword &&
      node.arguments[0] &&
      ts.isStringLiteral(node.arguments[0])
    )
      result.push(node.arguments[0].text)
    ts.forEachChild(node, visit)
  }
  visit(parsed)
  return result.map((target) =>
    target.startsWith('@/')
      ? resolve(root, target.slice(2))
      : target.startsWith('.')
        ? resolve(dirname(file), target)
        : target
  )
}

describe('dependency boundaries', () => {
  it('keeps shared below features, features below the application shell, and render helpers free of API adapters', () => {
    const violations: string[] = []
    for (const file of sources(root)) {
      const source = relative(root, file).split(sep).join('/')
      for (const dependency of imports(file)) {
        if (!dependency.startsWith(root)) continue
        const target = relative(root, dependency).split(sep).join('/')
        // Static assets carry no dependency on application behavior.
        if (target.startsWith('assets/')) continue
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
    'experience -> agent',
    'experience -> auth',
    'experience -> chat',
    'settings -> agent',
    'settings -> machines',
    'settings -> provider',
  ]
  const feature = (path: string) => /^features\/([^/]+)(?:\/|$)/.exec(path)?.[1]
  const edges = new Map<string, string>()
  const graph = new Map<string, Set<string>>()
  for (const file of sources(root)) {
    const source = relative(root, file).split(sep).join('/')
    const from = feature(source)
    if (!from) continue
    let neighbors = graph.get(from)
    if (!neighbors) {
      neighbors = new Set()
      graph.set(from, neighbors)
    }
    for (const dependency of imports(file)) {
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
    let nextIndex = 0
    const index = new Map<string, number>()
    const lowlink = new Map<string, number>()
    const onStack = new Set<string>()
    const stack: string[] = []
    const cycles: string[][] = []

    const strongConnect = (node: string) => {
      const nodeIndex = nextIndex++
      let nodeLow = nodeIndex
      index.set(node, nodeIndex)
      lowlink.set(node, nodeLow)
      stack.push(node)
      onStack.add(node)

      for (const neighbor of graph.get(node) ?? []) {
        const neighborIndex = index.get(neighbor)
        if (neighborIndex === undefined) {
          strongConnect(neighbor)
          const neighborLow = lowlink.get(neighbor) ?? nodeLow
          if (neighborLow < nodeLow) nodeLow = neighborLow
          lowlink.set(node, nodeLow)
        } else if (onStack.has(neighbor)) {
          if (neighborIndex < nodeLow) nodeLow = neighborIndex
          lowlink.set(node, nodeLow)
        }
      }

      if (nodeLow === nodeIndex) {
        const component: string[] = []
        let member: string | undefined
        do {
          member = stack.pop()
          if (member === undefined) break
          onStack.delete(member)
          component.push(member)
        } while (member !== node)
        if (component.length > 1) cycles.push(component.sort())
      }
    }

    for (const node of [...graph.keys()].sort()) {
      if (!index.has(node)) strongConnect(node)
    }
    expect(cycles).toEqual([])
  })
})

describe('component domain boundaries', () => {
  // settings and environments must not pull in chat components; shared primitives belong in
  // shared/ui. Recorded legacy edges may only shrink as remaining controls migrate to shared/ui.
  const allowedChatImports = [
    'components/settings/agents/AgentDetailPage.vue -> components/chat/agent/ThinkingControl.vue',
  ]
  const chatImports = new Set<string>()
  for (const file of sources(root)) {
    const source = relative(root, file).split(sep).join('/')
    if (!/^components\/(settings|environments)\//.test(source)) continue
    for (const dependency of imports(file)) {
      if (!dependency.startsWith(root)) continue
      const target = relative(root, dependency).split(sep).join('/')
      if (target.startsWith('components/chat/')) chatImports.add(`${source} -> ${target}`)
    }
  }

  it('keeps components/settings and components/environments free of new components/chat imports', () => {
    expect([...chatImports].filter((edge) => !allowedChatImports.includes(edge)).sort()).toEqual([])
  })

  it('drops recorded component chat-import debt once removed', () => {
    expect(allowedChatImports.filter((edge) => !chatImports.has(edge))).toEqual([])
  })

  it('keeps the two chat compatibility shims as pure wrappers over shared/ui', () => {
    const shims = ['components/chat/PillToggle.vue', 'components/chat/agent/AgentAvatar.vue']
    const violations: string[] = []
    for (const shim of shims) {
      for (const dependency of imports(resolve(root, shim))) {
        if (!dependency.startsWith(root)) continue
        const target = relative(root, dependency).split(sep).join('/')
        if (!target.startsWith('shared/ui/')) violations.push(`${shim} -> ${target}`)
      }
    }
    expect(violations).toEqual([])
  })
})

// The production minifier keeps only the last of a backdrop-filter pair, so writing the
// standard one first ships a rule Chrome cannot read (Safari still blurs via -webkit-).
// a4c9a8f fixed this once for the .glass utility alone; this keeps every rule from regressing.
describe('backdrop-filter pairs', () => {
  it('puts -webkit-backdrop-filter before backdrop-filter in every rule', () => {
    const violations: string[] = []
    for (const file of sources(root, (f) => /\.(css|vue)$/.test(f))) {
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
