#!/usr/bin/env node
/**
 * Deterministically generates all 16 README comparison SVG charts:
 *   - 8 English default SVGs: docs/assets/readme-*-{light,dark}.svg
 *   - 8 Chinese SVGs:         docs/assets/readme-*-{light,dark}.zh-CN.svg
 *
 * Usage: node scripts/docs/gen-readme-charts.mjs
 */
import { writeFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const ASSETS = resolve(ROOT, 'docs/assets')

const FONT =
  "&#39;Plus Jakarta Sans&#39;, -apple-system, BlinkMacSystemFont, &#39;PingFang SC&#39;, &#39;Hiragino Sans GB&#39;, &#39;Noto Sans CJK SC&#39;, &#39;Microsoft YaHei&#39;, sans-serif"
const TABULAR = 'font-variant-numeric="tabular-nums" style="font-variant-numeric:tabular-nums"'
const esc = (s) =>
  String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')

const THEMES = {
  light: {
    bg: '#f6f6f8',
    ink: '#252527',
    ink2: '#555558',
    ink3: '#6b6b6e',
    accent: '#6459b6',
    accentText: '#5f53af',
    line: '#1f1f22',
    lineOp: '0.07',
    axisOp: '0.145',
    barMuted: '#a4a4a8',
    barMutedOp: '0.38',
    pass: '#57ae84',
    otherOnly: '#de7678',
    emptyFill: '#ffffff',
    emptyStroke: '#1f1f22',
    emptyStrokeOp: '0.09',
    hatchStroke: '#6b6b6e',
    hatchWash: '#f6f6f8',
    hatchWashOp: '0.46',
    s1Fill: '#7a7a7d',
    s1FillOp: '0.42',
    s1StrokeOp: '0.45',
    s2Fill: '#a4a4a8',
    s2FillOp: '0.18',
    s2KeyOp: '0.20',
    s2Stroke: '#7a7a7d',
    s2StrokeOp: '0.26',
    mochyToolOp: '0.18',
    mochyToolStrokeOp: '0.42',
    areaTopOp: '0.2',
    haloOp: '0.16',
    codexLine: '#8c8c8f',
    claudeLine: '#6b6b6e',
    cardRim: null,
  },
  dark: {
    bg: '#161617',
    ink: '#eaeaec',
    ink2: '#b7b7ba',
    ink3: '#9e9ea1',
    accent: '#a8a5eb',
    accentText: '#a8a5eb',
    line: '#eeeef2',
    lineOp: '0.08',
    axisOp: '0.15',
    barMuted: '#616165',
    barMutedOp: '0.48',
    pass: '#4a9a74',
    otherOnly: '#c86668',
    emptyFill: '#212125',
    emptyStroke: '#eeeef2',
    emptyStrokeOp: '0.08',
    hatchStroke: '#9e9ea1',
    hatchWash: '#161617',
    hatchWashOp: '0.48',
    s1Fill: '#808083',
    s1FillOp: '0.52',
    s1StrokeOp: '0.45',
    s2Fill: '#616165',
    s2FillOp: '0.24',
    s2KeyOp: '0.26',
    s2Stroke: '#808083',
    s2StrokeOp: '0.32',
    mochyToolOp: '0.26',
    mochyToolStrokeOp: '0.52',
    areaTopOp: '0.24',
    haloOp: '0.2',
    codexLine: '#737376',
    claudeLine: '#9e9ea1',
    cardRim: true,
  },
}

const cardRimDef = (id) =>
  `<linearGradient id="${id}-card-rim" x1="0%" y1="0%" x2="100%" y2="100%"><stop offset="0%" stop-color="#ffffff" stop-opacity="0.11"/><stop offset="45%" stop-color="#ffffff" stop-opacity="0.05"/><stop offset="100%" stop-color="#ffffff" stop-opacity="0.075"/></linearGradient>`

const cardBorder = (t, id, w, h) =>
  t.cardRim
    ? `<rect x="0.5" y="0.5" width="${w - 1}" height="${h - 1}" rx="19.5" fill="none" stroke="url(#${id}-card-rim)" stroke-width="1"/>`
    : `<rect x="0.5" y="0.5" width="${w - 1}" height="${h - 1}" rx="19.5" fill="none" stroke="${t.line}" stroke-opacity="${t.lineOp}" stroke-width="1"/>`

// Single source of truth for measured metrics shared by English and Chinese charts.
// 81-task outcome matrix (row-major 9x9): P = pass, O = only opponent passed, N = neither passed.
const MOCHY_MATRIX = [
  'PPPPPPNPN',
  'NPPPPPPPP',
  'PPPNPNPNP',
  'NOPPPOPNN',
  'PNNPNPPPN',
  'PPPNNNPNN',
  'NONPPNONP',
  'NPNOPPPNN',
  'POPPNPOPP',
]
const CLAUDE_MATRIX = [
  'PPPOPPNPN',
  'NPPPPPPPP',
  'PPPNPNONP',
  'NPPPPPONN',
  'PNNPNOPPN',
  'POPNNNPNN',
  'NPNPONPNP',
  'NPNPPPONN',
  'PPPPNPPPO',
]

const BENCHMARK_DATA = (() => {
  let total = 0
  let mochyPass = 0
  let claudePass = 0
  let both = 0
  let mochyOnly = 0
  let claudeOnly = 0
  let neither = 0
  for (let r = 0; r < MOCHY_MATRIX.length; r++) {
    for (let c = 0; c < MOCHY_MATRIX[r].length; c++) {
      total++
      const m = MOCHY_MATRIX[r][c] === 'P'
      const cl = CLAUDE_MATRIX[r][c] === 'P'
      if (m) mochyPass++
      if (cl) claudePass++
      if (m && cl) both++
      else if (m) mochyOnly++
      else if (cl) claudeOnly++
      else neither++
    }
  }
  const pct = (n, d) => ((n / d) * 100).toFixed(1)
  const swe = { total: 20, mochy: 17, claude: 16 }
  const tb = { total: 61, mochy: 30, claude: 30 }
  return {
    total,
    mochyPass,
    claudePass,
    mochyPct: pct(mochyPass, total),
    claudePct: pct(claudePass, total),
    both,
    mochyOnly,
    claudeOnly,
    neither,
    swe: { ...swe, mochyPct: pct(swe.mochy, swe.total), claudePct: pct(swe.claude, swe.total) },
    tb: { ...tb, mochyPct: pct(tb.mochy, tb.total), claudePct: pct(tb.claude, tb.total) },
  }
})()

const CLOUD_RESILIENCE_METRICS = [
  { x: 36, val: '30', unit: 'ms', dx: 5, accent: false },
  { x: 267, val: '99.3', unit: '%', dx: 2, accent: true },
  { x: 498, val: '220', unit: 'ms', dx: 5, accent: false },
  { x: 729, val: '175', unit: 'ms', dx: 5, accent: false },
]

const renderMatrix = (rows, startX, t) => {
  const out = []
  for (let r = 0; r < rows.length; r++) {
    const y = 164 + r * 22.5
    for (let c = 0; c < rows[r].length; c++) {
      const x = startX + c * 22.5
      const cell = rows[r][c]
      if (cell === 'N') {
        out.push(
          `<rect x="${x + 0.5}" y="${y + 0.5}" width="15" height="15" rx="4" fill="${t.emptyFill}" stroke="${t.emptyStroke}" stroke-opacity="${t.emptyStrokeOp}" stroke-width="1"/>`
        )
      } else {
        const fill = cell === 'P' ? t.pass : t.otherOnly
        out.push(`<rect x="${x}" y="${y}" width="16" height="16" rx="4.5" fill="${fill}"/>`)
      }
    }
  }
  return out.join('')
}

// --- 1. Benchmark ---
function renderBenchmark(theme, locale) {
  const t = THEMES[theme]
  const id = `readme-benchmark-${theme}`
  const isZh = locale === 'zh-CN'
  const b = BENCHMARK_DATA
  const copy = isZh
    ? {
        aria: `同模型公开基准实测：总通过率 Mochy ${b.mochyPct}% (${b.mochyPass}/${b.total}) vs Claude Code ${b.claudePct}% (${b.claudePass}/${b.total})；SWE-bench Verified ${b.swe.mochyPct}% vs ${b.swe.claudePct}%；Terminal-Bench 4.1 ${b.tb.mochyPct}% vs ${b.tb.claudePct}%；共 ${b.total} 题逐题对比矩阵`,
        title: '同模型公开基准实测',
        overall: '总通过率',
        tasks81: ` · ${b.total} 题`,
        tasks20: ` · ${b.swe.total} 题`,
        tasks61: ` · ${b.tb.total} 题`,
        matrixTitle: '逐题过题矩阵',
        legend: [
          { x: 730, label: '通过', kind: 'pass' },
          { x: 784, label: '仅对方过', kind: 'other' },
          { x: 862, label: '双方未过', kind: 'none' },
        ],
        summary: (c) =>
          `双方同过 <tspan fill="${c.ink}" font-weight="600">${b.both}</tspan><tspan> · 仅 Mochy </tspan><tspan fill="${c.accentText}" font-weight="600">${b.mochyOnly}</tspan><tspan> · 仅 Claude Code </tspan><tspan fill="${c.ink2}" font-weight="600">${b.claudeOnly}</tspan><tspan> · 双方未过 </tspan><tspan fill="${c.ink3}" font-weight="500">${b.neither}</tspan>`,
        footer: 'DeepSeek-V4.1-Flash 官方直连 · max 思考 · 327K 输出 · 1M 上下文 · pass@1',
      }
    : {
        aria: `Public benchmarks on the same model: overall pass rate Mochy ${b.mochyPct}% (${b.mochyPass}/${b.total}) vs Claude Code ${b.claudePct}% (${b.claudePass}/${b.total}); SWE-bench Verified ${b.swe.mochyPct}% vs ${b.swe.claudePct}%; Terminal-Bench 4.1 ${b.tb.mochyPct}% vs ${b.tb.claudePct}%; ${b.total}-task outcome matrix`,
        title: 'Public Benchmarks (Same Model)',
        overall: 'Overall Pass Rate',
        tasks81: ` · ${b.total} tasks`,
        tasks20: ` · ${b.swe.total} tasks`,
        tasks61: ` · ${b.tb.total} tasks`,
        matrixTitle: 'Per-Task Matrix',
        legend: [
          { x: 706, label: 'Pass', kind: 'pass' },
          { x: 764, label: 'Other only', kind: 'other' },
          { x: 856, label: 'Neither', kind: 'none' },
        ],
        summary: (c) =>
          `Both <tspan fill="${c.ink}" font-weight="600">${b.both}</tspan><tspan> · Mochy only </tspan><tspan fill="${c.accentText}" font-weight="600">${b.mochyOnly}</tspan><tspan> · Claude Code only </tspan><tspan fill="${c.ink2}" font-weight="600">${b.claudeOnly}</tspan><tspan> · Neither </tspan><tspan fill="${c.ink3}" font-weight="500">${b.neither}</tspan>`,
        footer: 'DeepSeek-V4.1-Flash direct API · max thinking · 327K output · 1M context · pass@1',
      }

  const legendSvg = copy.legend
    .map((item) => {
      const box =
        item.kind === 'none'
          ? `<rect x="${item.x}" y="101.5" width="10" height="10" rx="3" fill="${t.emptyFill}" stroke="${t.emptyStroke}" stroke-opacity="${t.emptyStrokeOp}" stroke-width="1"/>`
          : `<rect x="${item.x}" y="101.5" width="10" height="10" rx="3" fill="${item.kind === 'pass' ? t.pass : t.otherOnly}"/>`
      const fill = item.kind === 'none' ? t.ink3 : t.ink2
      const weight = item.kind === 'none' ? '400' : '500'
      return `${box}<text x="${item.x + 14}" y="111" text-anchor="start" fill="${fill}" font-family="${FONT}" font-size="12" font-weight="${weight}">${esc(item.label)}</text>`
    })
    .join('')

  return (
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 960 458" width="960" height="458" role="img" aria-label="${esc(copy.aria)}">` +
    `<title>${esc(copy.title)}</title>` +
    (t.cardRim ? `<defs>${cardRimDef(id)}</defs>` : '') +
    `<rect x="0" y="0" width="960" height="458" rx="20" fill="${t.bg}"/>` +
    `<text x="36" y="58" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="26" font-weight="600" letter-spacing="-0.025em">${esc(copy.title)}</text>` +
    `<line x1="464" y1="100" x2="464" y2="400" stroke="${t.line}" stroke-opacity="${t.lineOp}" stroke-width="1"/>` +
    `<text x="36" y="112" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="15" font-weight="600">${esc(copy.overall)}<tspan fill="${t.ink3}" font-size="13" font-weight="400">${esc(copy.tasks81)}</tspan></text>` +
    `<text x="36" y="142" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="13" font-weight="600" ${TABULAR}>Mochy<tspan fill="${t.ink3}" font-weight="400"> · </tspan><tspan fill="${t.accentText}" font-size="14" font-weight="600">${b.mochyPass}</tspan><tspan fill="${t.ink3}" font-size="12.5" font-weight="400">/${b.total}</tspan></text>` +
    `<text x="36" y="182" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="36" font-weight="600" letter-spacing="-0.025em" ${TABULAR}>${b.mochyPct}<tspan dx="2" font-size="15" font-weight="500" letter-spacing="0" fill="${t.ink2}">%</tspan></text>` +
    `<text x="180" y="177" text-anchor="middle" fill="${t.ink3}" font-family="${FONT}" font-size="14" font-weight="400">vs</text>` +
    `<text x="220" y="142" text-anchor="start" fill="${t.ink2}" font-family="${FONT}" font-size="13" font-weight="400" ${TABULAR}>Claude Code<tspan fill="${t.ink3}" font-weight="400"> · </tspan><tspan fill="${t.ink2}" font-size="14" font-weight="600">${b.claudePass}</tspan><tspan fill="${t.ink3}" font-size="12.5" font-weight="400">/${b.total}</tspan></text>` +
    `<text x="220" y="182" text-anchor="start" fill="${t.ink3}" font-family="${FONT}" font-size="36" font-weight="600" letter-spacing="-0.025em" ${TABULAR}>${b.claudePct}<tspan dx="2" font-size="15" font-weight="500" letter-spacing="0" fill="${t.ink3}">%</tspan></text>` +
    `<line x1="36" y1="206" x2="428" y2="206" stroke="${t.line}" stroke-opacity="${t.lineOp}" stroke-width="1"/>` +
    `<text x="36" y="234" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="15" font-weight="600">SWE-bench Verified<tspan fill="${t.ink3}" font-size="13" font-weight="400">${esc(copy.tasks20)}</tspan></text>` +
    `<text x="36" y="263.5" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="13.5" font-weight="600">Mochy</text>` +
    `<rect x="132" y="248" width="158.1" height="22" rx="4" fill="${t.accent}"/>` +
    `<text x="300.1" y="263.5" text-anchor="start" fill="${t.accentText}" font-family="${FONT}" font-size="13.5" font-weight="600" ${TABULAR}>${b.swe.mochyPct}%<tspan dx="6" fill="${t.ink3}" font-size="12.5" font-weight="400">${b.swe.mochy}/${b.swe.total}</tspan></text>` +
    `<text x="36" y="295.5" text-anchor="start" fill="${t.ink2}" font-family="${FONT}" font-size="13" font-weight="400">Claude Code</text>` +
    `<rect x="132" y="280" width="148.8" height="22" rx="4" fill="${t.barMuted}" fill-opacity="${t.barMutedOp}"/>` +
    `<text x="290.8" y="295.5" text-anchor="start" fill="${t.ink2}" font-family="${FONT}" font-size="13" font-weight="500" ${TABULAR}>${b.swe.claudePct}%<tspan dx="6" fill="${t.ink3}" font-size="12.5" font-weight="400">${b.swe.claude}/${b.swe.total}</tspan></text>` +
    `<text x="36" y="330" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="15" font-weight="600">Terminal-Bench 4.1<tspan fill="${t.ink3}" font-size="13" font-weight="400">${esc(copy.tasks61)}</tspan></text>` +
    `<text x="36" y="359.5" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="13.5" font-weight="600">Mochy</text>` +
    `<rect x="132" y="344" width="91.48" height="22" rx="4" fill="${t.accent}"/>` +
    `<text x="233.48" y="359.5" text-anchor="start" fill="${t.accentText}" font-family="${FONT}" font-size="13.5" font-weight="600" ${TABULAR}>${b.tb.mochyPct}%<tspan dx="6" fill="${t.ink3}" font-size="12.5" font-weight="400">${b.tb.mochy}/${b.tb.total}</tspan></text>` +
    `<text x="36" y="391.5" text-anchor="start" fill="${t.ink2}" font-family="${FONT}" font-size="13" font-weight="400">Claude Code</text>` +
    `<rect x="132" y="376" width="91.48" height="22" rx="4" fill="${t.barMuted}" fill-opacity="${t.barMutedOp}"/>` +
    `<text x="233.48" y="391.5" text-anchor="start" fill="${t.ink2}" font-family="${FONT}" font-size="13" font-weight="500" ${TABULAR}>${b.tb.claudePct}%<tspan dx="6" fill="${t.ink3}" font-size="12.5" font-weight="400">${b.tb.claude}/${b.tb.total}</tspan></text>` +
    `<text x="500" y="112" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="15" font-weight="600">${esc(copy.matrixTitle)}</text>` +
    legendSvg +
    `<text x="500" y="146" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="13.5" font-weight="600">Mochy</text>` +
    `<text x="696" y="146" text-anchor="end" fill="${t.accentText}" font-family="${FONT}" font-size="13" font-weight="600" ${TABULAR}>${b.mochyPass}/${b.total}</text>` +
    `<text x="728" y="146" text-anchor="start" fill="${t.ink2}" font-family="${FONT}" font-size="13" font-weight="500">Claude Code</text>` +
    `<text x="924" y="146" text-anchor="end" fill="${t.ink2}" font-family="${FONT}" font-size="13" font-weight="500" ${TABULAR}>${b.claudePass}/${b.total}</text>` +
    renderMatrix(MOCHY_MATRIX, 500, t) +
    renderMatrix(CLAUDE_MATRIX, 728, t) +
    `<text x="500" y="392" text-anchor="start" fill="${t.ink3}" font-family="${FONT}" font-size="12.5" font-weight="400" ${TABULAR}>${copy.summary(t)}</text>` +
    `<text x="36" y="434" text-anchor="start" fill="${t.ink3}" font-family="${FONT}" font-size="12" font-weight="400" ${TABULAR}>${esc(copy.footer)}</text>` +
    cardBorder(t, id, 960, 458) +
    `</svg>`
  )
}

// --- 2. Cloud Resilience ---
function renderCloudResilience(theme, locale) {
  const t = THEMES[theme]
  const id = `readme-cloud-resilience-${theme}`
  const isZh = locale === 'zh-CN'
  const copy = isZh
    ? {
        title: '云原生运行时韧性',
        subtitle: '多实例无状态扩展 · 冷启动、热更续传与并发同步实测',
        labels: [
          { title: '冷启动就绪', desc: '已有库瞬时拉起' },
          { title: '热重启缓存保全', desc: '重启后继续命中上下文' },
          { title: '中流热更续传', desc: '流式回复不断线、零丢字' },
          { title: '跨实例状态同步', desc: '64 并发双实例 p95' },
        ],
        footer: 'Apple M4 单机与双实例 PostgreSQL 实测',
      }
    : {
        title: 'Cloud-Native Runtime Resilience',
        subtitle: 'Stateless multi-instance scaling · cold start, live-reload resume, and concurrent sync',
        labels: [
          { title: 'Cold Start Ready', desc: 'Instant boot on existing DB' },
          { title: 'Cache Kept on Restart', desc: 'Prompt cache hits after restart' },
          { title: 'Mid-Stream Resume', desc: 'Zero dropped tokens on reload' },
          { title: 'Cross-Instance Sync', desc: 'p95 at 64 concurrent, 2 nodes' },
        ],
        footer: 'Measured on Apple M4 (single node & 2-instance PostgreSQL)',
      }

  const cardsSvg = CLOUD_RESILIENCE_METRICS.map((m, i) => {
    const label = copy.labels[i]
    return (
      `<text x="${m.x}" y="176" text-anchor="start" fill="${m.accent ? t.accentText : t.ink}" font-family="${FONT}" font-size="40" font-weight="600" letter-spacing="-0.03em" ${TABULAR}>${esc(m.val)}<tspan dx="${m.dx}" font-size="18" font-weight="500" letter-spacing="0" fill="${t.ink2}">${esc(m.unit)}</tspan></text>` +
      `<text x="${m.x}" y="208" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="15" font-weight="500">${esc(label.title)}</text>` +
      `<text x="${m.x}" y="230" text-anchor="start" fill="${t.ink3}" font-family="${FONT}" font-size="13" font-weight="400" ${TABULAR}>${esc(label.desc)}</text>`
    )
  }).join('')

  return (
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 960 312" width="960" height="312" role="img" aria-label="${esc(`${copy.title} — ${copy.subtitle}`)}">` +
    `<title>${esc(copy.title)}</title><desc>${esc(copy.subtitle)}</desc>` +
    (t.cardRim ? `<defs>${cardRimDef(id)}</defs>` : '') +
    `<rect x="0" y="0" width="960" height="312" rx="20" fill="${t.bg}"/>` +
    `<text x="36" y="54" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="22" font-weight="600" letter-spacing="-0.02em">${esc(copy.title)}</text>` +
    `<text x="36" y="78" text-anchor="start" fill="${t.ink2}" font-family="${FONT}" font-size="14" font-weight="400" ${TABULAR}>${esc(copy.subtitle)}</text>` +
    `<line x1="36" y1="98" x2="924" y2="98" stroke="${t.line}" stroke-opacity="${t.lineOp}" stroke-width="1"/>` +
    `<line x1="249" y1="130" x2="249" y2="236" stroke="${t.line}" stroke-opacity="${t.lineOp}" stroke-width="1"/>` +
    `<line x1="480" y1="130" x2="480" y2="236" stroke="${t.line}" stroke-opacity="${t.lineOp}" stroke-width="1"/>` +
    `<line x1="711" y1="130" x2="711" y2="236" stroke="${t.line}" stroke-opacity="${t.lineOp}" stroke-width="1"/>` +
    cardsSvg +
    `<line x1="36" y1="262" x2="924" y2="262" stroke="${t.line}" stroke-opacity="${t.lineOp}" stroke-width="1"/>` +
    `<text x="36" y="286" text-anchor="start" fill="${t.ink3}" font-family="${FONT}" font-size="12" font-weight="400" ${TABULAR}>${esc(copy.footer)}</text>` +
    cardBorder(t, id, 960, 312) +
    `</svg>`
  )
}

// --- 3. Context & Fork ---
function renderContextAndFork(theme, locale) {
  const t = THEMES[theme]
  const id = `readme-context-and-fork-${theme}`
  const isZh = locale === 'zh-CN'
  const copy = isZh
    ? {
        title: '首轮上下文与会话分叉开销',
        leftTitle: '首轮上下文开销',
        key1X: 307,
        key1Label: '提示词注入',
        key2X: 397,
        key2Label: '工具定义',
        badgeX: 179.69,
        badgeW: 51,
        badgeLabel: '省 9×',
        mochyCoding: 'Mochy 编码配置',
        mochyChat: 'Mochy 纯聊天',
        savedPct: '省 32.5%',
        zeroUnit: 'token',
        rightTitle: '50 次会话分叉增量',
        diskLabel: '更省磁盘空间',
        tradFork: '传统整份复制',
        mochyFork: 'Mochy 树状共享',
        footer: '80 轮长对话分叉实测 · 越低越好',
      }
    : {
        title: 'First-Turn Context & Conversation Fork Overhead',
        leftTitle: 'First-Turn Context',
        key1X: 288,
        key1Label: 'Prompt',
        key2X: 362,
        key2Label: 'Tool schemas',
        badgeX: 176.69,
        badgeW: 57,
        badgeLabel: '9× less',
        mochyCoding: 'Mochy Coding',
        mochyChat: 'Mochy Chat',
        savedPct: '-32.5%',
        zeroUnit: 'tokens',
        rightTitle: '50 Conversation Forks',
        diskLabel: 'Less disk used',
        tradFork: 'Full-copy forks',
        mochyFork: 'Mochy tree',
        footer: '80-turn conversation fork benchmark · lower is better',
      }

  const defs =
    `<pattern id="${id}-ctx-hatch" width="7" height="7" patternUnits="userSpaceOnUse" patternTransform="rotate(45)"><line x1="0" y1="0" x2="0" y2="7" stroke="${t.hatchStroke}" stroke-width="1.25" stroke-opacity="0.44"/></pattern>` +
    `<clipPath id="${id}-key-s1-clip"><rect x="${copy.key1X}" y="101" width="9.5" height="9.5" rx="2"/></clipPath>` +
    `<clipPath id="${id}-s1clip-0"><path d="M 162 158 L 241.56 158 Q 243.06 158 243.06 159.5 L 243.06 178.5 Q 243.06 180 241.56 180 L 162 180 Q 158 180 158 176 L 158 162 Q 158 158 162 158 Z"/></clipPath>` +
    `<clipPath id="${id}-s1clip-1"><path d="M 162 202 L 279.07 202 Q 280.57 202 280.57 203.5 L 280.57 222.5 Q 280.57 224 279.07 224 L 162 224 Q 158 224 158 220 L 158 206 Q 158 202 162 202 Z"/></clipPath>` +
    `<clipPath id="${id}-vcol-clip"><path d="M 741 158 L 787 158 Q 792 158 792 163 L 792 327 L 736 327 L 736 163 Q 736 158 741 158 Z"/></clipPath>` +
    (t.cardRim ? cardRimDef(id) : '')

  return (
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 960 420" width="960" height="420" role="img" aria-label="${esc(copy.title)}">` +
    `<title>${esc(copy.title)}</title><defs>${defs}</defs>` +
    `<rect x="0" y="0" width="960" height="420" rx="20" fill="${t.bg}"/>` +
    `<text x="36" y="58" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="26" font-weight="600" letter-spacing="-0.025em">${esc(copy.title)}</text>` +
    `<line x1="496" y1="100" x2="496" y2="355" stroke="${t.line}" stroke-opacity="${t.lineOp}" stroke-width="1"/>` +
    `<text x="36" y="112" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="15" font-weight="600">${esc(copy.leftTitle)}</text>` +
    `<rect x="${copy.key1X}" y="101" width="9.5" height="9.5" rx="2" fill="${t.s1Fill}" fill-opacity="${t.s1FillOp}"/>` +
    `<g clip-path="url(#${id}-key-s1-clip)"><rect x="${copy.key1X}" y="101" width="9.5" height="9.5" fill="${t.hatchWash}" fill-opacity="${t.hatchWashOp}"/><rect x="${copy.key1X}" y="101" width="9.5" height="9.5" fill="url(#${id}-ctx-hatch)"/></g>` +
    `<rect x="${copy.key1X}" y="101" width="9.5" height="9.5" rx="2" fill="none" stroke="${t.s1Fill}" stroke-opacity="${t.s1StrokeOp}" stroke-width="0.8"/>` +
    `<text x="${copy.key1X + 14}" y="110.5" text-anchor="start" fill="${t.ink2}" font-family="${FONT}" font-size="12" font-weight="500">${esc(copy.key1Label)}</text>` +
    `<rect x="${copy.key2X}" y="101" width="9.5" height="9.5" rx="2" fill="${t.s2Fill}" fill-opacity="${t.s2KeyOp}" stroke="${t.s2Stroke}" stroke-opacity="0.45" stroke-width="1"/>` +
    `<text x="${copy.key2X + 13.5}" y="110.5" text-anchor="start" fill="${t.ink3}" font-family="${FONT}" font-size="12" font-weight="400">${esc(copy.key2Label)}</text>` +
    `<line x1="243.06" y1="133" x2="243.06" y2="155" stroke="${t.ink3}" stroke-opacity="0.72" stroke-width="1.1" stroke-dasharray="3 2.5"/>` +
    `<line x1="172.31" y1="141" x2="238.06" y2="141" stroke="${t.ink2}" stroke-opacity="0.78" stroke-width="1.2"/>` +
    `<polygon points="167.31,141 173.81,137.8 173.81,144.2" fill="${t.ink2}" fill-opacity="0.82"/>` +
    `<polygon points="243.06,141 236.56,137.8 236.56,144.2" fill="${t.ink2}" fill-opacity="0.82"/>` +
    `<rect x="${copy.badgeX}" y="132" width="${copy.badgeW}" height="18" fill="${t.bg}"/>` +
    `<text x="205.19" y="145.5" text-anchor="middle" fill="${t.ink}" font-family="${FONT}" font-size="12.5" font-weight="600" ${TABULAR}>${esc(copy.badgeLabel)}</text>` +
    `<line x1="158" y1="327" x2="397.35" y2="327" stroke="${t.line}" stroke-opacity="${t.axisOp}" stroke-width="1"/>` +
    `<line x1="158" y1="327" x2="158" y2="332" stroke="${t.line}" stroke-opacity="${t.axisOp}" stroke-width="1.25" stroke-linecap="round"/>` +
    `<text x="158" y="351" text-anchor="middle" fill="${t.ink3}" font-family="${FONT}" font-size="12" font-weight="400" ${TABULAR}>0</text>` +
    `<line x1="277.67" y1="327" x2="277.67" y2="332" stroke="${t.line}" stroke-opacity="${t.axisOp}" stroke-width="1.25" stroke-linecap="round"/>` +
    `<text x="277.67" y="351" text-anchor="middle" fill="${t.ink3}" font-family="${FONT}" font-size="12" font-weight="400" ${TABULAR}>5k</text>` +
    `<line x1="397.35" y1="327" x2="397.35" y2="332" stroke="${t.line}" stroke-opacity="${t.axisOp}" stroke-width="1.25" stroke-linecap="round"/>` +
    `<text x="397.35" y="351" text-anchor="middle" fill="${t.ink3}" font-family="${FONT}" font-size="12" font-weight="400" ${TABULAR}>10k</text>` +
    `<text x="36" y="173.5" text-anchor="start" fill="${t.ink2}" font-family="${FONT}" font-size="13" font-weight="400">Claude Code</text>` +
    `<path d="M 162 158 L 241.56 158 Q 243.06 158 243.06 159.5 L 243.06 178.5 Q 243.06 180 241.56 180 L 162 180 Q 158 180 158 176 L 158 162 Q 158 158 162 158 Z" fill="${t.s1Fill}" fill-opacity="${t.s1FillOp}"/>` +
    `<g clip-path="url(#${id}-s1clip-0)"><rect x="158" y="158" width="85.06" height="22" fill="${t.hatchWash}" fill-opacity="${t.hatchWashOp}"/><rect x="158" y="158" width="85.06" height="22" fill="url(#${id}-ctx-hatch)"/></g>` +
    `<path d="M 246.56 158 L 400 158 Q 404 158 404 162 L 404 176 Q 404 180 400 180 L 246.56 180 Q 245.06 180 245.06 178.5 L 245.06 159.5 Q 245.06 158 246.56 158 Z" fill="${t.s2Fill}" fill-opacity="${t.s2FillOp}" stroke="${t.s2Stroke}" stroke-opacity="${t.s2StrokeOp}" stroke-width="1"/>` +
    `<text x="414" y="173.5" text-anchor="start" fill="${t.ink2}" font-family="${FONT}" font-size="13" font-weight="500" ${TABULAR}>10,278</text>` +
    `<text x="36" y="217.5" text-anchor="start" fill="${t.ink2}" font-family="${FONT}" font-size="13" font-weight="400">Codex CLI</text>` +
    `<path d="M 162 202 L 279.07 202 Q 280.57 202 280.57 203.5 L 280.57 222.5 Q 280.57 224 279.07 224 L 162 224 Q 158 224 158 220 L 158 206 Q 158 202 162 202 Z" fill="${t.s1Fill}" fill-opacity="${t.s1FillOp}"/>` +
    `<g clip-path="url(#${id}-s1clip-1)"><rect x="158" y="202" width="122.57" height="22" fill="${t.hatchWash}" fill-opacity="${t.hatchWashOp}"/><rect x="158" y="202" width="122.57" height="22" fill="url(#${id}-ctx-hatch)"/></g>` +
    `<path d="M 284.07 202 L 391.72 202 Q 395.72 202 395.72 206 L 395.72 220 Q 395.72 224 391.72 224 L 284.07 224 Q 282.57 224 282.57 222.5 L 282.57 203.5 Q 282.57 202 284.07 202 Z" fill="${t.s2Fill}" fill-opacity="${t.s2FillOp}" stroke="${t.s2Stroke}" stroke-opacity="${t.s2StrokeOp}" stroke-width="1"/>` +
    `<text x="405.72" y="217.5" text-anchor="start" fill="${t.ink2}" font-family="${FONT}" font-size="13" font-weight="500" ${TABULAR}>9,932</text>` +
    `<text x="36" y="261.5" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="13.5" font-weight="600">${esc(copy.mochyCoding)}</text>` +
    `<path d="M 162 246 L 165.81 246 Q 167.31 246 167.31 247.5 L 167.31 266.5 Q 167.31 268 165.81 268 L 162 268 Q 158 268 158 264 L 158 250 Q 158 246 162 246 Z" fill="${t.accent}"/>` +
    `<path d="M 170.81 246 L 320.13 246 Q 324.13 246 324.13 250 L 324.13 264 Q 324.13 268 320.13 268 L 170.81 268 Q 169.31 268 169.31 266.5 L 169.31 247.5 Q 169.31 246 170.81 246 Z" fill="${t.accent}" fill-opacity="${t.mochyToolOp}" stroke="${t.accent}" stroke-opacity="${t.mochyToolStrokeOp}" stroke-width="1"/>` +
    `<text x="334.13" y="261.5" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="13.5" font-weight="600" ${TABULAR}>6,941</text>` +
    `<line x1="386.54" y1="251.5" x2="386.54" y2="261.2" stroke="${t.accentText}" stroke-width="1.65" stroke-linecap="round"/>` +
    `<path d="M 382.94 257.8 L 386.54 261.6 L 390.14 257.8" fill="none" stroke="${t.accentText}" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round"/>` +
    `<text x="395.04" y="261.5" text-anchor="start" fill="${t.accentText}" font-family="${FONT}" font-size="13.5" font-weight="600" ${TABULAR}>${esc(copy.savedPct)}</text>` +
    `<text x="36" y="305.5" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="13.5" font-weight="600">${esc(copy.mochyChat)}</text>` +
    `<rect x="158" y="290" width="4" height="22" rx="2" fill="${t.accent}"/>` +
    `<text x="171" y="306" text-anchor="start" fill="${t.accentText}" font-family="${FONT}" font-size="17" font-weight="600" ${TABULAR}>0<tspan dx="3.5" font-size="13" font-weight="600" fill="${t.accentText}">${esc(copy.zeroUnit)}</tspan></text>` +
    `<line x1="167.31" y1="133" x2="167.31" y2="243" stroke="${t.accent}" stroke-width="1.35" stroke-dasharray="5 3.5"/>` +
    `<text x="532" y="112" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="15" font-weight="600">${esc(copy.rightTitle)}</text>` +
    `<text x="532" y="224" text-anchor="start" fill="${t.accentText}" font-family="${FONT}" font-size="48" font-weight="600" letter-spacing="-0.03em" ${TABULAR}>46.6<tspan dx="2" font-size="23" font-weight="500" letter-spacing="0" fill="${t.ink2}">×</tspan></text>` +
    `<text x="532" y="254" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="15" font-weight="600">${esc(copy.diskLabel)}</text>` +
    `<path d="M 741 158 L 787 158 Q 792 158 792 163 L 792 327 L 736 327 L 736 163 Q 736 158 741 158 Z" fill="${t.barMuted}" fill-opacity="${t.barMutedOp}"/>` +
    `<g clip-path="url(#${id}-vcol-clip)"><rect x="736" y="158" width="56" height="164.5" fill="${t.hatchWash}" fill-opacity="${t.hatchWashOp}"/><rect x="736" y="158" width="56" height="164.5" fill="url(#${id}-ctx-hatch)"/></g>` +
    `<line x1="736" y1="322.5" x2="850" y2="322.5" stroke="${t.accent}" stroke-width="1.35" stroke-dasharray="5 3.5"/>` +
    `<path d="M 852 322.5 L 904 322.5 Q 906 322.5 906 324.5 L 906 327 L 850 327 L 850 324.5 Q 850 322.5 852 322.5 Z" fill="${t.accent}"/>` +
    `<line x1="728" y1="327" x2="914" y2="327" stroke="${t.line}" stroke-opacity="${t.axisOp}" stroke-width="1"/>` +
    `<text x="764" y="145" text-anchor="middle" fill="${t.ink2}" font-family="${FONT}" font-size="13.5" font-weight="500" ${TABULAR}>+26.6 MB</text>` +
    `<text x="878" y="309.5" text-anchor="middle" fill="${t.accentText}" font-family="${FONT}" font-size="14" font-weight="600" ${TABULAR}>+584 KB</text>` +
    `<text x="764" y="351" text-anchor="middle" fill="${t.ink2}" font-family="${FONT}" font-size="13" font-weight="400">${esc(copy.tradFork)}</text>` +
    `<text x="878" y="351" text-anchor="middle" fill="${t.ink}" font-family="${FONT}" font-size="13.5" font-weight="600">${esc(copy.mochyFork)}</text>` +
    `<text x="36" y="392" text-anchor="start" fill="${t.ink3}" font-family="${FONT}" font-size="12" font-weight="400" ${TABULAR}>${esc(copy.footer)}</text>` +
    cardBorder(t, id, 960, 420) +
    `</svg>`
  )
}

// --- 4. Memory Scaling ---
function renderMemoryScaling(theme, locale) {
  const t = THEMES[theme]
  const id = `readme-memory-scaling-${theme}`
  const isZh = locale === 'zh-CN'
  const copy = isZh
    ? {
        title: '内存占用与多会话并发扩展',
        leftTitle: '基准占用',
        badgeX: 212.96,
        badgeW: 97,
        badgeLabel: '省 3× · -67%',
        sessions50Unit: '会话',
        sessions1Unit: '会话',
        saved50: '开满 50 会话仍省 36%',
        rightTitle: '并发扩展 20 会话',
        ticks: ['1 会话', '5 会话', '10 会话', '20 会话'],
        lessMem: '更省内存',
        vsClaude: '较 Claude Code',
        footer: 'Apple M4 同机实测 · 越低越好',
      }
    : {
        title: 'Memory Footprint & Multi-Session Scaling',
        leftTitle: 'Baseline RSS',
        badgeX: 207.96,
        badgeW: 107,
        badgeLabel: '3× less · -67%',
        sessions50Unit: ' sessions',
        sessions1Unit: ' session',
        saved50: '36% less even at 50 sessions',
        rightTitle: 'Scaling to 20 Sessions',
        ticks: ['1', '5', '10', '20 sessions'],
        lessMem: 'less memory',
        vsClaude: 'vs Claude Code',
        footer: 'Measured on Apple M4 · lower is better',
      }

  const defs =
    `<pattern id="${id}-single-hatch" width="7" height="7" patternUnits="userSpaceOnUse" patternTransform="rotate(45)"><line x1="0" y1="0" x2="0" y2="7" stroke="${t.hatchStroke}" stroke-width="1.25" stroke-opacity="0.44"/></pattern>` +
    `<clipPath id="${id}-sclip-0"><rect x="130" y="160" width="198" height="22" rx="4"/></clipPath>` +
    `<linearGradient id="${id}-split-area-0" x1="0" y1="0" x2="0" y2="1"><stop offset="0%" stop-color="${t.accent}" stop-opacity="${t.areaTopOp}"/><stop offset="70%" stop-color="${t.accent}" stop-opacity="0.05"/><stop offset="100%" stop-color="${t.accent}" stop-opacity="0"/></linearGradient>` +
    `<clipPath id="${id}-beacon-clip"><rect x="458" y="128" width="334" height="238"/></clipPath>` +
    (t.cardRim ? cardRimDef(id) : '')

  const sessionDx = isZh ? 2 : 0
  return (
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 960 456" width="960" height="456" role="img" aria-label="${esc(copy.title)}">` +
    `<title>${esc(copy.title)}</title><defs>${defs}</defs>` +
    `<rect x="0" y="0" width="960" height="456" rx="20" fill="${t.bg}"/>` +
    `<text x="36" y="58" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="26" font-weight="600" letter-spacing="-0.025em">${esc(copy.title)}</text>` +
    `<text x="36" y="114" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="15" font-weight="600">${esc(copy.leftTitle)}</text>` +
    `<line x1="422" y1="104" x2="422" y2="392" stroke="${t.line}" stroke-opacity="${t.lineOp}" stroke-width="1"/>` +
    `<line x1="328" y1="134" x2="328" y2="157" stroke="${t.ink3}" stroke-opacity="0.72" stroke-width="1.1" stroke-dasharray="3 2.5"/>` +
    `<line x1="199.91" y1="142" x2="323" y2="142" stroke="${t.ink2}" stroke-opacity="0.78" stroke-width="1.2"/>` +
    `<polygon points="194.91,142 201.41,138.8 201.41,145.2" fill="${t.ink2}" fill-opacity="0.82"/>` +
    `<polygon points="328,142 321.5,138.8 321.5,145.2" fill="${t.ink2}" fill-opacity="0.82"/>` +
    `<rect x="${copy.badgeX}" y="133" width="${copy.badgeW}" height="18" fill="${t.bg}"/>` +
    `<text x="261.46" y="146.5" text-anchor="middle" fill="${t.ink}" font-family="${FONT}" font-size="12.5" font-weight="600" ${TABULAR}>${esc(copy.badgeLabel)}</text>` +
    `<text x="36" y="175.5" text-anchor="start" fill="${t.ink2}" font-family="${FONT}" font-size="13" font-weight="400">Claude Code</text>` +
    `<rect x="130" y="160" width="198" height="22" rx="4" fill="${t.barMuted}" fill-opacity="${t.barMutedOp}"/>` +
    `<g clip-path="url(#${id}-sclip-0)"><rect x="194.91" y="160" width="133.09" height="22" fill="${t.hatchWash}" fill-opacity="${t.hatchWashOp}"/><rect x="194.91" y="160" width="133.09" height="22" fill="url(#${id}-single-hatch)"/></g>` +
    `<text x="338" y="175.5" text-anchor="start" fill="${t.ink2}" font-family="${FONT}" font-size="13" font-weight="500" ${TABULAR}>188 MB</text>` +
    `<text x="36" y="215.5" text-anchor="start" fill="${t.ink2}" font-family="${FONT}" font-size="13" font-weight="400">Codex CLI</text>` +
    `<rect x="130" y="200" width="123.18" height="22" rx="4" fill="${t.barMuted}" fill-opacity="${t.barMutedOp}"/>` +
    `<text x="263.18" y="215.5" text-anchor="start" fill="${t.ink2}" font-family="${FONT}" font-size="13" font-weight="500" ${TABULAR}>117 MB</text>` +
    `<text x="36" y="255.5" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="13.5" font-weight="600">Mochy</text>` +
    `<rect x="130" y="240" width="64.91" height="22" rx="4" fill="${t.accent}"/>` +
    `<text x="204.91" y="255.5" text-anchor="start" fill="${t.accentText}" font-family="${FONT}" font-size="13" font-weight="600" ${TABULAR}>62 MB</text>` +
    `<line x1="194.91" y1="134" x2="194.91" y2="251" stroke="${t.accent}" stroke-width="1.35" stroke-dasharray="5 3.5"/>` +
    `<circle cx="194.91" cy="251" r="4" fill="${t.bg}" stroke="${t.accent}" stroke-width="2"/>` +
    `<line x1="36" y1="286" x2="386" y2="286" stroke="${t.line}" stroke-opacity="${t.lineOp}" stroke-width="1"/>` +
    `<text x="36" y="322" text-anchor="start" fill="${t.ink2}" font-family="${FONT}" font-size="12.5" font-weight="500" ${TABULAR}>Mochy<tspan fill="${t.ink3}" font-weight="400"> · </tspan><tspan fill="${t.accentText}" font-size="15" font-weight="600">50</tspan><tspan dx="${sessionDx}" fill="${t.ink2}" font-size="12.5" font-weight="500">${esc(copy.sessions50Unit)}</tspan></text>` +
    `<text x="36" y="360" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="34" font-weight="600" letter-spacing="-0.025em" ${TABULAR}>121<tspan dx="4" font-size="15" font-weight="500" letter-spacing="0" fill="${t.ink2}">MB</tspan></text>` +
    `<text x="169" y="356" text-anchor="middle" fill="${t.ink3}" font-family="${FONT}" font-size="14" font-weight="400">vs</text>` +
    `<text x="212" y="322" text-anchor="start" fill="${t.ink3}" font-family="${FONT}" font-size="12.5" font-weight="400" ${TABULAR}>Claude Code<tspan fill="${t.ink3}" font-weight="400"> · </tspan><tspan fill="${t.ink}" font-size="15" font-weight="600">1</tspan><tspan dx="${sessionDx}" fill="${t.ink3}" font-size="12.5" font-weight="400">${esc(copy.sessions1Unit)}</tspan></text>` +
    `<text x="212" y="360" text-anchor="start" fill="${t.ink3}" font-family="${FONT}" font-size="34" font-weight="600" letter-spacing="-0.025em" ${TABULAR}>188<tspan dx="4" font-size="15" font-weight="500" letter-spacing="0" fill="${t.ink3}">MB</tspan></text>` +
    `<line x1="41" y1="379" x2="41" y2="389.5" stroke="${t.accentText}" stroke-width="1.65" stroke-linecap="round"/>` +
    `<path d="M 37.2 386 L 41 390 L 44.8 386" fill="none" stroke="${t.accentText}" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round"/>` +
    `<text x="52" y="390" text-anchor="start" fill="${t.accentText}" font-family="${FONT}" font-size="13" font-weight="600" ${TABULAR}>${esc(copy.saved50)}</text>` +
    `<text x="458" y="114" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="15" font-weight="600">${esc(copy.rightTitle)}</text>` +
    `<line x1="474" y1="366" x2="768" y2="366" stroke="${t.line}" stroke-opacity="${t.axisOp}" stroke-width="1"/>` +
    `<line x1="474" y1="366" x2="474" y2="371" stroke="${t.line}" stroke-opacity="${t.axisOp}" stroke-width="1.25" stroke-linecap="round"/>` +
    `<text x="474" y="390" text-anchor="middle" fill="${t.ink3}" font-family="${FONT}" font-size="12" font-weight="400" ${TABULAR}>${esc(copy.ticks[0])}</text>` +
    `<line x1="535.89" y1="366" x2="535.89" y2="371" stroke="${t.line}" stroke-opacity="${t.axisOp}" stroke-width="1.25" stroke-linecap="round"/>` +
    `<text x="535.89" y="390" text-anchor="middle" fill="${t.ink3}" font-family="${FONT}" font-size="12" font-weight="400" ${TABULAR}>${esc(copy.ticks[1])}</text>` +
    `<line x1="613.26" y1="366" x2="613.26" y2="371" stroke="${t.line}" stroke-opacity="${t.axisOp}" stroke-width="1.25" stroke-linecap="round"/>` +
    `<text x="613.26" y="390" text-anchor="middle" fill="${t.ink3}" font-family="${FONT}" font-size="12" font-weight="400" ${TABULAR}>${esc(copy.ticks[2])}</text>` +
    `<line x1="768" y1="366" x2="768" y2="371" stroke="${t.accent}" stroke-width="1.4" stroke-linecap="round"/>` +
    `<text x="768" y="390" text-anchor="middle" fill="${t.ink}" font-family="${FONT}" font-size="12" font-weight="600" ${TABULAR}>${esc(copy.ticks[3])}</text>` +
    `<path d="M 474 353.69 C 494.63 337.54, 515.26 321.17, 535.89 305.23 C 561.68 285.3, 587.47 264.79, 613.26 246.27 C 664.84 209.24, 716.42 177.18, 768 142.63" fill="none" stroke="${t.claudeLine}" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round"/>` +
    `<path d="M 474 358.34 C 494.63 347.21, 515.26 335.14, 535.89 324.96 C 561.68 312.23, 587.47 301.79, 613.26 289.96 C 664.84 266.3, 716.42 241.79, 768 217.71" fill="none" stroke="${t.codexLine}" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" stroke-dasharray="6 4"/>` +
    `<path d="M 474 361.96 C 494.63 361.74, 515.26 361.45, 535.89 361.3 C 561.68 361.11, 587.47 361, 613.26 360.87 C 664.84 360.61, 716.42 360.39, 768 360.15 L 768 366 L 474 366 Z" fill="url(#${id}-split-area-0)"/>` +
    `<path d="M 474 361.96 C 494.63 361.74, 515.26 361.45, 535.89 361.3 C 561.68 361.11, 587.47 361, 613.26 360.87 C 664.84 360.61, 716.42 360.39, 768 360.15" fill="none" stroke="${t.accent}" stroke-opacity="${t.haloOp}" stroke-width="8" stroke-linecap="round" stroke-linejoin="round"/>` +
    `<path d="M 474 361.96 C 494.63 361.74, 515.26 361.45, 535.89 361.3 C 561.68 361.11, 587.47 361, 613.26 360.87 C 664.84 360.61, 716.42 360.39, 768 360.15" fill="none" stroke="${t.accent}" stroke-width="3" stroke-linecap="round" stroke-linejoin="round"/>` +
    `<circle cx="535.89" cy="305.23" r="2.8" fill="${t.bg}" stroke="${t.claudeLine}" stroke-width="1.5"/>` +
    `<circle cx="613.26" cy="246.27" r="2.8" fill="${t.bg}" stroke="${t.claudeLine}" stroke-width="1.5"/>` +
    `<circle cx="768" cy="142.63" r="3.6" fill="${t.bg}" stroke="${t.claudeLine}" stroke-width="1.8"/>` +
    `<circle cx="535.89" cy="324.96" r="2.8" fill="${t.bg}" stroke="${t.codexLine}" stroke-width="1.5"/>` +
    `<circle cx="613.26" cy="289.96" r="2.8" fill="${t.bg}" stroke="${t.codexLine}" stroke-width="1.5"/>` +
    `<circle cx="768" cy="217.71" r="3.6" fill="${t.bg}" stroke="${t.codexLine}" stroke-width="1.8"/>` +
    `<circle cx="535.89" cy="361.3" r="3.2" fill="${t.bg}" stroke="${t.accent}" stroke-width="1.8"/>` +
    `<circle cx="613.26" cy="360.87" r="3.2" fill="${t.bg}" stroke="${t.accent}" stroke-width="1.8"/>` +
    `<g clip-path="url(#${id}-beacon-clip)"><circle cx="768" cy="360.15" r="8" fill="${t.accent}" fill-opacity="0.16"/></g>` +
    `<circle cx="768" cy="360.15" r="3.8" fill="${t.bg}" stroke="${t.accent}" stroke-width="2.2"/>` +
    `<text x="782" y="364.65" text-anchor="start" fill="${t.ink}" font-family="${FONT}" font-size="13.5" font-weight="600" ${TABULAR}>Mochy<tspan fill="${t.ink3}" font-weight="400"> · </tspan><tspan fill="${t.accentText}" font-weight="600">89 MB</tspan></text>` +
    `<text x="782" y="152.5" text-anchor="start" fill="${t.ink2}" font-family="${FONT}" font-size="13" font-weight="500" ${TABULAR}>Claude Code<tspan fill="${t.ink3}" font-weight="400"> · </tspan><tspan fill="${t.ink2}" font-weight="500">3.4 GB</tspan></text>` +
    `<text x="782" y="222.21" text-anchor="start" fill="${t.ink2}" font-family="${FONT}" font-size="13" font-weight="500" ${TABULAR}>Codex CLI<tspan fill="${t.ink3}" font-weight="400"> · </tspan><tspan fill="${t.ink2}" font-weight="500">2.3 GB</tspan></text>` +
    `<text x="458" y="172" text-anchor="start" fill="${t.accentText}" font-family="${FONT}" font-size="48" font-weight="600" letter-spacing="-0.03em" ${TABULAR}>38<tspan dx="2" font-size="23" font-weight="500" letter-spacing="0" fill="${t.ink2}">×</tspan><tspan dx="10" font-size="15" font-weight="500" letter-spacing="0" fill="${t.ink}">${esc(copy.lessMem)}</tspan></text>` +
    `<text x="458" y="198" text-anchor="start" fill="${t.ink3}" font-family="${FONT}" font-size="13" font-weight="400" ${TABULAR}>${esc(copy.vsClaude)}</text>` +
    `<text x="36" y="432" text-anchor="start" fill="${t.ink3}" font-family="${FONT}" font-size="12" font-weight="400" ${TABULAR}>${esc(copy.footer)}</text>` +
    cardBorder(t, id, 960, 456) +
    `</svg>`
  )
}

const CHARTS = [
  ['readme-benchmark', renderBenchmark],
  ['readme-cloud-resilience', renderCloudResilience],
  ['readme-context-and-fork', renderContextAndFork],
  ['readme-memory-scaling', renderMemoryScaling],
]

let count = 0
for (const [base, render] of CHARTS) {
  for (const theme of ['light', 'dark']) {
    for (const locale of ['en', 'zh-CN']) {
      const suffix = locale === 'zh-CN' ? '.zh-CN.svg' : '.svg'
      const outPath = resolve(ASSETS, `${base}-${theme}${suffix}`)
      writeFileSync(outPath, `${render(theme, locale)}\n`, 'utf8')
      count++
    }
  }
}
console.log(`Generated ${count} SVG charts in docs/assets/`)
