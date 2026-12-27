package com.mochy.android.shared.media

import android.util.Log
import java.io.File

private const val TAG = "PastedImageCache"

internal const val PASTE_CACHE_DIR_NAME = "pasted_images"
internal const val STALE_PASTE_MAX_AGE_MS: Long = 24L * 60L * 60L * 1000L

/**
 * Extracts a safe filename residing directly inside [PASTE_CACHE_DIR_NAME], rejecting
 * path separators and traversal segments.
 */
internal fun extractPastedCacheFileName(localUri: String?): String? {
    val raw = localUri?.trim()?.takeIf { it.isNotEmpty() } ?: return null
    val marker = "/$PASTE_CACHE_DIR_NAME/"
    val idx = raw.lastIndexOf(marker)
    if (idx < 0) return null
    val name = raw.substring(idx + marker.length).substringBefore('?').substringBefore('#')
    return name.takeIf { it.isNotEmpty() && !it.contains('/') && !it.contains('\\') && !it.contains("..") }
}

/**
 * Removes temp files in `cacheDir/pasted_images/` that are older than [maxAgeMs] and not
 * referenced by [activeFileNames] or [allDraftReferencedUris].
 *
 * When [allDraftReferencedUris] is `null`, pruning conservatively skips deletion so another
 * branch's draft attachment (such as a failed upload waiting for retry) is never wiped.
 */
internal fun pruneStalePastedImages(
    cacheDir: File,
    activeFileNames: Set<String> = emptySet(),
    allDraftReferencedUris: Set<String>? = null,
    maxAgeMs: Long = STALE_PASTE_MAX_AGE_MS,
    nowMs: Long = System.currentTimeMillis(),
): Int {
    if (allDraftReferencedUris == null) return 0
    val dir = File(cacheDir, PASTE_CACHE_DIR_NAME)
    if (!dir.exists() || !dir.isDirectory) return 0
    val files = dir.listFiles() ?: return 0
    val protectedNames = HashSet<String>(activeFileNames.size + allDraftReferencedUris.size)
    protectedNames.addAll(activeFileNames)
    for (uri in allDraftReferencedUris) {
        extractPastedCacheFileName(uri)?.let { protectedNames.add(it) }
    }
    var removed = 0
    for (file in files) {
        if (!file.isFile || file.name in protectedNames) continue
        if (nowMs - file.lastModified() >= maxAgeMs) {
            if (file.delete()) removed++ else Log.w(TAG, "Could not prune stale paste file ${file.name}")
        }
    }
    return removed
}
