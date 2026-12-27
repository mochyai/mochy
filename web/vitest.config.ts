import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vitest/config'
import vue from '@vitejs/plugin-vue'

export default defineConfig({
  plugins: [vue()],
  test: {
    environment: 'jsdom',
    // Reuses one jsdom per worker via node:vm instead of a fresh environment
    // per file, which dominated the run.
    pool: 'vmThreads',
    // A worker restarts between files above this. The default share, RAM /
    // (cores - 1), adds up past the 8GB runner once the main process counts.
    poolOptions: { vmThreads: { memoryLimit: '1.5GB' } },
    include: ['src/**/*.test.ts'],
    exclude: ['node_modules', 'dist', 'e2e'],
    restoreMocks: true,
    clearMocks: true,
    mockReset: true,
    isolate: true,
    setupFiles: ['./src/test/setup.ts'],
    testTimeout: 10000,
    hookTimeout: 10000,
    coverage: {
      provider: 'v8',
      reporter: ['text', 'json', 'html', 'lcov'],
      reportsDirectory: './coverage',
      include: ['src/**/*.{ts,vue}'],
      exclude: [
        'src/**/*.test.ts',
        'src/**/*.spec.ts',
        'src/**/__tests__/**',
        'src/test/**',
        // Dev-only Demo, Preview, Debug, and Lab views live under src/dev/;
        // production views live in src/layout/ and src/components/.
        'src/dev/**',
        'src/main.ts',
        'src/vite-env.d.ts',
        'src/**/*.d.ts',
      ],
      // Architectural-layer anti-regression floors covering all core logic
      // (streaming/SSE protocol, feature domain stores/composables/mappers/
      // utils/lib/api, shared infrastructure, component/layout TS logic, and
      // router) including any newly added feature directory. Presentation views
      // (*.vue) remain in the coverage report for visibility without a hard
      // gate so suites never add shallow mount-only filler tests.
      thresholds: {
        // Streaming transport and AG-UI state machine (highest bar)
        'src/shared/api/sse/**': {
          lines: 90,
          functions: 90,
          branches: 85,
          statements: 90,
        },
        'src/features/chat/composables/agUiStreamHandler.ts': {
          lines: 90,
          functions: 90,
          branches: 88,
          statements: 90,
        },
        // Feature domain logic across all current and future features
        'src/features/*/{stores,composables,mappers,utils,lib}/**': {
          lines: 90,
          functions: 85,
          branches: 82,
          statements: 90,
        },
        'src/features/*/api/**': {
          lines: 90,
          functions: 90,
          branches: 50,
          statements: 90,
        },
        'src/features/**/*.ts': {
          lines: 90,
          functions: 85,
          branches: 80,
          statements: 90,
        },
        // Shared core infrastructure (API clients, stores, composables, motion, theme, services, libs, utils, i18n)
        'src/shared/{api,stores,composables,motion,theme,uri,services,lib,utils,models,experience,i18n}/**':
          {
            lines: 90,
            functions: 85,
            branches: 78,
            statements: 90,
          },
        // Component and layout non-view TypeScript logic (composables, helpers, state machines)
        'src/{components,layout}/**/*.ts': {
          lines: 95,
          functions: 93,
          branches: 84,
          statements: 95,
        },
        // Application router (lazy route import arrows account for lower function %)
        'src/router/**': {
          lines: 90,
          functions: 35,
          branches: 85,
          statements: 90,
        },
      },
    },
  },
  resolve: {
    alias: {
      // The app entry imports the virtual module provided by the production PWA plugin.
      'virtual:pwa-register': 'vite-plugin-pwa/dist/client/dev/register.js',
      'virtual:dev-routes': fileURLToPath(new URL('./src/dev/routes.ts', import.meta.url)),
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
})
