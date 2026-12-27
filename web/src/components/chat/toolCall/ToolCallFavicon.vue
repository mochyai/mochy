<script setup lang="ts">
import { computed, inject, ref, watch } from 'vue'
import { Globe } from '@/shared/icons'
import { webFetchIconCacheBustKey } from './webFetchIconCache'

const props = withDefaults(
  defineProps<{
    fallbackClass?: string
    favicon?: string
    iconClass?: string
  }>(),
  {
    fallbackClass: 'h-3.5 w-3.5 shrink-0 text-ink-3',
    favicon: '',
    iconClass: 'h-3.5 w-3.5 shrink-0 rounded-sm object-contain',
  }
)

const cacheBustKey = inject(webFetchIconCacheBustKey, ref(''))
const visibleIconSrc = ref('')
let iconLoadGeneration = 0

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

// Never forward visited hosts to third-party favicon aggregators; render only
// backend-provided favicon metadata and fall back to the local Globe icon.
const targetSrc = computed(() => {
  const favicon = props.favicon.trim()
  return favicon ? withCacheBust(favicon) : ''
})

watch(
  targetSrc,
  (src) => {
    iconLoadGeneration += 1
    const generation = iconLoadGeneration
    if (!src) {
      visibleIconSrc.value = ''
      return
    }
    if (visibleIconSrc.value !== src) visibleIconSrc.value = ''
    if (typeof Image === 'undefined') return

    const image = new Image()
    image.decoding = 'async'
    image.onload = () => {
      if (generation === iconLoadGeneration) visibleIconSrc.value = src
    }
    image.onerror = () => {
      if (generation === iconLoadGeneration) visibleIconSrc.value = ''
    }
    image.src = src
  },
  { immediate: true }
)
</script>

<template>
  <img
    v-if="visibleIconSrc"
    :src="visibleIconSrc"
    alt=""
    aria-hidden="true"
    :class="iconClass"
    referrerpolicy="no-referrer"
    @error="visibleIconSrc = ''"
  />
  <Globe v-else :class="fallbackClass" aria-hidden="true" />
</template>
