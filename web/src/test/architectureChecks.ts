import { existsSync, readFileSync, readdirSync, statSync } from 'node:fs'
import { dirname, join, relative, resolve, sep } from 'node:path'
import ts from 'typescript'

export const isCodeFile = (file: string): boolean =>
  /\.(ts|tsx|vue|js|mjs)$/.test(file) && !/\.(test|spec|d)\.ts$/.test(file)

export function collectFiles(
  dir: string,
  include: (file: string) => boolean = isCodeFile
): string[] {
  if (!existsSync(dir)) return []
  return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const file = join(dir, entry.name)
    if (entry.isDirectory()) return collectFiles(file, include)
    return include(file) ? [file] : []
  })
}

export function resolveModulePath(srcRoot: string, fromFile: string, specifier: string): string {
  const normSrcRoot = resolve(srcRoot)
  const base = specifier.startsWith('@/')
    ? resolve(normSrcRoot, specifier.slice(2))
    : specifier.startsWith('.')
      ? resolve(dirname(fromFile), specifier)
      : null
  if (!base) return specifier

  const candidates = [
    base,
    `${base}.ts`,
    `${base}.tsx`,
    `${base}.vue`,
    `${base}.js`,
    `${base}.mjs`,
    join(base, 'index.ts'),
    join(base, 'index.tsx'),
    join(base, 'index.vue'),
    join(base, 'index.js'),
  ]
  for (const cand of candidates) {
    if (existsSync(cand) && statSync(cand).isFile()) return cand
  }
  return base
}

export function extractImports(srcRoot: string, file: string): string[] {
  const source = readFileSync(file, 'utf8')
  const script = file.endsWith('.vue')
    ? [...source.matchAll(/<script\b[^>]*>([\s\S]*?)<\/script>/gi)].map((m) => m[1]).join('\n')
    : source
  const parsed = ts.createSourceFile(file, script, ts.ScriptTarget.Latest, true)
  const specifiers: string[] = []
  function visit(node: ts.Node) {
    if (
      (ts.isImportDeclaration(node) || ts.isExportDeclaration(node)) &&
      node.moduleSpecifier &&
      ts.isStringLiteral(node.moduleSpecifier)
    ) {
      specifiers.push(node.moduleSpecifier.text)
    }
    if (
      ts.isCallExpression(node) &&
      node.expression.kind === ts.SyntaxKind.ImportKeyword &&
      node.arguments[0] &&
      ts.isStringLiteral(node.arguments[0])
    ) {
      specifiers.push(node.arguments[0].text)
    }
    ts.forEachChild(node, visit)
  }
  visit(parsed)
  return specifiers.map((spec) => resolveModulePath(srcRoot, file, spec))
}

/**
 * Tarjan strongly-connected-components cycle detector. Returns every SCC with
 * > 1 node OR any node with a self-loop, sorted deterministically.
 */
export function findCycles(graph: Map<string, Set<string>>): string[][] {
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

    for (const neighbor of [...(graph.get(node) ?? [])].sort()) {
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
      const hasSelfLoop = component.length === 1 && (graph.get(node)?.has(node) ?? false)
      if (component.length > 1 || hasSelfLoop) {
        cycles.push(component.sort())
      }
    }
  }

  for (const node of [...graph.keys()].sort()) {
    if (!index.has(node)) strongConnect(node)
  }
  return cycles.sort((a, b) => a.join(',').localeCompare(b.join(',')))
}

export function buildComponentGraphs(srcRoot: string): {
  fileGraph: Map<string, Set<string>>
  domainGraph: Map<string, Set<string>>
} {
  const normSrcRoot = resolve(srcRoot)
  const fileGraph = new Map<string, Set<string>>()
  const domainGraph = new Map<string, Set<string>>()
  const domainOf = (rel: string) => /^components\/([^/]+)(?:\/|$)/.exec(rel)?.[1]

  for (const file of collectFiles(resolve(normSrcRoot, 'components'))) {
    const source = relative(normSrcRoot, file).split(sep).join('/')
    if (!fileGraph.has(source)) fileGraph.set(source, new Set())
    const fromDomain = domainOf(source)
    if (fromDomain && !domainGraph.has(fromDomain)) domainGraph.set(fromDomain, new Set())

    for (const dependency of extractImports(normSrcRoot, file)) {
      if (!dependency.startsWith(normSrcRoot + sep)) continue
      const target = relative(normSrcRoot, dependency).split(sep).join('/')
      if (!target.startsWith('components/')) continue
      fileGraph.get(source)?.add(target)
      const toDomain = domainOf(target)
      if (fromDomain && toDomain && toDomain !== fromDomain) {
        domainGraph.get(fromDomain)?.add(toDomain)
        if (!domainGraph.has(toDomain)) domainGraph.set(toDomain, new Set())
      }
    }
  }
  return { fileGraph, domainGraph }
}

function isArchivedWebDoc(relFromWeb: string): boolean {
  if (/^docs\/(refactor|validation)\//.test(relFromWeb)) return true
  if (/^docs\/testing\/PHASE/i.test(relFromWeb)) return true
  if (/(?:^|\/)[^/]+_(?:DESIGN|TRACKER)\.md$/i.test(relFromWeb)) return true
  return false
}

function collectActiveWebDocs(webRoot: string): string[] {
  const normWebRoot = resolve(webRoot)
  const out: string[] = []
  const agents = resolve(normWebRoot, 'AGENTS.md')
  if (existsSync(agents)) out.push(agents)
  for (const file of collectFiles(resolve(normWebRoot, 'docs'), (f) => f.endsWith('.md'))) {
    const rel = relative(normWebRoot, file).split(sep).join('/')
    if (!isArchivedWebDoc(rel)) out.push(file)
  }
  return out.sort()
}

const FRONTEND_REPO_PATH_RE =
  /^(?:web\/)?(?:(?:src\/|e2e\/|scripts\/)[A-Za-z0-9_./-]+\.(?:ts|tsx|vue|css|js|mjs|cjs|json)|docs\/[A-Za-z0-9_./-]+\.md|(?:vite|vitest|playwright(?:\.[a-z]+)?|eslint)\.config\.(?:ts|js)|(?:package\.json|bunfig\.toml|nginx\.conf|Dockerfile|index\.html|chat-motion-lab(?:-frame)?\.html))$/

function isIgnoredDocRef(ref: string): boolean {
  return (
    /[*{}<>…]/.test(ref) ||
    ref === '...' ||
    /^https?:\/\//i.test(ref) ||
    ref.startsWith('#') ||
    ref.startsWith('mailto:')
  )
}

/**
 * Verifies that every backtick-quoted web repo file path and every relative
 * Markdown link in active frontend living docs (web/AGENTS.md and active
 * web/docs/**) resolves to an existing file or directory in the repository.
 */
export function checkFrontendDocRefs(webRoot: string): string[] {
  const repoRoot = resolve(webRoot, '..')
  const violations: string[] = []
  const inlineCodeRe = /`([^`]+)`/g
  const mdLinkRe = /!?\[[^\]]*\]\(([^)\s]+)(?:\s+"[^"]*")?\)/g

  for (const docPath of collectActiveWebDocs(webRoot)) {
    const docRel = relative(webRoot, docPath).split(sep).join('/')
    const lines = readFileSync(docPath, 'utf8').split('\n')
    let inFence = false

    for (let i = 0; i < lines.length; i++) {
      const rawLine = lines[i] ?? ''
      if (rawLine.trim().startsWith('```')) {
        inFence = !inFence
        continue
      }
      if (inFence) continue
      const line = rawLine.replace(/~~[^~]+~~/g, '')

      for (const m of line.matchAll(inlineCodeRe)) {
        const span = (m[1] ?? '').trim()
        if (!span || isIgnoredDocRef(span)) continue
        if (!FRONTEND_REPO_PATH_RE.test(span)) continue
        const candidates = span.startsWith('web/')
          ? [resolve(repoRoot, span)]
          : span.startsWith('docs/')
            ? [resolve(webRoot, span), resolve(repoRoot, span)]
            : [resolve(webRoot, span)]
        if (!candidates.some((target) => existsSync(target))) {
          violations.push(`${docRel}:${i + 1}: missing referenced file ${span}`)
        }
      }

      for (const m of line.matchAll(mdLinkRe)) {
        const rawHref = (m[1] ?? '').trim()
        if (!rawHref || isIgnoredDocRef(rawHref)) continue
        const href = rawHref.split('#')[0]?.split('?')[0] ?? ''
        if (!href) continue
        const target = resolve(dirname(docPath), href)
        if (!existsSync(target)) {
          violations.push(`${docRel}:${i + 1}: broken markdown link ${rawHref}`)
        }
      }
    }
  }
  return violations.sort()
}
