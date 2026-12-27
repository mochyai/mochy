<script setup lang="ts">
import { t } from '@/shared/i18n'
import {
  computed,
  effectScope,
  onScopeDispose,
  ref,
  shallowRef,
  watch,
  type EffectScope,
  type ShallowRef,
} from 'vue'
import { ChevronDown, ChevronUp } from '@/shared/icons'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'
import { toEditLines, type FriendlyEditItem } from './toolCallFriendly'
import {
  planEditFold,
  splitEditStrings,
  trimEditDiff,
  type EditDiffLine,
  type InlineSegment,
  type TrimmedEditHunk,
} from './editDiff/editDiff'
import { useHeightFold } from './useHeightFold'
import { foldMaskStyle, foldPocketStyle } from './toolFold/foldVisual'
import { useInnerFold, useToolInnerFoldForceOpen } from './useToolAutoDisclosure'
import { useDisplaySequence } from '../messageBubble/useDisplaySequence'
import {
  lineNumberOpacity,
  sliceStreamRuns,
  useToolStreamText,
  type StreamFadeRun,
  type StreamTextSlice,
  type UseToolStreamTextResult,
} from '../toolStream/useToolStreamText'

// Trimmed unified diff shared by the inline file pane (foldable past 4 lines under one
// toggle) and the hover preview (unfolded inside its scrollable popover).
const props = withDefaults(
  defineProps<{
    edits: FriendlyEditItem[]
    foldable?: boolean
    retainName?: string
    streaming?: boolean
  }>(),
  {
    foldable: false,
    retainName: 'edit',
    streaming: false,
  }
)

type BandKey = 'before' | 'old' | 'new' | 'after'

interface DiffBand {
  key: BandKey
  hunkIndex: number
  diff: 'context' | 'old' | 'new'
  sign: ' ' | '-' | '+'
  lines: EditDiffLine[]
  sourceText: string
  lineOffsets: number[]
  bandClass: string
  signClass: string
  textClass: string
  inlineClass: string
}

interface EditStreamChannel {
  scope: EffectScope
  itemRef: ShallowRef<FriendlyEditItem>
  oldStream: UseToolStreamTextResult
  newStream: UseToolStreamTextResult
}

interface SmoothedEditEntry {
  item: FriendlyEditItem
  oldText: string
  newText: string
  oldOffsets: number[]
  newOffsets: number[]
  prefix: number
}

const sequence = useDisplaySequence()
const channels = new Map<number, EditStreamChannel>()
const channelsVersion = shallowRef(0)

const stopAllChannels = () => {
  for (const channel of channels.values()) {
    channel.scope.stop()
  }
  channels.clear()
}

watch(
  () => props.edits,
  (edits) => {
    const seen = new Set<number>()
    let changed = false
    for (const edit of edits) {
      seen.add(edit.index)
      const existing = channels.get(edit.index)
      if (existing) {
        existing.itemRef.value = edit
        continue
      }
      const scope = effectScope()
      const itemRef = shallowRef(edit)
      const pair = scope.run(() => ({
        oldStream: useToolStreamText(() => itemRef.value.oldString, {
          streaming: () => props.streaming,
          finish: () => sequence?.snapping.value === true,
        }),
        newStream: useToolStreamText(() => itemRef.value.newString, {
          streaming: () => props.streaming,
          finish: () => sequence?.snapping.value === true,
        }),
      }))
      if (pair) {
        channels.set(edit.index, {
          scope,
          itemRef,
          oldStream: pair.oldStream,
          newStream: pair.newStream,
        })
        changed = true
      } else {
        scope.stop()
      }
    }
    for (const [index, channel] of channels) {
      if (seen.has(index)) continue
      channel.scope.stop()
      channels.delete(index)
      changed = true
    }
    if (changed) channelsVersion.value++
  },
  { immediate: true, flush: 'sync' }
)
onScopeDispose(stopAllChannels)

const pending = computed(() => {
  void channelsVersion.value
  for (const channel of channels.values()) {
    if (channel.oldStream.pending.value || channel.newStream.pending.value) return true
  }
  return false
})
defineExpose({ pending })

function computeLineOffsets(source: string, lines: readonly string[]): number[] {
  const offsets: number[] = []
  let pos = 0
  for (const line of lines) {
    offsets.push(pos)
    pos += line.length
    pos += source.slice(pos, pos + 2) === '\r\n' ? 2 : 1
  }
  return offsets
}

const smoothedEntries = computed<SmoothedEditEntry[]>(() => {
  void channelsVersion.value
  return props.edits.map((edit) => {
    const channel = channels.get(edit.index)
    const oldText = channel ? channel.oldStream.text.value : edit.oldString
    const newText = channel ? channel.newStream.text.value : edit.newString
    const hasNew = newText.length > 0 || edit.newLines.length > 0
    const { oldLines: splitOld, newLines: splitNew } = splitEditStrings(oldText, newText, {
      hasNew,
    })

    let prefix = 0
    const minLen = Math.min(splitOld.length, splitNew.length)
    while (prefix < minLen && splitOld[prefix] === splitNew[prefix]) {
      prefix++
    }

    const oldLines = toEditLines(splitOld, edit.startLine, `${edit.index - 1}-old`)
    const newLines = toEditLines(splitNew, edit.startLine, `${edit.index - 1}-new`)

    return {
      item: {
        ...edit,
        oldString: oldText,
        newString: newText,
        oldLines,
        newLines,
      },
      oldText,
      newText,
      oldOffsets: computeLineOffsets(oldText, splitOld),
      newOffsets: computeLineOffsets(newText, splitNew),
      prefix,
    }
  })
})

const hunks = computed(() =>
  trimEditDiff(
    smoothedEntries.value.map((entry) => entry.item),
    { trimSuffix: !props.streaming }
  )
)
const metaByHunkIndex = computed(() => {
  const map = new Map<number, SmoothedEditEntry>()
  for (const entry of smoothedEntries.value) {
    map.set(entry.item.index, entry)
  }
  return map
})

const foldPlan = computed(() =>
  props.foldable
    ? planEditFold(hunks.value)
    : ({ mode: 'none', collapsible: false, totalLines: 0 } as const)
)

// Only foldable inline cards need retained/preference-backed fold state; hover previews
// stay unfolded without touching Pinia or the row's retained state store.
const innerOpen = props.foldable ? useInnerFold(props.retainName) : ref(true)
const forceOpen = useToolInnerFoldForceOpen()
const collapsible = computed(() => foldPlan.value.collapsible && !forceOpen.value)
const open = computed({
  get: () => forceOpen.value || innerOpen.value,
  set: (value: boolean) => {
    innerOpen.value = value
  },
})

const outerWellEl = ref<HTMLElement>()
let pairedRemovedEl: HTMLElement | null = null
let pairedAddedEl: HTMLElement | null = null
let pairedAfterEl: HTMLElement | null = null

const pairedSetters: Partial<Record<BandKey, (el: unknown) => void>> = {
  old: (el) => {
    pairedRemovedEl = el instanceof HTMLElement ? el : null
  },
  new: (el) => {
    pairedAddedEl = el instanceof HTMLElement ? el : null
  },
  after: (el) => {
    pairedAfterEl = el instanceof HTMLElement ? el : null
  },
}

const getFoldTargets = (): HTMLElement[] => {
  const plan = foldPlan.value
  if (plan.mode === 'single') return outerWellEl.value ? [outerWellEl.value] : []
  if (plan.mode === 'paired') {
    const targets: HTMLElement[] = []
    if (pairedRemovedEl) targets.push(pairedRemovedEl)
    if (plan.addedMaxHeight && pairedAddedEl) targets.push(pairedAddedEl)
    if (plan.collapseAfterContext && pairedAfterEl) targets.push(pairedAfterEl)
    return targets
  }
  return []
}

const fold = useHeightFold(getFoldTargets)
const folded = computed(() => collapsible.value && !open.value)
const clipped = computed(() => folded.value || fold.moving.value)
const foldEdge = computed(() => {
  if (!collapsible.value) return 1
  const openness = fold.openness.value
  return openness === undefined ? (folded.value ? 0 : 1) : openness
})
const showPocket = computed(() => collapsible.value && foldEdge.value < 1)
const pocketStyle = computed(() => foldPocketStyle(foldEdge.value))
const fadeMaskStyle = computed(() => foldMaskStyle(foldEdge.value, { depth: '1.25rem' }))

const isBandFolded = (hunkIdx: number, key: BandKey) =>
  hunkIdx === 0 &&
  foldPlan.value.mode === 'paired' &&
  (key === 'old' || (key === 'new' && !!foldPlan.value.addedMaxHeight))

const singleFoldStyle = computed(() => {
  if (foldPlan.value.mode !== 'single') return {}
  return {
    '--edit-fold-h': foldPlan.value.outerMaxHeight,
    ...(collapsible.value ? fadeMaskStyle.value : {}),
  }
})

const bandFoldClass = (hunkIdx: number, key: BandKey) => {
  if (hunkIdx !== 0 || foldPlan.value.mode !== 'paired') return ''
  if (key === 'old') {
    return [folded.value ? 'max-h-(--edit-fold-h)' : '', clipped.value ? 'overflow-hidden' : '']
  }
  if (key === 'new' && foldPlan.value.addedMaxHeight) {
    return [folded.value ? 'max-h-(--edit-fold-h)' : '', clipped.value ? 'overflow-hidden' : '']
  }
  if (key === 'after' && foldPlan.value.collapseAfterContext) {
    return [folded.value ? 'max-h-0' : '', clipped.value ? 'overflow-hidden' : '']
  }
  return ''
}

const bandFoldStyle = (hunkIdx: number, key: BandKey) => {
  if (hunkIdx !== 0 || foldPlan.value.mode !== 'paired') return undefined
  if (key === 'old') {
    return {
      '--edit-fold-h': foldPlan.value.removedMaxHeight,
      ...(collapsible.value ? fadeMaskStyle.value : {}),
    }
  }
  if (key === 'new' && foldPlan.value.addedMaxHeight) {
    return {
      '--edit-fold-h': foldPlan.value.addedMaxHeight,
      ...(collapsible.value ? fadeMaskStyle.value : {}),
    }
  }
  return undefined
}

const bandsOf = (hunk: TrimmedEditHunk): DiffBand[] => {
  const meta = metaByHunkIndex.value.get(hunk.index)
  const bands: DiffBand[] = []
  if (hunk.beforeContext.length) {
    bands.push({
      key: 'before',
      hunkIndex: hunk.index,
      diff: 'context',
      sign: ' ',
      lines: hunk.beforeContext,
      sourceText: '',
      lineOffsets: [],
      bandClass: hunk.removed.length || hunk.added.length ? 'pb-0.5' : '',
      signClass: 'text-ink-3',
      textClass: 'text-ink-3',
      inlineClass: '',
    })
  }
  if (hunk.removed.length) {
    bands.push({
      key: 'old',
      hunkIndex: hunk.index,
      diff: 'old',
      sign: '-',
      lines: hunk.removed,
      sourceText: meta?.oldText ?? '',
      lineOffsets: meta ? meta.oldOffsets.slice(meta.prefix) : [],
      bandClass: 'overflow-hidden rounded-sm bg-danger-soft',
      signClass: 'text-danger-ink',
      textClass: 'text-ink-soft',
      inlineClass: 'rounded-sm bg-danger-soft text-ink',
    })
  }
  if (hunk.added.length) {
    bands.push({
      key: 'new',
      hunkIndex: hunk.index,
      diff: 'new',
      sign: '+',
      lines: hunk.added,
      sourceText: meta?.newText ?? '',
      lineOffsets: meta ? meta.newOffsets.slice(meta.prefix) : [],
      bandClass: hunk.removed.length
        ? 'mt-1 overflow-hidden rounded-sm bg-ok-soft'
        : 'overflow-hidden rounded-sm bg-ok-soft',
      signClass: 'text-ok-ink',
      textClass: 'text-ink-soft',
      inlineClass: 'rounded-sm bg-ok-soft text-ink',
    })
  }
  if (hunk.afterContext.length) {
    bands.push({
      key: 'after',
      hunkIndex: hunk.index,
      diff: 'context',
      sign: ' ',
      lines: hunk.afterContext,
      sourceText: '',
      lineOffsets: [],
      bandClass: hunk.removed.length || hunk.added.length ? 'pt-0.5' : '',
      signClass: 'text-ink-3',
      textClass: 'text-ink-3',
      inlineClass: '',
    })
  }
  return bands
}

const toggleFold = () => {
  void fold.toggle(() => {
    open.value = !open.value
  })
}

const lineKey = (hunkIndex: number, band: BandKey, index: number) => `${hunkIndex}:${band}:${index}`

const rowGridClass = (hasLineNumbers: boolean) =>
  hasLineNumbers
    ? 'grid min-h-5 grid-cols-[minmax(1.75rem,auto)_1rem_minmax(0,1fr)] gap-1.5 px-2 py-0'
    : 'grid min-h-5 grid-cols-[1rem_minmax(0,1fr)] gap-1.5 px-2 py-0'

const hasSegments = (line: EditDiffLine) => !!line.segments && line.segments.length > 0

function runsForBand(band: DiffBand): readonly StreamFadeRun[] {
  if (band.diff === 'context') return []
  void channelsVersion.value
  const channel = channels.get(band.hunkIndex)
  if (!channel) return []
  return band.diff === 'old' ? channel.oldStream.runs.value : channel.newStream.runs.value
}

function gutterStyle(band: DiffBand, lineIdx: number): { opacity: string } | undefined {
  const runs = runsForBand(band)
  if (!runs.length) return undefined
  const lineStart = band.lineOffsets[lineIdx] ?? 0
  const opacity = lineNumberOpacity(lineStart, runs)
  return opacity !== undefined ? { opacity: String(opacity) } : undefined
}

function lineTextSlices(band: DiffBand, lineIdx: number, text: string): StreamTextSlice[] | null {
  if (!text) return null
  const runs = runsForBand(band)
  if (!runs.length) return null
  const start = band.lineOffsets[lineIdx] ?? 0
  const end = start + text.length
  const intersects = runs.some((run) => run.opacity < 1 && run.end > start && run.start < end)
  if (!intersects) return null
  return sliceStreamRuns(band.sourceText, runs, start, end)
}

function segmentSlices(band: DiffBand, lineIdx: number, segments: InlineSegment[]) {
  const runs = runsForBand(band)
  let cursor = band.lineOffsets[lineIdx] ?? 0
  return segments.map((seg) => {
    const start = cursor
    const end = start + seg.text.length
    cursor = end
    const intersects =
      seg.text.length > 0 &&
      runs.some((run) => run.opacity < 1 && run.end > start && run.start < end)
    const slices = intersects ? sliceStreamRuns(band.sourceText, runs, start, end) : null
    return { seg, slices }
  })
}
</script>

<template>
  <div class="min-w-0" :data-diff-fold="foldPlan.mode" :data-folded="folded ? 'true' : 'false'">
    <ToolCallPanel padding="diff" class="overflow-hidden" :class="collapsible ? 'pb-1.5' : 'pb-1'">
      <div v-if="hunks.length === 1 && hunks[0]?.replaceAll" class="flex items-center px-2 pt-1">
        <span
          data-diff-replace-all
          class="inline-flex items-center rounded-sm bg-fill-1 px-1 text-meta leading-4 text-ink-3"
        >
          {{ t('tools.diff.replaceAll') }}
        </span>
      </div>

      <div
        ref="outerWellEl"
        class="pt-1"
        :class="[
          foldPlan.mode === 'single' && folded ? 'max-h-(--edit-fold-h)' : '',
          foldPlan.mode === 'single' && clipped ? 'overflow-hidden' : '',
        ]"
        :style="singleFoldStyle"
      >
        <div
          v-for="(hunk, hunkIdx) in hunks"
          :key="hunk.index"
          :class="hunkIdx > 0 ? 'mt-1.5 border-t border-line pt-1.5' : ''"
          :data-edit-hunk="hunk.index"
        >
          <div v-if="hunks.length > 1 && hunk.replaceAll" class="mb-1 flex items-center px-2">
            <span
              data-diff-replace-all
              class="inline-flex items-center rounded-sm bg-fill-1 px-1 text-meta leading-4 text-ink-3"
            >
              {{ t('tools.diff.replaceAll') }}
            </span>
          </div>

          <template v-for="band in bandsOf(hunk)" :key="band.key">
            <div
              :ref="hunkIdx === 0 ? pairedSetters[band.key] : undefined"
              :class="[band.bandClass, bandFoldClass(hunkIdx, band.key)]"
              :style="bandFoldStyle(hunkIdx, band.key)"
              :data-diff="band.diff"
            >
              <div
                v-for="(line, idx) in band.lines"
                :key="lineKey(hunk.index, band.key, idx)"
                :class="rowGridClass(hunk.hasLineNumbers)"
              >
                <span
                  v-if="hunk.hasLineNumbers"
                  class="select-none text-right font-mono text-meta leading-5 tabular-nums text-ink-3"
                  :style="gutterStyle(band, idx)"
                  >{{ line.lineNumber || ' ' }}</span
                >
                <span
                  class="select-none text-center font-mono text-xs leading-5"
                  :class="band.signClass"
                  :style="gutterStyle(band, idx)"
                  >{{ band.sign }}</span
                >
                <span
                  class="block min-w-0 whitespace-pre-wrap font-mono text-xs leading-5 [overflow-wrap:anywhere] [tab-size:4]"
                  :class="band.textClass"
                  ><template v-if="hasSegments(line)"
                    ><span
                      v-for="(item, segIdx) in segmentSlices(band, idx, line.segments!)"
                      :key="segIdx"
                      :data-diff-inline="item.seg.changed ? '' : undefined"
                      :class="item.seg.changed ? band.inlineClass : undefined"
                      ><template v-if="item.slices === null">{{ item.seg.text }}</template
                      ><template v-else
                        ><template v-for="slice in item.slices" :key="slice.start"
                          ><template v-if="slice.opacity >= 1">{{ slice.text }}</template
                          ><span
                            v-else
                            data-stream-fade
                            :style="{ opacity: String(slice.opacity) }"
                            >{{ slice.text }}</span
                          ></template
                        ></template
                      ></span
                    ></template
                  ><template v-else-if="!line.text">{{ ' ' }}</template
                  ><template v-else-if="lineTextSlices(band, idx, line.text) === null">{{
                    line.text
                  }}</template
                  ><template v-else
                    ><template
                      v-for="slice in lineTextSlices(band, idx, line.text)"
                      :key="slice.start"
                      ><template v-if="slice.opacity >= 1">{{ slice.text }}</template
                      ><span v-else data-stream-fade :style="{ opacity: String(slice.opacity) }">{{
                        slice.text
                      }}</span></template
                    ></template
                  ></span
                >
              </div>
            </div>
            <span
              v-if="showPocket && isBandFolded(hunkIdx, band.key)"
              aria-hidden="true"
              class="pointer-events-none relative z-10 block h-0 [--fold-bleed-x:0px] [--fold-edge-gap:6px]"
            >
              <span
                class="tool-fold-pocket tool-fold-pocket--bottom rounded-b-sm"
                :style="pocketStyle"
              />
            </span>
          </template>
        </div>
      </div>

      <span
        v-if="showPocket && foldPlan.mode === 'single'"
        aria-hidden="true"
        class="pointer-events-none relative z-10 block h-0"
      >
        <span class="tool-fold-pocket tool-fold-pocket--bottom" :style="pocketStyle" />
      </span>

      <button
        v-if="collapsible"
        type="button"
        data-share-ui="true"
        class="mt-1 flex w-full cursor-pointer items-center gap-1 rounded-sm px-1.5 py-0.5 text-left text-xs transition-colors hover:bg-fill-1"
        :class="open ? 'text-ink-3 hover:text-ink-soft' : 'text-ink-2 hover:text-ink'"
        :aria-expanded="open"
        :aria-label="
          open
            ? t('tools.diff.collapseChanges')
            : t('tools.diff.expandAllChanges', { count: foldPlan.totalLines })
        "
        @click="toggleFold"
      >
        <ChevronDown v-if="!open" class="h-3.5 w-3.5" aria-hidden="true" />
        <ChevronUp v-else class="h-3.5 w-3.5" aria-hidden="true" />
        {{
          open
            ? t('tools.bubble.collapse')
            : t('tools.cmd.expandLines', { count: foldPlan.totalLines })
        }}
      </button>
    </ToolCallPanel>
  </div>
</template>
