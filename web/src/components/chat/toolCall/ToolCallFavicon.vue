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

const cacheBustKey = inject(webFetchIconCacheBustKey, ref(''))
const loadedAreas = ref(new Map<string, number>())
const activeImages = new Map<string, HTMLImageElement>()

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

// Race backend-provided favicon metadata against multi-source host icon services
// and keep the highest-resolution (or vector) icon that loads cleanly.
const iconCandidates = computed<string[]>(() => {
  const candidates = new Set<string>()
  const favicon = props.favicon.trim()
  const host = props.host.trim().replace(/:\d+$/, '')
  const encodedHost = encodeURIComponent(host)

  if (favicon) candidates.add(withCacheBust(favicon))
  if (host) {
    candidates.add(
      withCacheBust(`https://cn.cravatar.com/favicon/api/index.php?url=${encodedHost}`)
    )
    candidates.add(withCacheBust(`https://favicon.im/${encodedHost}?larger=true`))
    candidates.add(withCacheBust(`https://icons.duckduckgo.com/ip3/${encodedHost}.ico`))
  }

  return [...candidates]
})

function isVectorIcon(src: string): boolean {
  return /\.svg(?:[?#]|$)/i.test(src) || src.startsWith('data:image/svg+xml')
}

function dropLoadedIcon(src: string): void {
  if (!loadedAreas.value.has(src)) return
  const next = new Map(loadedAreas.value)
  next.delete(src)
  loadedAreas.value = next
}

function preloadIcon(src: string): void {
  if (typeof Image === 'undefined') return

  const image = new Image()
  image.decoding = 'async'
  image.referrerPolicy = 'no-referrer'
  activeImages.set(src, image)

  image.onload = () => {
    if (activeImages.get(src) !== image) return
    const area = isVectorIcon(src)
      ? Number.POSITIVE_INFINITY
      : (image.naturalWidth || image.width) * (image.naturalHeight || image.height)
    const next = new Map(loadedAreas.value)
    next.set(src, area)
    loadedAreas.value = next
  }
  image.onerror = () => {
    if (activeImages.get(src) !== image) return
    dropLoadedIcon(src)
  }
  image.src = src
}

watch(
  iconCandidates,
  (candidates) => {
    const active = new Set(candidates)

    for (const src of [...activeImages.keys()]) {
      if (!active.has(src)) {
        activeImages.delete(src)
      }
    }

    let pruned = false
    const nextLoaded = new Map<string, number>()
    for (const [src, area] of loadedAreas.value) {
      if (active.has(src)) {
        nextLoaded.set(src, area)
      } else {
        pruned = true
      }
    }
    if (pruned) {
      loadedAreas.value = nextLoaded
    }

    for (const src of candidates) {
      if (!activeImages.has(src)) {
        preloadIcon(src)
      }
    }
  },
  { immediate: true }
)

const visibleIconSrc = computed(() => {
  let bestSrc = ''
  let bestArea = -1

  for (const src of iconCandidates.value) {
    const area = loadedAreas.value.get(src)
    if (area !== undefined && area > bestArea) {
      bestArea = area
      bestSrc = src
    }
  }

  return bestSrc
})
</script>

<template>
  <img
    v-if="visibleIconSrc"
    :src="visibleIconSrc"
    alt=""
    aria-hidden="true"
    :class="iconClass"
    referrerpolicy="no-referrer"
    @error="dropLoadedIcon(visibleIconSrc)"
  />
  <Globe v-else :class="fallbackClass" aria-hidden="true" />
</template>
