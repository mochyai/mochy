package com.mochy.android.features.chat.transcript

import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawWithCache
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.BlendMode
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.CompositingStrategy
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.ConversationLabelRules
import com.mochy.android.domain.chat.FileToolKind
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.MessageRole
import com.mochy.android.domain.chat.MochyToolNameCatalog
import com.mochy.android.domain.chat.SiblingForkIndex
import com.mochy.android.domain.chat.ToolCategory

internal val BOTTOM_DISSOLVE_HEIGHT_DP: Dp = 24.dp

internal sealed interface TranscriptDisplayEntry {
    val stableKey: String

    data class TimeHeader(override val stableKey: String, val timestampMs: Long) : TranscriptDisplayEntry
    data class SupersededGroup(override val stableKey: String, val messages: List<ChatMessage>) : TranscriptDisplayEntry
    data class CompactionRow(override val stableKey: String, val compaction: MessagePart.CompactionSummary) : TranscriptDisplayEntry
    data class NoticeRow(override val stableKey: String, val notice: MessagePart.SystemNotice) : TranscriptDisplayEntry
    data class MessageRow(
        override val stableKey: String,
        val message: ChatMessage,
        val showSenderHeader: Boolean,
        val sourceMessage: ChatMessage = message,
        val sourceMessageIds: List<String> = listOf(sourceMessage.id),
        val isFinalSourceSegment: Boolean = true,
        val isToolOnlyBubble: Boolean = false,
        val followedByToolBubble: Boolean = false,
    ) : TranscriptDisplayEntry
}

internal fun Modifier.transcriptBottomDissolveMask(height: Dp = BOTTOM_DISSOLVE_HEIGHT_DP): Modifier =
    this.graphicsLayer { compositingStrategy = CompositingStrategy.Offscreen }
        .drawWithCache {
            val maskHeightPx = height.toPx()
            val startY = size.height - maskHeightPx
            val brush = if (maskHeightPx > 0f && size.height > maskHeightPx) {
                Brush.verticalGradient(0f to Color.Black, 1f to Color.Transparent, startY = startY, endY = size.height)
            } else null
            val topLeft = Offset(0f, startY)
            val maskSize = Size(size.width, maskHeightPx)
            onDrawWithContent {
                drawContent()
                if (brush != null) drawRect(brush = brush, topLeft = topLeft, size = maskSize, blendMode = BlendMode.DstIn)
            }
        }

private data class ProjectedSegment(
    val displayMessage: ChatMessage,
    val sourceMessage: ChatMessage,
    val sourceMessageIds: List<String> = listOf(sourceMessage.id),
    val isFinalOfSource: Boolean,
)

internal fun isToolCallOnly(msg: ChatMessage): Boolean {
    if (msg.role != MessageRole.ASSISTANT) return false
    var hasTool = false
    for (part in msg.parts) {
        when (part) {
            is MessagePart.ToolUse -> hasTool = true
            is MessagePart.Text -> if (part.text.isNotBlank() || part.isLive) return false
            else -> Unit
        }
    }
    return hasTool
}

private fun friendlyFileFamily(msg: ChatMessage): FileToolKind? {
    if (!isToolCallOnly(msg)) return null
    var family: FileToolKind? = null
    for (part in msg.parts) {
        if (part !is MessagePart.ToolUse) continue
        val kind = MochyToolNameCatalog.describe(part.toolName, part.argumentsJson).fileToolKind ?: return null
        if (family == null) family = kind else if (family != kind) return null
    }
    return family
}

private fun isTodoWriteSegment(msg: ChatMessage): Boolean {
    if (msg.role != MessageRole.ASSISTANT) return false
    val tools = msg.toolCalls
    return tools.isNotEmpty() && tools.all { MochyToolNameCatalog.classify(it.toolName) == ToolCategory.TODO_WRITE }
}

private fun splitAssistantToolMessage(msg: ChatMessage): List<ProjectedSegment> {
    if (msg.role != MessageRole.ASSISTANT || msg.parts.none { it is MessagePart.ToolUse }) {
        return listOf(ProjectedSegment(msg, msg, isFinalOfSource = true))
    }

    val thinkingParts = ArrayList<MessagePart.Thinking>()
    val images = ArrayList<MessagePart.ImageAttachment>()
    val fileRefs = ArrayList<MessagePart.FileReference>()
    val rawGroups = ArrayList<Pair<String, MutableList<MessagePart>>>()
    val pendingText = ArrayList<MessagePart.Text>()
    var textGroupCount = 0

    fun flushText() {
        if (pendingText.isEmpty()) return
        rawGroups.add("text:$textGroupCount" to ArrayList<MessagePart>(pendingText))
        textGroupCount++
        pendingText.clear()
    }

    msg.parts.forEachIndexed { idx, part ->
        when (part) {
            is MessagePart.Thinking -> thinkingParts.add(part)
            is MessagePart.ImageAttachment -> images.add(part)
            is MessagePart.FileReference -> fileRefs.add(part)
            is MessagePart.Text -> if (part.text.isNotBlank() || part.isLive) pendingText.add(part)
            is MessagePart.ToolUse -> {
                flushText()
                val callKey = part.toolCallId.ifBlank { idx.toString() }
                rawGroups.add("tool:$callKey" to mutableListOf(part))
            }
            else -> Unit
        }
    }
    flushText()
    if (rawGroups.isEmpty()) return listOf(ProjectedSegment(msg, msg, isFinalOfSource = true))

    return rawGroups.mapIndexed { index, (tag, bodyParts) ->
        val isFirst = index == 0
        val isFinal = index == rawGroups.lastIndex
        val segId = when {
            tag.startsWith("tool:") -> "${msg.id}#$tag"
            textGroupCount == 1 -> msg.id
            else -> "${msg.id}#$tag"
        }
        val combinedParts = buildList {
            if (isFirst) addAll(thinkingParts)
            addAll(bodyParts)
            if (isFinal) { addAll(images); addAll(fileRefs) }
        }
        ProjectedSegment(
            displayMessage = msg.copy(id = segId, parts = combinedParts, fromSessionId = if (isFinal) msg.fromSessionId else null),
            sourceMessage = msg,
            isFinalOfSource = isFinal,
        )
    }
}

private fun sameAssistantSpeaker(a: ChatMessage, b: ChatMessage): Boolean =
    a.role == MessageRole.ASSISTANT &&
        b.role == MessageRole.ASSISTANT &&
        !ConversationLabelRules.shouldShowSenderHeader(previousVisible = a, current = b)

private fun mergeSegmentsIntoOne(run: List<ProjectedSegment>): ProjectedSegment {
    val first = run.first()
    val last = run.last()
    val mergedParts = buildList {
        val all = run.flatMap { it.displayMessage.parts }
        all.filterIsInstance<MessagePart.Thinking>().forEach(::add)
        all.filterIsInstance<MessagePart.ToolUse>().forEach(::add)
        all.filterIsInstance<MessagePart.Text>().forEach(::add)
        all.filterIsInstance<MessagePart.ImageAttachment>().forEach(::add)
        all.filterIsInstance<MessagePart.FileReference>().forEach(::add)
    }
    val mergedEndMs = run.mapNotNull { it.displayMessage.contentEndAtMs }.maxOrNull() ?: last.displayMessage.contentEndAtMs
    val display = last.displayMessage.copy(
        id = first.displayMessage.id,
        parts = mergedParts,
        createdAtMs = first.displayMessage.createdAtMs,
        contentStartAtMs = first.displayMessage.contentStartAtMs ?: last.displayMessage.contentStartAtMs,
        contentEndAtMs = mergedEndMs,
        fromSessionId = run.mapNotNull { it.displayMessage.fromSessionId }.lastOrNull(),
    )
    val mergedSourceIds = run.flatMap { it.sourceMessageIds }.distinct()
    return ProjectedSegment(
        displayMessage = display,
        sourceMessage = last.sourceMessage,
        sourceMessageIds = mergedSourceIds,
        isFinalOfSource = run.any { it.isFinalOfSource },
    )
}

private fun groupFriendlyToolCallMessages(segments: List<ProjectedSegment>): List<ProjectedSegment> {
    val out = ArrayList<ProjectedSegment>(segments.size)
    var i = 0
    while (i < segments.size) {
        val seg = segments[i]
        val family = friendlyFileFamily(seg.displayMessage)
        if (family == null) {
            out.add(seg)
            i++
            continue
        }
        var j = i + 1
        while (j < segments.size && friendlyFileFamily(segments[j].displayMessage) == family &&
            sameAssistantSpeaker(seg.displayMessage, segments[j].displayMessage)
        ) {
            j++
        }
        out.add(if (j - i == 1) seg else mergeSegmentsIntoOne(segments.subList(i, j)))
        i = j
    }
    return out
}

private fun groupToolCallMessages(segments: List<ProjectedSegment>): List<ProjectedSegment> {
    val out = ArrayList<ProjectedSegment>(segments.size)
    var i = 0
    while (i < segments.size) {
        val seg = segments[i]
        if (!isToolCallOnly(seg.displayMessage) || isTodoWriteSegment(seg.displayMessage)) {
            out.add(seg)
            i++
            continue
        }
        var j = i + 1
        while (j < segments.size && isToolCallOnly(segments[j].displayMessage) &&
            !isTodoWriteSegment(segments[j].displayMessage) &&
            sameAssistantSpeaker(seg.displayMessage, segments[j].displayMessage)
        ) {
            j++
        }
        val next = segments.getOrNull(j)
        if (next != null && !isTodoWriteSegment(next.displayMessage) && sameAssistantSpeaker(seg.displayMessage, next.displayMessage)) {
            j++
        }
        out.add(if (j - i == 1) seg else mergeSegmentsIntoOne(segments.subList(i, j)))
        i = j
    }
    return out
}

internal fun projectTranscriptEntries(
    messages: List<ChatMessage>,
    hideTimestamp: Boolean,
    mergeToolCalls: Boolean = false,
): List<TranscriptDisplayEntry> {
    val result = ArrayList<TranscriptDisplayEntry>(messages.size * 2)
    val segmentBuffer = ArrayList<ProjectedSegment>()
    val usedKeys = HashSet<String>(messages.size * 2)
    var previousVisible: ChatMessage? = null
    var lastTimestampMs: Long? = null

    fun uniqueKey(base: String): String {
        if (usedKeys.add(base)) return base
        var n = 2
        while (!usedKeys.add("${base}_$n")) n++
        return "${base}_$n"
    }

    fun flushSegments() {
        if (segmentBuffer.isEmpty()) return
        val grouped = if (mergeToolCalls) groupToolCallMessages(segmentBuffer) else groupFriendlyToolCallMessages(segmentBuffer)
        segmentBuffer.clear()
        for (seg in grouped) {
            val showHeader = ConversationLabelRules.shouldShowSenderHeader(previousVisible, seg.displayMessage)
            result.add(
                TranscriptDisplayEntry.MessageRow(
                    stableKey = uniqueKey("msg_${seg.displayMessage.id}"),
                    message = seg.displayMessage,
                    showSenderHeader = showHeader,
                    sourceMessage = seg.sourceMessage,
                    sourceMessageIds = seg.sourceMessageIds,
                    isFinalSourceSegment = seg.isFinalOfSource,
                    isToolOnlyBubble = isToolCallOnly(seg.displayMessage),
                ),
            )
            previousVisible = seg.displayMessage
        }
    }

    var i = 0
    while (i < messages.size) {
        val msg = messages[i]
        if (msg.role == MessageRole.TOOL && msg.parts.all { it is MessagePart.ToolOutput }) {
            i++
            continue
        }
        if (msg.superseded) {
            flushSegments()
            val group = mutableListOf(msg)
            var j = i + 1
            while (j < messages.size && messages[j].superseded) {
                group.add(messages[j])
                j++
            }
            result.add(TranscriptDisplayEntry.SupersededGroup(uniqueKey("superseded_${msg.id}"), group))
            i = j
            continue
        }
        val compactions = msg.parts.filterIsInstance<MessagePart.CompactionSummary>()
        if (compactions.isNotEmpty()) {
            flushSegments()
            compactions.forEachIndexed { idx, c -> result.add(TranscriptDisplayEntry.CompactionRow(uniqueKey("compaction_${msg.id}_$idx"), c)) }
        }
        if (msg.hidden) {
            flushSegments()
            msg.parts.filterIsInstance<MessagePart.SystemNotice>().forEachIndexed { idx, n ->
                result.add(TranscriptDisplayEntry.NoticeRow(uniqueKey("notice_${msg.id}_$idx"), n))
            }
            i++
            continue
        }
        val ts = msg.effectiveTimestampMs
        if (!hideTimestamp && ConversationLabelRules.shouldShowTimeSeparator(lastTimestampMs, ts)) {
            flushSegments()
            result.add(TranscriptDisplayEntry.TimeHeader(uniqueKey("time_${msg.id}_$ts"), ts))
        }
        if (ts > 0L) lastTimestampMs = ts

        if (msg.role != MessageRole.ASSISTANT) {
            flushSegments()
            segmentBuffer.add(ProjectedSegment(msg, msg, isFinalOfSource = true))
            flushSegments()
        } else {
            segmentBuffer.addAll(splitAssistantToolMessage(msg))
        }
        i++
    }
    flushSegments()

    for (idx in 0 until result.lastIndex) {
        val cur = result[idx] as? TranscriptDisplayEntry.MessageRow ?: continue
        val next = result[idx + 1] as? TranscriptDisplayEntry.MessageRow ?: continue
        if (cur.message.role == MessageRole.ASSISTANT && next.isToolOnlyBubble) {
            result[idx] = cur.copy(followedByToolBubble = true)
        }
    }
    return result
}

/**
 * Resolves the sibling branch switcher for a projected [TranscriptDisplayEntry.MessageRow] by
 * checking every constituent source message ID in order, preserving `< 1/2 >` branch switching
 * when a fork's direct child is tool-only and merged or coalesced with subsequent messages.
 */
internal fun resolveEntrySiblingForkIndex(
    entry: TranscriptDisplayEntry.MessageRow,
    siblingSwitchers: Map<String, SiblingForkIndex>,
): SiblingForkIndex? {
    if (!entry.isFinalSourceSegment) return null
    for (sourceId in entry.sourceMessageIds) {
        siblingSwitchers[sourceId]?.let { return it }
    }
    return siblingSwitchers[entry.sourceMessage.id]
}

/**
 * Returns the first projected tool call ID belonging to [entry] so long-pressing a separated tool
 * bubble opens that exact bubble's tool source rather than always jumping to the source message's
 * first tool call.
 */
internal fun resolveProjectedMenuToolCallId(entry: TranscriptDisplayEntry.MessageRow): String? =
    entry.message.toolCalls.firstOrNull()?.toolCallId?.trim()?.takeIf { it.isNotEmpty() }
