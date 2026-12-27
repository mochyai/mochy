package com.mochy.android.domain.chat

import kotlin.math.min
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject

data class InlineDiffSegment(
    val text: String,
    val changed: Boolean,
)

data class DiffLineView(
    val lineNumber: String,
    val text: String,
    val segments: List<InlineDiffSegment> = emptyList(),
)

data class TrimmedEditHunk(
    val index: Int,
    val replaceAll: Boolean,
    val beforeContext: List<DiffLineView>,
    val removed: List<DiffLineView>,
    val added: List<DiffLineView>,
    val afterContext: List<DiffLineView>,
) {
    val totalLines: Int
        get() = beforeContext.size + removed.size + added.size + afterContext.size
}

data class DiffLineStats(
    val addedLines: Int,
    val removedLines: Int,
)

data class FileToolMemberSummary(
    val toolCallId: String,
    val kind: FileToolKind,
    val filePath: String,
    val displayPath: String,
    val status: ToolCallStatus,
    val addedLines: Int = 0,
    val removedLines: Int = 0,
    val readOffset: Int? = null,
    val readLimit: Int? = null,
    val hunks: List<TrimmedEditHunk> = emptyList(),
)

sealed interface TranscriptToolSlot {
    data class SingleTool(
        val toolUse: MessagePart.ToolUse,
        val descriptor: ToolDescriptor,
        val fileSummary: FileToolMemberSummary? = null,
    ) : TranscriptToolSlot

    data class CoalescedFileGroup(
        val kind: FileToolKind,
        val groupTitle: String,
        val iconKey: String,
        val groupStatus: ToolCallStatus,
        val members: List<FileToolMemberSummary>,
        val totalAddedLines: Int,
        val totalRemovedLines: Int,
    ) : TranscriptToolSlot
}

/**
 * Pure engine grouping consecutive same-kind file tools (`>= 2` `Read`, `Write`, or `Edit`/`MultiEdit`)
 * into [TranscriptToolSlot.CoalescedFileGroup] and computing trimmed unified diff `+/-` line counts
 * with `O(L)` character-level inline highlight segments (1:1 port of Web `editDiff.ts`).
 */
object ToolFileGroupCoalescer {
    private const val INLINE_MAX_PAIRED_LINES = 4
    private const val INLINE_MAX_CHANGED_RATIO = 0.85

    fun coalesceToolParts(tools: List<MessagePart.ToolUse>): List<TranscriptToolSlot> {
        if (tools.isEmpty()) return emptyList()
        val decorated = tools.map { tool ->
            val desc = MochyToolNameCatalog.describe(tool.toolName, tool.argumentsJson)
            val summary = desc.fileToolKind?.let { buildFileMemberSummary(tool, it) }
            Triple(tool, desc, summary)
        }

        val out = ArrayList<TranscriptToolSlot>(decorated.size)
        var i = 0
        while (i < decorated.size) {
            val (tool, desc, summary) = decorated[i]
            val kind = desc.fileToolKind
            if (kind == null || summary == null) {
                out.add(TranscriptToolSlot.SingleTool(tool, desc))
                i++
                continue
            }

            var j = i + 1
            while (j < decorated.size && decorated[j].second.fileToolKind == kind && decorated[j].third != null) {
                j++
            }
            if (j - i >= 2) {
                val groupMembers = decorated.subList(i, j).mapNotNull { it.third }
                out.add(
                    TranscriptToolSlot.CoalescedFileGroup(
                        kind = kind,
                        groupTitle = groupHeaderTitle(kind),
                        iconKey = groupHeaderIcon(kind),
                        groupStatus = aggregateGroupStatus(groupMembers.map { it.status }),
                        members = groupMembers,
                        totalAddedLines = groupMembers.sumOf { it.addedLines },
                        totalRemovedLines = groupMembers.sumOf { it.removedLines },
                    ),
                )
            } else {
                out.add(TranscriptToolSlot.SingleTool(tool, desc, summary))
            }
            i = j
        }
        return out
    }

    /**
     * Counts `+` and `-` changed lines in a raw unified diff patch while excluding `+++`, `---`, `@@`, and `\ ` headers.
     */
    fun countUnifiedDiffLines(unifiedDiff: String): DiffLineStats {
        if (unifiedDiff.isEmpty()) return DiffLineStats(0, 0)
        var added = 0
        var removed = 0
        for (rawLine in normalizeNewlines(unifiedDiff).split('\n')) {
            when {
                rawLine.startsWith("+++ ") || rawLine == "+++" -> Unit
                rawLine.startsWith("--- ") || rawLine == "---" -> Unit
                rawLine.startsWith("@@") || rawLine.startsWith("\\ ") -> Unit
                rawLine.startsWith("+") -> added++
                rawLine.startsWith("-") -> removed++
            }
        }
        return DiffLineStats(addedLines = added, removedLines = removed)
    }

    fun computeWriteAddedLines(content: String): Int {
        val norm = normalizeNewlines(content)
        if (norm.isEmpty()) return 0
        val stripped = if (norm.endsWith('\n')) norm.dropLast(1) else norm
        return if (stripped.isEmpty()) 1 else stripped.count { it == '\n' } + 1
    }

    fun splitEditStrings(rawOld: String, rawNew: String, hasNew: Boolean = true): Pair<List<String>, List<String>> {
        val oldNorm = normalizeNewlines(rawOld)
        val newNorm = normalizeNewlines(rawNew)
        if (!hasNew) {
            return splitSingle(oldNorm, stripTrailingNewline = true) to emptyList()
        }
        val stripBoth = (oldNorm.isEmpty() || oldNorm.endsWith('\n')) &&
            (newNorm.isEmpty() || newNorm.endsWith('\n'))
        return splitSingle(oldNorm, stripBoth) to splitSingle(newNorm, stripBoth)
    }

    fun summarizeEditArguments(argumentsJson: String): Pair<DiffLineStats, List<TrimmedEditHunk>> {
        val obj = MochyToolNameCatalog.parseLooseJsonObject(argumentsJson) ?: return DiffLineStats(0, 0) to emptyList()
        val editsArray = obj["edits"] as? JsonArray
        if (editsArray != null && editsArray.isNotEmpty()) {
            val hunks = editsArray.mapIndexedNotNull { idx, item ->
                val editObj = item as? JsonObject ?: return@mapIndexedNotNull null
                buildTrimmedHunk(idx, editObj)
            }
            return DiffLineStats(
                addedLines = hunks.sumOf { it.added.size },
                removedLines = hunks.sumOf { it.removed.size },
            ) to hunks
        }

        val hasOldOrNew = obj.containsKey("old_string") || obj.containsKey("new_string") ||
            obj.containsKey("Target") || obj.containsKey("Replacement")
        if (hasOldOrNew) {
            val hunk = buildTrimmedHunk(0, obj)
            return DiffLineStats(hunk.added.size, hunk.removed.size) to listOf(hunk)
        }

        val patch = obj.firstNonBlank("diff", "patch")
        if (patch.isNotEmpty()) {
            return countUnifiedDiffLines(patch) to emptyList()
        }
        return DiffLineStats(0, 0) to emptyList()
    }

    internal fun computeInlineSegments(oldText: String, newText: String): Pair<List<InlineDiffSegment>, List<InlineDiffSegment>>? {
        if (oldText == newText || (oldText.isEmpty() && newText.isEmpty())) return null
        val minLen = min(oldText.length, newText.length)
        var prefix = 0
        while (prefix < minLen && oldText[prefix] == newText[prefix]) prefix++
        if (prefix > 0 && prefix < oldText.length && oldText[prefix - 1].isHighSurrogate() && oldText[prefix].isLowSurrogate()) {
            prefix--
        }

        var suffix = 0
        val maxSuffix = minLen - prefix
        while (suffix < maxSuffix && oldText[oldText.length - 1 - suffix] == newText[newText.length - 1 - suffix]) {
            suffix++
        }
        if (suffix > 0 && oldText.length - suffix > prefix &&
            oldText[oldText.length - suffix].isLowSurrogate() &&
            oldText[oldText.length - 1 - suffix].isHighSurrogate()
        ) {
            suffix--
        }

        val oldChanged = oldText.length - prefix - suffix
        val newChanged = newText.length - prefix - suffix
        val combined = oldText.length + newText.length
        if (combined == 0 || (oldChanged + newChanged).toDouble() / combined.toDouble() > INLINE_MAX_CHANGED_RATIO) {
            return null
        }
        if (oldChanged > 0 && newChanged > 0 && suffix == 0 && oldText.substring(0, prefix).isBlank()) {
            return null
        }

        fun build(text: String): List<InlineDiffSegment> {
            val end = text.length - suffix
            return buildList {
                if (prefix > 0) add(InlineDiffSegment(text.substring(0, prefix), changed = false))
                if (end > prefix) add(InlineDiffSegment(text.substring(prefix, end), changed = true))
                if (suffix > 0) add(InlineDiffSegment(text.substring(end), changed = false))
            }
        }
        return build(oldText) to build(newText)
    }

    private fun buildTrimmedHunk(index: Int, editObj: JsonObject): TrimmedEditHunk {
        val rawOld = editObj.str("old_string") ?: editObj.str("Target").orEmpty()
        val hasNew = editObj.containsKey("new_string") || editObj.containsKey("Replacement")
        val rawNew = editObj.str("new_string") ?: editObj.str("Replacement").orEmpty()
        val replaceAll = editObj.bool("replace_all") ?: false
        val (oldLines, newLines) = splitEditStrings(rawOld, rawNew, hasNew)

        val minLen = min(oldLines.size, newLines.size)
        var prefix = 0
        while (prefix < minLen && oldLines[prefix] == newLines[prefix]) prefix++
        var suffix = 0
        val maxSuffix = minLen - prefix
        while (suffix < maxSuffix && oldLines[oldLines.size - 1 - suffix] == newLines[newLines.size - 1 - suffix]) {
            suffix++
        }

        val rawRemoved = oldLines.subList(prefix, oldLines.size - suffix)
        val rawAdded = newLines.subList(prefix, newLines.size - suffix)
        if (rawRemoved.isEmpty() && rawAdded.isEmpty() && oldLines.isNotEmpty()) {
            return TrimmedEditHunk(
                index = index,
                replaceAll = replaceAll,
                beforeContext = oldLines.mapIndexed { idx, line -> DiffLineView((idx + 1).toString(), line) },
                removed = emptyList(),
                added = emptyList(),
                afterContext = emptyList(),
            )
        }

        val before = if (prefix > 0) listOf(DiffLineView(prefix.toString(), oldLines[prefix - 1])) else emptyList()
        val after = if (suffix > 0) {
            val lineNo = newLines.size - suffix + 1
            listOf(DiffLineView(lineNo.toString(), newLines[newLines.size - suffix]))
        } else {
            emptyList()
        }

        val removedViews = rawRemoved.mapIndexed { idx, line -> DiffLineView((prefix + idx + 1).toString(), line) }.toMutableList()
        val addedViews = rawAdded.mapIndexed { idx, line -> DiffLineView((prefix + idx + 1).toString(), line) }.toMutableList()

        if (removedViews.isNotEmpty() && removedViews.size == addedViews.size && removedViews.size <= INLINE_MAX_PAIRED_LINES) {
            for (k in removedViews.indices) {
                val inlinePair = computeInlineSegments(removedViews[k].text, addedViews[k].text) ?: continue
                removedViews[k] = removedViews[k].copy(segments = inlinePair.first)
                addedViews[k] = addedViews[k].copy(segments = inlinePair.second)
            }
        }

        return TrimmedEditHunk(
            index = index,
            replaceAll = replaceAll,
            beforeContext = before,
            removed = removedViews,
            added = addedViews,
            afterContext = after,
        )
    }

    private fun buildFileMemberSummary(tool: MessagePart.ToolUse, kind: FileToolKind): FileToolMemberSummary {
        val args = MochyToolNameCatalog.parseLooseJsonObject(tool.argumentsJson)
        val rawPath = args.firstNonBlank("file_path", "path", "Path")
        val displayPath = MochyToolNameCatalog.displayRelativePath(rawPath)
        return when (kind) {
            FileToolKind.READ -> FileToolMemberSummary(
                toolCallId = tool.toolCallId,
                kind = kind,
                filePath = rawPath,
                displayPath = displayPath,
                status = tool.status,
                readOffset = args?.long("offset")?.toInt() ?: args?.long("StartLine")?.toInt(),
                readLimit = args?.long("limit")?.toInt() ?: args?.long("EndLine")?.toInt(),
            )
            FileToolKind.WRITE -> {
                val content = args?.str("content") ?: args?.str("Content").orEmpty()
                FileToolMemberSummary(
                    toolCallId = tool.toolCallId,
                    kind = kind,
                    filePath = rawPath,
                    displayPath = displayPath,
                    status = tool.status,
                    addedLines = computeWriteAddedLines(content),
                )
            }
            FileToolKind.EDIT -> {
                val (stats, hunks) = summarizeEditArguments(tool.argumentsJson)
                FileToolMemberSummary(
                    toolCallId = tool.toolCallId,
                    kind = kind,
                    filePath = rawPath,
                    displayPath = displayPath,
                    status = tool.status,
                    addedLines = stats.addedLines,
                    removedLines = stats.removedLines,
                    hunks = hunks,
                )
            }
        }
    }

    private fun aggregateGroupStatus(statuses: List<ToolCallStatus>): ToolCallStatus = when {
        statuses.any { it == ToolCallStatus.FAILED } -> ToolCallStatus.FAILED
        statuses.any { it == ToolCallStatus.WAITING_APPROVAL } -> ToolCallStatus.WAITING_APPROVAL
        statuses.any { it == ToolCallStatus.RUNNING } -> ToolCallStatus.RUNNING
        statuses.any { it == ToolCallStatus.INTERRUPTED } -> ToolCallStatus.INTERRUPTED
        else -> ToolCallStatus.SUCCEEDED
    }

    private fun groupHeaderTitle(kind: FileToolKind): String = when (kind) {
        FileToolKind.READ -> "读取文件"
        FileToolKind.WRITE -> "写入文件"
        FileToolKind.EDIT -> "编辑文件"
    }

    private fun groupHeaderIcon(kind: FileToolKind): String = when (kind) {
        FileToolKind.READ -> "FileText"
        FileToolKind.WRITE -> "FilePlus2"
        FileToolKind.EDIT -> "PencilLine"
    }

    private fun normalizeNewlines(value: String): String =
        value.replace("\r\n", "\n").replace('\r', '\n')

    private fun splitSingle(value: String, stripTrailingNewline: Boolean): List<String> {
        if (value.isEmpty()) return emptyList()
        val text = if (stripTrailingNewline && value.endsWith('\n')) value.dropLast(1) else value
        return text.split('\n')
    }
}
