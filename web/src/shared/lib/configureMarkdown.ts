import { config } from 'md-editor-v3'
import { createLazyMermaid } from '@/shared/lib/mermaidLoader'
import { createLazyECharts } from '@/shared/lib/echartsLoader'
import { createFenceCachePlugin } from '@/shared/lib/fenceCachePlugin'
import { installMarkdownAssetGuards } from '@/shared/lib/markdownAssets'
import { sanitizingMermaid } from '@/shared/lib/markdownSanitizer'
import { darkPie } from '@/shared/theme/palette'

/**
 * Configures md-editor-v3 consistently across the app: self-hosted highlight/KaTeX
 * guards, lazy sanitizing mermaid, lazy echarts, code-fence caching, and
 * responsive/dark-theme mermaid settings.
 */
export function configureMarkdown(isDark: boolean) {
  installMarkdownAssetGuards()
  // mermaid (~600KB) 不进入口 chunk：md-editor 拿到的是同步可用的代理实例（不会回退去 CDN 注入），
  // 真实库在首屏可交互后的空闲时间预加载；预加载完成前出现的图表由 render 等待加载后再渲染。
  // 画出的 svg 先过 markdown 的净化再交给 md-editor：它把新画的图直接插进页面。
  const mermaid = sanitizingMermaid(createLazyMermaid())
  // Mermaid's dark theme fills pie slices with near-blacks and writes light text on the light
  // done and active gantt bars; both get the palette's slices and their dark label ink.
  const pie = darkPie()
  const darkThemeVariables = {
    ...Object.fromEntries(pie.slices.map((color, i) => [`pie${i + 1}`, color])),
    pieSectionTextColor: pie.label,
    taskTextDarkColor: pie.label,
  }
  // Mermaid also paints a done or active task's label with taskTextDarkColor, !important under the
  // diagram's id, when the label does not fit its bar and sits beside it on the dark chart. Only a
  // rule in mermaid's own id-scoped sheet outranks that, so the light chart ink goes in as themeCSS.
  const darkThemeCSS =
    'text.taskTextOutsideRight, text.taskTextOutsideLeft { fill: hsl(var(--mermaid-text)) !important; }'
  // md-editor re-initializes mermaid through this on every app theme change; boot goes through it
  // too, once the app's theme is known (below).
  const mermaidConfig = (base: Parameters<typeof mermaid.initialize>[0]) => ({
    ...base,
    // md-editor draws diagrams off-screen at 1366px or wider and a gantt spans the width it is
    // given, its text fixed in px, so shrunk into a bubble its text came out about 2px. It is laid
    // out about as wide as a bubble lets a diagram be: a phone's, or a desktop window's (470px at
    // 768 wide, 777px at 1280). The window is read when mermaid initializes, at boot and on a theme
    // change; a window resized across 768 keeps the earlier width until then.
    gantt: {
      useWidth:
        typeof matchMedia === 'function' && matchMedia('(min-width: 768px)').matches ? 560 : 300,
    },
    ...(base.theme === 'dark' && { themeVariables: darkThemeVariables, themeCSS: darkThemeCSS }),
  })

  config({
    editorExtensions: {
      mermaid: {
        instance: mermaid,
      },
      // 按需加载本地 chunk：只有消息里真的出现 ```echarts 图表时才拉取，避免常规会话占用额外内存。
      echarts: {
        instance: createLazyECharts(),
      },
    },
    // Closed code fences keep their highlighted HTML while a reply streams.
    markdownItPlugins: (plugins) => [...plugins, createFenceCachePlugin()],
    mermaidConfig,
  })

  // Diagrams start in the app's theme, the same one md-editor switches mermaid to on a change.
  mermaid.initialize(mermaidConfig({ startOnLoad: false, theme: isDark ? 'dark' : 'default' }))

  return { mermaid }
}
