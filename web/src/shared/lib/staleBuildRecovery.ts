import type { Router } from 'vue-router'

declare global {
  interface Window {
    // Defined by the inline #stale-build-recovery script in index.html (it must run
    // before any bundled JS). Returns true if a recovery reload was started.
    __recoverStaleBuild?: () => boolean
    // Defined by the same inline script: tears down SWs + Cache Storage in parallel
    // (bounded to 1.5s) and navigates via a cache-busting ?__reload= URL.
    __forceRefresh?: () => void
  }
}

// Messages browsers use when a dynamic import / its preloaded CSS can't be fetched —
// typically a hashed chunk from an older build that origin no longer serves.
const CHUNK_LOAD_ERROR =
  /Failed to fetch dynamically imported module|Importing a module script failed|error loading dynamically imported module|Unable to preload CSS/i

export const isChunkLoadError = (err: unknown): boolean =>
  err instanceof Error && CHUNK_LOAD_ERROR.test(err.message)

// Delegate manual force-refresh to the single implementation in index.html so the
// bounded SW/Cache teardown and ?__reload= navigation never drift from automatic recovery.
export const forceRefreshToLatest = (target: Window = window): void => {
  if (typeof target.__forceRefresh === 'function') {
    target.__forceRefresh()
    return
  }
  target.location.reload()
}

// A route component that fails to load leaves <router-view> empty forever (bare
// background, no UI). Hand those failures to the index.html recovery routine, which
// owns the reload/loop-guard policy for both entry and lazy chunks.
export const installStaleBuildRecovery = (router: Router, target: Window = window): void => {
  const recover = (): boolean => target.__recoverStaleBuild?.() ?? false

  // Vite fires this for every failed dynamic import and CSS preload.
  target.addEventListener('vite:preloadError', () => {
    recover()
  })
  router.onError((err) => {
    if (isChunkLoadError(err)) recover()
  })
}
