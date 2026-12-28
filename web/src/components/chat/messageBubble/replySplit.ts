import { computed, type Ref } from 'vue'
import type { MarkdownSegment } from './markdownImageSegments'

/**
 * A reply showing attachment pictures at its top level splits around them: the first
 * bubble keeps the tools and the text before the first picture, the rest follow it.
 */
export function useReplySplit(options: {
  /** The reply's markdown as shown, cut at its pictures. */
  segments: Ref<readonly MarkdownSegment[]>
  /** The reply's markdown as shown. */
  markdown: Ref<string>
  /** The reply as it arrived, before the typewriter. */
  rawText: () => string
}) {
  const splits = computed(() => options.segments.value.some((s) => s.kind !== 'text'))
  const leadText = computed(() => {
    const first = options.segments.value[0]
    return first?.kind === 'text' ? first.markdown : ''
  })
  const tailSegments = computed(() =>
    splits.value ? options.segments.value.slice(leadText.value ? 1 : 0) : []
  )
  // The first bubble's text: the raw reply decides whether it has any, as before a split.
  const bubbleText = computed(() => (splits.value ? leadText.value : options.rawText()))
  const bubbleMarkdown = computed(() => (splits.value ? leadText.value : options.markdown.value))
  // The stream types and its caret stands in the reply's last text.
  const lastTailTextKey = computed(() => tailSegments.value.findLast((s) => s.kind === 'text')?.key)
  const leadIsLast = computed(() => !lastTailTextKey.value)
  const activeSegmentKey = computed(() => lastTailTextKey.value ?? 'lead')
  return { tailSegments, bubbleText, bubbleMarkdown, leadIsLast, activeSegmentKey }
}
