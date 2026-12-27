package com.mochy.android.features.cloudspace

import com.mochy.android.domain.workspace.CloudSpaceEntry
import com.mochy.android.domain.workspace.CloudSpacePathRules
import java.text.Collator
import java.util.Locale

/**
 * Sorting orders available in the Cloud Space directory listing bar.
 */
enum class CloudSpaceSortMode(
    val labelZh: String,
) {
    DEFAULT("默认"),
    NAME_ASC("名称"),
    MODIFIED_DESC("修改时间"),
    SIZE_DESC("大小"),
    ;

    fun next(): CloudSpaceSortMode {
        val values = entries
        return values[(ordinal + 1) % values.size]
    }
}

/**
 * Applies the selected [CloudSpaceSortMode] while keeping dot-hidden items at the end
 * and directories ahead of files.
 */
fun sortCloudSpaceEntries(
    entries: List<CloudSpaceEntry>,
    isRootDirectory: Boolean,
    sortMode: CloudSpaceSortMode,
): List<CloudSpaceEntry> {
    if (sortMode == CloudSpaceSortMode.DEFAULT) {
        return CloudSpacePathRules.sortEntries(entries, isRootDirectory = isRootDirectory)
    }
    val collator = Collator.getInstance(Locale.CHINA)
    return entries.sortedWith { a, b ->
        if (a.isHidden != b.isHidden) return@sortedWith if (a.isHidden) 1 else -1
        if (a.isDir != b.isDir) return@sortedWith if (a.isDir) -1 else 1
        when (sortMode) {
            CloudSpaceSortMode.NAME_ASC -> collator.compare(a.name, b.name)
            CloudSpaceSortMode.MODIFIED_DESC -> {
                val timeCmp = b.updatedAt.compareTo(a.updatedAt)
                if (timeCmp != 0) timeCmp else collator.compare(a.name, b.name)
            }
            CloudSpaceSortMode.SIZE_DESC -> {
                val sizeCmp = b.sizeBytes.compareTo(a.sizeBytes)
                if (sizeCmp != 0) sizeCmp else collator.compare(a.name, b.name)
            }
            CloudSpaceSortMode.DEFAULT -> collator.compare(a.name, b.name)
        }
    }
}

internal fun formatCloudSpaceBytes(sizeBytes: Long): String {
    if (sizeBytes < 1024L) return "$sizeBytes B"
    val kb = sizeBytes / 1024.0
    if (kb < 1024.0) return String.format(Locale.US, "%.1f KB", kb)
    val mb = kb / 1024.0
    if (mb < 1024.0) return String.format(Locale.US, "%.1f MB", mb)
    val gb = mb / 1024.0
    return String.format(Locale.US, "%.2f GB", gb)
}

internal fun formatCloudSpaceTimestamp(raw: String): String {
    val trimmed = raw.trim()
    if (trimmed.isEmpty()) return ""
    val normalized = trimmed.replace('T', ' ').substringBefore('Z').substringBefore('+')
    return if (normalized.length >= 16) normalized.substring(0, 16) else normalized
}

internal fun validateSingleEntryName(raw: String): String? {
    val trimmed = raw.trim()
    return when {
        trimmed.isEmpty() -> "名称不能为空"
        trimmed.contains('/') || trimmed.contains('\\') -> "名称不能包含路径分隔符"
        trimmed == "." || trimmed == ".." -> "名称不能为 . 或 .."
        else -> null
    }
}
