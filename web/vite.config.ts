import { fileURLToPath, URL } from 'node:url'
import { execSync } from 'node:child_process'
import type { ClientRequest, IncomingMessage } from 'node:http'
import { gzipSync } from 'node:zlib'

import {
  defineConfig,
  loadEnv,
  type Plugin,
  type ProxyOptions,
  type Rollup,
  type ServerOptions,
} from 'vite'
import vue from '@vitejs/plugin-vue'
import vueDevTools from 'vite-plugin-vue-devtools'
import tailwindcss from '@tailwindcss/vite'
import { VitePWA } from 'vite-plugin-pwa'

function getCommitHash(): string {
  if (process.env.VITE_COMMIT_HASH) {
    return process.env.VITE_COMMIT_HASH.slice(0, 7)
  }
  try {
    return execSync('git rev-parse --short HEAD', { encoding: 'utf-8' }).trim()
  } catch {
    return 'dev'
  }
}

// Hashed JS/CSS the app needs to paint its first screen: the entry, the ChatLayout
// route chunk (every app route renders it) and their static imports + CSS, plus the
// panes ChatLayout itself loads lazily (settings, sidebars, workspace panes: kept out of
// its first screen, not out of the offline app). Only these are precached; every other
// chunk (mermaid diagram types, cytoscape, katex, terminal, ...) is runtime-cached on
// first use.
//
// Why: most lazy chunks import from the entry, so their hashes change on EVERY deploy.
// Workbox installs precache entries one request at a time, so precaching them all meant
// ~60 serial downloads after each deploy, competing with the app's own requests right
// at cold start, before the update could even activate.
const bootAssets = new Set<string>()
const BOOT_ROUTE_COMPONENT = '/src/layout/ChatLayout.vue'
// SW registration runs on every boot but is dynamically imported (main.ts -> pwa-register ->
// workbox-window), so the static walk misses it. Unprecached, it fails on an offline boot and
// on the first boot after a deploy (origin dropped the old hash): that raises vite:preloadError,
// and the stale-build recovery has to unregister the SW instead of the normal update running.
const BOOT_DYNAMIC_CHUNKS = [/virtual:pwa-register/, /workbox-window/]

// Each chunk statically reachable from `roots`, and every CSS file those chunks import.
function staticGraph(bundle: Rollup.OutputBundle, roots: Rollup.OutputChunk[]): Set<string> {
  const files = new Set<string>()
  const visit = (chunk: Rollup.OutputChunk): void => {
    if (files.has(chunk.fileName)) return
    files.add(chunk.fileName)
    chunk.viteMetadata?.importedCss.forEach((css) => files.add(css))
    for (const dep of chunk.imports) {
      const next = bundle[dep]
      if (next?.type === 'chunk') visit(next)
    }
  }
  roots.forEach(visit)
  return files
}

const chunksOf = (bundle: Rollup.OutputBundle): Rollup.OutputChunk[] =>
  Object.values(bundle).filter((out): out is Rollup.OutputChunk => out.type === 'chunk')

function collectBootAssets(): Plugin {
  return {
    name: 'collect-boot-assets',
    apply: 'build',
    generateBundle(_, bundle) {
      // The modules ChatLayout.vue (and its script block) import dynamically.
      const layoutPanes = new Set(
        [...this.getModuleIds()]
          .filter((id) => id.replace(/\?.*$/, '').endsWith(BOOT_ROUTE_COMPONENT))
          .flatMap((id) => this.getModuleInfo(id)?.dynamicallyImportedIds ?? [])
      )
      const roots = chunksOf(bundle).filter(
        (c) =>
          (c.isEntry && c.facadeModuleId?.endsWith('/index.html')) ||
          c.facadeModuleId?.endsWith(BOOT_ROUTE_COMPONENT) ||
          layoutPanes.has(c.facadeModuleId ?? '') ||
          BOOT_DYNAMIC_CHUNKS.some((re) => re.test(c.facadeModuleId ?? ''))
      )
      if (roots.length !== 2 + layoutPanes.size + BOOT_DYNAMIC_CHUNKS.length) {
        throw new Error(
          `[collect-boot-assets] expected entry + ChatLayout + its ${layoutPanes.size} lazy panes + SW registration, got ${roots.length}`
        )
      }
      bootAssets.clear()
      staticGraph(bundle, roots).forEach((file) => bootAssets.add(file))
    },
  }
}

// The experience frame must never load the app's entry chunk: running it boots the whole
// app inside the frame (main router, auth check), whose sign-in reset clears the chat being
// replayed. The dev server never bundles, so only a build can show this.
function isolateExperienceFrame(): Plugin {
  return {
    name: 'isolate-experience-frame',
    apply: 'build',
    generateBundle(_, bundle) {
      const chunks = chunksOf(bundle)
      const entry = (page: string) =>
        chunks.find((c) => c.isEntry && c.facadeModuleId?.endsWith(page))
      const app = entry('/index.html')
      const frame = entry('/experience-frame.html')
      if (!app || !frame) throw new Error('[isolate-experience-frame] missing app or frame entry')
      const reached = new Set<string>()
      const visit = (chunk: Rollup.OutputChunk): void => {
        if (reached.has(chunk.fileName)) return
        reached.add(chunk.fileName)
        for (const dep of [...chunk.imports, ...chunk.dynamicImports]) {
          const next = bundle[dep]
          if (next?.type === 'chunk') visit(next)
        }
      }
      visit(frame)
      if (reached.has(app.fileName))
        throw new Error(
          `[isolate-experience-frame] the frame reaches the app entry ${app.fileName}`
        )
    },
  }
}

// The app's first screen is the boot route, so index.html preloads its chunks next to
// the entry's: they are fetched and compiled while the entry runs, and the router's
// import finds them in hand.
function preloadBootRoute(): Plugin {
  let base = '/'
  return {
    name: 'preload-boot-route',
    apply: 'build',
    configResolved(config) {
      base = config.base
    },
    transformIndexHtml: {
      order: 'post',
      handler(_, { path, bundle, chunk }) {
        if (path !== '/index.html' || !bundle || !chunk) return
        const route = chunksOf(bundle).find((c) => c.facadeModuleId?.endsWith(BOOT_ROUTE_COMPONENT))
        if (!route) throw new Error('[preload-boot-route] no ChatLayout chunk')
        const preloaded = staticGraph(bundle, [chunk])
        return [...staticGraph(bundle, [route])]
          .filter((file) => file.endsWith('.js') && !preloaded.has(file))
          .map((file) => ({
            tag: 'link',
            attrs: { rel: 'modulepreload', crossorigin: '', href: `${base}${file}` },
            injectTo: 'head' as const,
          }))
      },
    },
  }
}

// Gzipped bytes a cold start downloads (the boot set above) and the whole app's JS and CSS.
// These reference sizes prompt a review of what ships in each set.
const BUNDLE_BUDGET_KIB = { boot: 685, all: 1635 }

function bundleBudget(): Plugin {
  return {
    name: 'bundle-budget',
    apply: 'build',
    generateBundle(_, bundle) {
      const gzipped = (out: Rollup.OutputChunk | Rollup.OutputAsset): number =>
        gzipSync(out.type === 'chunk' ? out.code : out.source, { level: 9 }).length
      let boot = 0
      let all = 0
      for (const out of Object.values(bundle)) {
        if (!/\.(js|css)$/.test(out.fileName)) continue
        const size = gzipped(out)
        all += size
        if (bootAssets.has(out.fileName)) boot += size
      }
      const kib = (n: number) => Math.ceil(n / 1024)
      const sizes = `boot ${kib(boot)}/${BUNDLE_BUDGET_KIB.boot} KiB, all ${kib(all)}/${BUNDLE_BUDGET_KIB.all} KiB gzipped (actual/reference)`
      if (kib(boot) > BUNDLE_BUDGET_KIB.boot || kib(all) > BUNDLE_BUDGET_KIB.all) {
        this.warn(
          `${sizes}\n【必须检查项目卫生】检查首屏和总包中新旧依赖的重复引入与拆分边界。收益明确就当次优化，禁止为凑数牺牲可读性。见 web/AGENTS.md。`
        )
      } else {
        this.info(sizes)
      }
    },
  }
}

const isHashedCode = (url: string): boolean => /^assets\/.+\.(js|css)$/.test(url)

// With MOCHY_LAUNCH_TOKEN set, the dev server sends /api, WebSockets included, to the
// single-form backend on this machine, so the page and its API share one origin
// (VITE_API_BASE_URL empty). That backend accepts only its launch token, which it reads
// from the same variable and hands browsers as the mochy_launch cookie with the pages it
// serves. The proxy puts that cookie first on the page's requests, Host and Origin left as
// they are, so the backend's own cookie rules still decide: same-origin only (it answers
// every origin with Access-Control-Allow-Origin: *), a local Host only. The proxy adds two
// of its own, as the backend does where it hands the cookie out: only a request from this
// machine (a dev server opened with --host gives it to no other device), and none a
// reverse proxy or tunnel on this machine forwarded. A request with its own Authorization
// (OIDC) is judged by that instead.
const DEV_BACKEND = 'http://127.0.0.1:52538'
const LAUNCH_COOKIE = 'mochy_launch'
const PROXY_HEADERS = ['x-forwarded-for', 'x-real-ip', 'forwarded', 'cf-connecting-ip']

const isLoopback = (addr: string | undefined): boolean =>
  !!addr && (addr.startsWith('127.') || addr === '::1' || addr.startsWith('::ffff:127.'))

function devApiProxy(token: string): ProxyOptions {
  const withToken = (proxyReq: ClientRequest, req: IncomingMessage) => {
    if (!isLoopback(req.socket.remoteAddress)) return
    if (PROXY_HEADERS.some((h) => req.headers[h] !== undefined)) return
    // Cookies ignore ports: one the browser kept from the backend's own pages may come
    // along, and the backend reads the first of a name.
    const sent = proxyReq.getHeader('cookie')
    proxyReq.setHeader('Cookie', [`${LAUNCH_COOKIE}=${token}`, sent].filter(Boolean).join('; '))
  }
  return {
    target: DEV_BACKEND,
    ws: true,
    configure: (proxy) => {
      proxy.on('proxyReq', withToken)
      proxy.on('proxyReqWs', withToken)
    },
  }
}

// No token, no proxy: /api stays the dev server's own, as for tests that mock it.
function devServer(mode: string): ServerOptions | undefined {
  const env = loadEnv(mode, fileURLToPath(new URL('.', import.meta.url)), '')
  const token = env.MOCHY_LAUNCH_TOKEN
  return token ? { proxy: { '/api': devApiProxy(token) } } : undefined
}

const VIRTUAL_DEV_ROUTES = 'virtual:dev-routes'
const RESOLVED_VIRTUAL_DEV_ROUTES = '\0' + VIRTUAL_DEV_ROUTES
const DEV_ROUTES_ENTRY = fileURLToPath(new URL('./src/dev/routes.ts', import.meta.url))

// Exposes src/dev/routes.ts only in dev server or explicit VITE_ENABLE_DEV_ROUTES builds,
// keeping production bundles and src/ router code completely free of src/dev/ imports.
function devRoutesPlugin(): Plugin {
  let enabled = false
  return {
    name: 'dev-routes',
    configResolved(config) {
      enabled =
        config.command === 'serve' ||
        loadEnv(config.mode, config.root, '').VITE_ENABLE_DEV_ROUTES === 'true'
    },
    resolveId(id) {
      if (id === VIRTUAL_DEV_ROUTES) return RESOLVED_VIRTUAL_DEV_ROUTES
    },
    load(id) {
      if (id !== RESOLVED_VIRTUAL_DEV_ROUTES) return
      return enabled
        ? `export { devRoutes } from ${JSON.stringify(DEV_ROUTES_ENTRY)}`
        : 'export const devRoutes = []'
    },
  }
}

// https://vite.dev/config/
export default defineConfig(({ mode }) => ({
  base: '/',
  server: devServer(mode),
  build: {
    // Fonts load by unicode-range, so none is inlined: a small subset inlined into a stylesheet
    // would ship to everyone (and into the precache) whether its characters appear or not.
    assetsInlineLimit: (file: string) => (file.endsWith('.woff2') ? false : undefined),
    rollupOptions: {
      input: {
        app: fileURLToPath(new URL('./index.html', import.meta.url)),
        experienceFrame: fileURLToPath(new URL('./experience-frame.html', import.meta.url)),
      },
      // Keeps each entry chunk to its own module, so modules both pages share land in
      // shared chunks instead of the app's entry (see isolateExperienceFrame).
      preserveEntrySignatures: 'strict',
    },
  },
  plugins: [
    vue(),
    vueDevTools(),
    tailwindcss(),
    devRoutesPlugin(),
    collectBootAssets(),
    preloadBootRoute(),
    isolateExperienceFrame(),
    bundleBudget(),
    // Precache the built shell so an iOS home-screen app that the OS evicted from
    // memory cold-starts from disk cache instead of re-downloading over the network.
    // This does NOT prevent eviction (that's RAM-driven, out of our control) — it
    // removes the blank reload after one. We reuse the hand-written
    // public/manifest.webmanifest (manifest: false) rather than generating one.
    VitePWA({
      registerType: 'autoUpdate',
      manifest: false,
      injectRegister: null, // registration is done explicitly in main.ts
      workbox: {
        globPatterns: ['**/*.{js,css,html,ico,png,svg,woff,woff2}'],
        // Fonts only some text or some systems need stay out of every install: Jakarta's italic
        // and Windows' Noto Sans SC slices (4 MB). The fonts cache below keeps them once fetched.
        globIgnores: ['**/plus-jakarta-sans-*-italic-*.woff2', '**/noto-sans-sc-*.woff2'],
        // SPA fallback: any navigation (e.g. /chat/settings deep link) resolves to
        // the cached index.html shell so the app boots offline / on flaky network.
        navigateFallback: '/index.html',
        // ...EXCEPT real server navigations: OIDC login (window.location ->
        // /api/auth/login) and any /api/* must hit the network, not the SPA shell.
        navigateFallbackDenylist: [/^\/api\//],
        cleanupOutdatedCaches: true,
        clientsClaim: true,
        skipWaiting: true,
        // Notification clicks: see public/notification-sw.js.
        importScripts: ['/notification-sw.js'],
        // Precache = HTML shell, icons, fonts + the boot graph (see bootAssets).
        manifestTransforms: [
          (entries) => ({
            manifest: entries.filter((e) => !isHashedCode(e.url) || bootAssets.has(e.url)),
            warnings: [],
          }),
        ],
        // Everything else under /assets/ is content-hashed (immutable), so cache-first is
        // always correct. Unlike precache, this cache is NOT purged when a new SW
        // activates, so an already-open old page keeps its lazy chunks after a deploy.
        runtimeCaching: [
          {
            // Fonts get their own cache, so Noto Sans SC slices (up to ~100) never push old lazy
            // chunks out of lazy-assets.
            urlPattern: ({ url, sameOrigin }) =>
              sameOrigin && url.pathname.startsWith('/assets/') && url.pathname.endsWith('.woff2'),
            handler: 'CacheFirst',
            options: {
              cacheName: 'fonts',
              expiration: { maxEntries: 150, maxAgeSeconds: 60 * 60 * 24 * 365 },
              cacheableResponse: { statuses: [200] },
            },
          },
          {
            urlPattern: ({ url, sameOrigin }) => sameOrigin && url.pathname.startsWith('/assets/'),
            handler: 'CacheFirst',
            options: {
              cacheName: 'lazy-assets',
              expiration: { maxEntries: 300, maxAgeSeconds: 60 * 60 * 24 * 30 },
              cacheableResponse: { statuses: [200] },
            },
          },
        ],
      },
    }),
  ],
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
  define: {
    __COMMIT_HASH__: JSON.stringify(getCommitHash()),
  },
}))
