/// <reference types="vite/client" />
/// <reference types="vite-plugin-pwa/client" />

declare const __COMMIT_HASH__: string

interface ImportMetaEnv {
  readonly VITE_ENABLE_CLIENT_EXECUTOR?: string
  readonly VITE_ALLOW_UNAUTHENTICATED_CLIENT_EXECUTOR?: string
}

declare module '*.vue' {
  import type { DefineComponent } from 'vue'
  const component: DefineComponent<object, object, unknown>
  export default component
}

// markdown-it's own inline image & link rules, which its type package does not declare.
declare module 'markdown-it/lib/rules_inline/image.mjs' {
  import type { RuleInline } from 'markdown-it/lib/parser_inline.mjs'
  const image: RuleInline
  export default image
}

// Virtual module provided by devRoutesPlugin in vite.config.ts (empty array in production builds).
declare module 'virtual:dev-routes' {
  import type { RouteRecordRaw } from 'vue-router'
  export const devRoutes: RouteRecordRaw[]
}

declare module 'markdown-it/lib/rules_inline/link.mjs' {
  import type { RuleInline } from 'markdown-it/lib/parser_inline.mjs'
  const link: RuleInline
  export default link
}
