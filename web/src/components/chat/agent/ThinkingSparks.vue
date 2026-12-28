<script setup lang="ts">
// The thinking fill's spark trail, drawn on one canvas: one layer for every spark, where a
// layer each under the fill's rounded clip cost a mask apiece and dropped frames. It follows the
// thumb's place as the track animates it (--thinking-at), so the trail moves with the thumb
// frame by frame and settles where the thumb settles.
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { newSparks, shine, sparksAt, step } from './sparkField'

const props = defineProps<{
  /** Where the thumb comes to rest, 0 at the left end to 1 at the right. */
  at: number
  /** Whether sparks fly at all; when not, those in flight finish and rest. */
  active: boolean
}>()

const canvas = ref<HTMLCanvasElement>()
const sparks = newSparks()
const reduceMotion = window.matchMedia('(prefers-reduced-motion: reduce)')
let context: CanvasRenderingContext2D | null = null
let sprite: HTMLCanvasElement | undefined
let width = 0
let height = 0
let frame = 0
let last = 0
let sizes: ResizeObserver | undefined

// The thumb's place this frame, as the track animates it; where it rests without that.
function placeNow() {
  const live = parseFloat(
    canvas.value ? getComputedStyle(canvas.value).getPropertyValue('--thinking-at') : ''
  )
  return Number.isFinite(live) ? live : props.at
}

// A soft white point: a bright core in a faint halo, drawn once and stamped per spark.
function makeSprite() {
  const s = document.createElement('canvas')
  s.width = s.height = 32
  const g = s.getContext('2d')
  if (!g) return undefined
  const glow = g.createRadialGradient(16, 16, 0, 16, 16, 16)
  glow.addColorStop(0, 'rgb(255 255 255 / 1)')
  glow.addColorStop(0.3, 'rgb(255 255 255 / 0.9)')
  glow.addColorStop(0.45, 'rgb(255 255 255 / 0.25)')
  glow.addColorStop(1, 'rgb(255 255 255 / 0)')
  g.fillStyle = glow
  g.fillRect(0, 0, 32, 32)
  return s
}

function draw() {
  if (!context || !sprite) return
  context.clearRect(0, 0, width, height)
  for (const spark of sparks) {
    const alpha = spark.live ? shine(spark) : 0
    if (alpha <= 0) continue
    // The sprite's core is a third of it.
    const d = spark.size * 3
    context.globalAlpha = alpha
    context.drawImage(sprite, spark.x - d / 2, spark.y - d / 2, d, d)
  }
}

function tick(now: number) {
  const dt = Math.max(0, Math.min(0.05, (now - last) / 1000))
  last = now
  const place = placeNow()
  // The thumb's centre, as the track lays it out: 14px + place · (width - 28px).
  const origin = 14 + place * Math.max(0, width - 28)
  step(sparks, dt, origin, height, props.active ? place : null, Math.random)
  draw()
  frame = props.active || sparks.some((s) => s.live) ? requestAnimationFrame(tick) : 0
}

function run() {
  if (frame || !context || reduceMotion.matches || !width) return
  last = performance.now()
  frame = requestAnimationFrame(tick)
}

onMounted(() => {
  const el = canvas.value
  context = el?.getContext('2d') ?? null
  sprite = context ? makeSprite() : undefined
  if (!el || !context) return
  const ctx = context
  sizes = new ResizeObserver(([entry]) => {
    if (!entry) return
    const box = entry.contentRect
    width = box.width
    height = box.height
    const dpr = window.devicePixelRatio || 1
    el.width = Math.round(width * dpr)
    el.height = Math.round(height * dpr)
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
    run()
  })
  sizes.observe(el)
})
watch(() => props.active, run)
onBeforeUnmount(() => {
  cancelAnimationFrame(frame)
  sizes?.disconnect()
})
</script>
<template>
  <canvas
    ref="canvas"
    class="thinking-sparks"
    :data-sparks="active ? sparksAt(at) : 0"
    aria-hidden="true"
  ></canvas>
</template>
<style scoped>
/* As wide as the track, inside the fill: the fill's own clip shows only the part it covers. */
.thinking-sparks {
  position: absolute;
  inset: 0 auto 0 0;
  width: 100cqw;
  height: 100%;
  pointer-events: none;
}
@media (prefers-reduced-motion: reduce) {
  .thinking-sparks {
    display: none;
  }
}
</style>
