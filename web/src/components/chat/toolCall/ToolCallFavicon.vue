<script setup lang="ts">
import { computed, inject, ref, watch } from 'vue'
import { Globe } from '@/shared/icons'
import { webFetchIconCacheBustKey } from './webFetchIconCache'

const props = withDefaults(
  defineProps<{
    fallbackClass?: string
    favicon?: string
    host?: string
    iconClass?: string
  }>(),
  {
    fallbackClass: 'h-3.5 w-3.5 shrink-0 text-ink-3',
    favicon: '',
    host: '',
    iconClass: 'h-3.5 w-3.5 shrink-0 rounded-sm object-contain',
  }
)

type IconSource = 'backend' | 'cravatar' | 'favicon-im' | 'ddg'

interface IconCandidate {
  src: string
  source: IconSource
}

interface LoadedIcon extends IconCandidate {
  area: number
  height: number
  width: number
}

const cacheBustKey = inject(webFetchIconCacheBustKey, ref(''))
const loadedIcon = ref<LoadedIcon | null>(null)
const failedIconSrcs = ref<string[]>([])
let iconLoadGeneration = 0

const rawIconCandidates = computed<IconCandidate[]>(() => {
  const candidates: IconCandidate[] = []
  const favicon = props.favicon.trim()
  const host = props.host.trim()
  const encodedHost = encodeURIComponent(host)

  if (favicon) candidates.push({ src: favicon, source: 'backend' })
  if (host) {
    candidates.push({
      src: `https://cn.cravatar.com/favicon/api/index.php?url=${encodedHost}`,
      source: 'cravatar',
    })
    candidates.push({ src: `https://favicon.im/${encodedHost}?larger=true`, source: 'favicon-im' })
    candidates.push({ src: `https://icons.duckduckgo.com/ip3/${host}.ico`, source: 'ddg' })
  }

  return candidates.filter(
    (candidate, index) => candidates.findIndex((item) => item.src === candidate.src) === index
  )
})

function withCacheBust(src: string): string {
  if (!cacheBustKey.value) return src
  const paramName = '__debug_icon_cache_bust'

  try {
    const url = new URL(src, window.location.href)
    url.searchParams.set(paramName, cacheBustKey.value)
    return url.toString()
  } catch {
    const separator = src.includes('?') ? '&' : '?'
    return `${src}${separator}${paramName}=${encodeURIComponent(cacheBustKey.value)}`
  }
}

const iconCandidates = computed<IconCandidate[]>(() =>
  rawIconCandidates.value.map((candidate) => ({ ...candidate, src: withCacheBust(candidate.src) }))
)

function isVectorIcon(src: string): boolean {
  return /\.svg(?:[?#]|$)/i.test(src) || src.startsWith('data:image/svg+xml')
}

function shouldUseLoadedIcon(next: LoadedIcon, current: LoadedIcon | null): boolean {
  if (!current || !iconCandidates.value.some((candidate) => candidate.src === current.src)) {
    return true
  }
  if (isVectorIcon(next.src) && !isVectorIcon(current.src)) return true
  if (!isVectorIcon(next.src) && isVectorIcon(current.src)) return false
  return next.area > current.area
}

function rememberLoadedIcon(candidate: IconCandidate, image: HTMLImageElement): void {
  const width = image.naturalWidth || image.width
  const height = image.naturalHeight || image.height
  const next: LoadedIcon = {
    ...candidate,
    area: isVectorIcon(candidate.src) ? Number.POSITIVE_INFINITY : width * height,
    height,
    width,
  }

  if (shouldUseLoadedIcon(next, loadedIcon.value)) {
    loadedIcon.value = next
  }
}

function markIconFailed(src: string): void {
  if (!failedIconSrcs.value.includes(src)) {
    failedIconSrcs.value = [...failedIconSrcs.value, src]
  }
  if (loadedIcon.value?.src === src) {
    loadedIcon.value = null
  }
}

function preloadIcon(candidate: IconCandidate, generation: number): void {
  if (typeof Image === 'undefined') return

  const image = new Image()
  image.decoding = 'async'
  image.onload = () => {
    if (generation !== iconLoadGeneration) return
    rememberLoadedIcon(candidate, image)
  }
  image.onerror = () => {
    if (generation !== iconLoadGeneration) return
    markIconFailed(candidate.src)
  }
  image.src = candidate.src
}

watch(
  iconCandidates,
  (candidates) => {
    iconLoadGeneration += 1
    const generation = iconLoadGeneration
    failedIconSrcs.value = []

    if (
      loadedIcon.value &&
      !candidates.some((candidate) => candidate.src === loadedIcon.value?.src)
    ) {
      loadedIcon.value = null
    }

    candidates.forEach((candidate) => preloadIcon(candidate, generation))
  },
  { immediate: true }
)

const visibleIconSrc = computed(() => loadedIcon.value?.src ?? '')
const showFavicon = computed(() => !!visibleIconSrc.value)
</script>

<template>
  <img
    v-if="showFavicon"
    :src="visibleIconSrc"
    alt=""
    aria-hidden="true"
    :class="iconClass"
    referrerpolicy="no-referrer"
    @error="markIconFailed(visibleIconSrc)"
  />
  <Globe v-else :class="fallbackClass" aria-hidden="true" />
</template>
