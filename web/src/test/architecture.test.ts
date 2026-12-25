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
  // shell wires the mount hooks). chat and experience import each other; that cycle is debt
  // to remove.
  const allowed = [
    'chat -> agent',
    'chat -> experience',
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
  for (const file of sources(root)) {
    const source = relative(root, file).split(sep).join('/')
    const from = feature(source)
    if (!from) continue
    for (const dependency of imports(file)) {
      const to = feature(relative(root, dependency).split(sep).join('/'))
      if (to && to !== from && !edges.has(`${from} -> ${to}`))
        edges.set(`${from} -> ${to}`, `${source} -> ${relative(root, dependency)}`)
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
