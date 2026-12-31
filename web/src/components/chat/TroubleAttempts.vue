<script setup lang="ts">
import { computed, ref } from 'vue'
import Collapse from '@/shared/ui/Collapse.vue'
import MotionList from '@/shared/ui/MotionList.vue'
import { useFollowHeight } from '@/shared/ui/useFollowHeight'
import type { RunTroubleAttempt } from '@/features/chat/types'
import { localizeRunFailure } from '@/features/chat/utils/localizeRunFailure'

// The failed attempts of a run, in order: time in gray, the error in red; a
// channel's name heads its attempts once there is more than one channel. A
// click shows an error in full. The errors' focus ring is drawn inside: the
// fold and the newest attempt's slot clip anything outside them.
// fold: only the newest attempt shows; the earlier ones fold away above it.
// The newest has a slot of its own, where the next one rises from below as it
// goes up, folded or not.
const props = defineProps<{ attempts: RunTroubleAttempt[]; fold?: boolean }>()

type Attempt = { key: string; i: number; at: number; error: string }
type Row = { key: string; heading: string } | Attempt
const many = computed(() => new Set(props.attempts.map((a) => a.channel)).size > 1)
const rows = computed<Row[]>(() =>
  props.attempts.flatMap((a, i): Row[] => {
    const attempt = { key: `a${i}`, i, at: a.at, error: localizeRunFailure(a.error) }
    return many.value && a.channel !== props.attempts[i - 1]?.channel
      ? [{ key: `h${i}`, heading: a.channel }, attempt]
      : [attempt]
  })
)
const latest = computed(() => rows.value.at(-1) as Attempt | undefined)
const earlier = computed(() => rows.value.slice(0, -1))

const full = ref<Set<number>>(new Set())
// An error opening in full (or back to its line) moves the height there; other
// changes (a new attempt, the list folding) have motions of their own. The flip
// reflows within the next frame, which the resize it makes lands in.
const box = ref<HTMLElement>()
const content = ref<HTMLElement>()
let flipping = false
useFollowHeight(
  box,
  () => content.value,
  () => flipping
)
const flip = (i: number) => {
  const next = new Set(full.value)
  if (!next.delete(i)) next.add(i)
  full.value = next
  flipping = true
  requestAnimationFrame(() => requestAnimationFrame(() => (flipping = false)))
}
const clock = (at: number) => new Date(at).toTimeString().slice(0, 8)
</script>

<template>
  <div ref="box">
    <div ref="content">
      <Collapse :open="!fold && earlier.length > 0">
        <MotionList tag="ol" class="flex flex-col gap-0.5 pb-0.5">
          <li
            v-for="r in earlier"
            :key="r.key"
            :class="'heading' in r ? 'pt-0.5 text-ink-3' : 'flex gap-2 text-danger-ink'"
          >
            <template v-if="'heading' in r">{{ r.heading }}</template>
            <template v-else>
              <span class="shrink-0 font-mono text-meta text-ink-3">{{ clock(r.at) }}</span>
              <button
                type="button"
                class="min-w-0 flex-1 cursor-pointer text-left focus-visible:-outline-offset-2"
                :class="full.has(r.i) ? 'whitespace-pre-wrap break-all' : 'truncate'"
                @click="flip(r.i)"
              >
                {{ r.error }}
              </button>
            </template>
          </li>
        </MotionList>
      </Collapse>
      <div class="relative overflow-hidden">
        <Transition name="trouble-roll">
          <div v-if="latest" :key="latest.key" class="flex gap-2 text-danger-ink">
            <span class="shrink-0 font-mono text-meta text-ink-3">{{ clock(latest.at) }}</span>
            <button
              type="button"
              class="min-w-0 flex-1 cursor-pointer text-left focus-visible:-outline-offset-2"
              :class="full.has(latest.i) ? 'whitespace-pre-wrap break-all' : 'truncate'"
              @click="flip(latest.i)"
            >
              {{ latest.error }}
            </button>
          </div>
        </Transition>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* The new attempt rises from below; the one before goes up and out. */
.trouble-roll-enter-active,
.trouble-roll-leave-active {
  transition:
    transform var(--motion-layout-duration) var(--motion-layout),
    opacity var(--motion-fade-duration) var(--motion-fade);
}
.trouble-roll-leave-active {
  position: absolute;
  inset: 0 0 auto 0;
}
.trouble-roll-enter-from {
  transform: translateY(100%);
  opacity: 0;
}
.trouble-roll-leave-to {
  transform: translateY(-100%);
  opacity: 0;
}
@media (prefers-reduced-motion: reduce) {
  .trouble-roll-enter-active,
  .trouble-roll-leave-active {
    transition: none;
  }
}
</style>
