package com.mochy.android.app

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.BadParcelableException
import android.provider.OpenableColumns
import android.util.Log
import androidx.core.content.IntentCompat
import androidx.core.content.pm.ShortcutManagerCompat
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.workspace.MediaPathRules
import java.io.File
import java.io.FileInputStream
import java.io.FileOutputStream
import java.io.IOException
import java.security.MessageDigest
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

/** Metadata-only reference to an inbound shared file or image URI (zero bitmap decoding in `app/`). */
data class InboundShareItem(
    val uriString: String,
    val displayName: String,
    val mimeType: String,
    val sizeBytes: Long = 0L,
) {
    val isImage: Boolean
        get() = mimeType.startsWith("image/", ignoreCase = true)
}

/** Normalized payload received from `ACTION_SEND` / `ACTION_SEND_MULTIPLE` intents. */
data class InboundSharePayload(
    val text: String? = null,
    val subject: String? = null,
    val items: List<InboundShareItem> = emptyList(),
    val directShareBranchId: String? = null,
    val directShareShortcutId: String? = null,
    val truncatedItemCount: Int = 0,
) {
    val hasContent: Boolean
        get() = !text.isNullOrBlank() || items.isNotEmpty()

    val formattedText: String
        get() = listOfNotNull(
            subject?.trim()?.takeIf { it.isNotEmpty() && it != text?.trim() },
            text?.trim()?.takeIf { it.isNotEmpty() },
        ).joinToString("\n")
}

internal data class RawInboundShareIntent(
    val text: String?,
    val subject: String?,
    val shortcutId: String?,
    val fallbackMime: String,
    val uris: List<Uri>,
    val truncatedItemCount: Int,
)

internal object InboundShareParser {
    private const val TAG = "InboundShareParser"
    private const val INBOUND_SHARE_CACHE_SUBDIR = "inbound_share"
    private const val PENDING_SUBDIR = "_pending"
    private const val COPY_BUFFER_BYTES = 16 * 1024
    const val MAX_SHARED_ITEMS = 8
    const val MAX_SHARED_FILE_BYTES: Long = 50L * 1024L * 1024L

    private val inFlightStagedCounts = ConcurrentHashMap<String, Int>()

    fun isShareIntent(intent: Intent?): Boolean {
        val action = intent?.action ?: return false
        return action == Intent.ACTION_SEND || action == Intent.ACTION_SEND_MULTIPLE
    }

    internal fun capSharedItemsCount(totalCount: Int, maxItems: Int = MAX_SHARED_ITEMS): Pair<Int, Int> {
        val safeMax = maxItems.coerceAtLeast(0)
        val safeTotal = totalCount.coerceAtLeast(0)
        val accepted = safeTotal.coerceAtMost(safeMax)
        return accepted to (safeTotal - accepted)
    }

    /**
     * Extracts extras and validates URI schemes/authorities on the calling thread without touching
     * `ContentResolver` IPC. Returns `null` on corrupt/malformed parcelable intents.
     */
    fun extractRawIntent(intent: Intent?, packageName: String): RawInboundShareIntent? {
        if (intent == null || !isShareIntent(intent)) return null
        return try {
            val sharedText = intent.getCharSequenceExtra(Intent.EXTRA_TEXT)?.toString()?.trim()?.takeIf { it.isNotEmpty() }
            val subject = intent.getStringExtra(Intent.EXTRA_SUBJECT)?.trim()?.takeIf { it.isNotEmpty() }
            val shortcutId = intent.getStringExtra(ShortcutManagerCompat.EXTRA_SHORTCUT_ID)?.trim()?.takeIf { it.isNotEmpty() }
            val fallbackMime = intent.type?.takeIf { it.isNotBlank() && it != "*/*" } ?: "application/octet-stream"

            val rawUris = when (intent.action) {
                Intent.ACTION_SEND -> listOfNotNull(
                    IntentCompat.getParcelableExtra(intent, Intent.EXTRA_STREAM, Uri::class.java),
                )
                Intent.ACTION_SEND_MULTIPLE -> IntentCompat.getParcelableArrayListExtra(
                    intent,
                    Intent.EXTRA_STREAM,
                    Uri::class.java,
                ).orEmpty()
                else -> emptyList()
            }
            val allowed = rawUris.filter { uri ->
                MediaPathRules.isAllowedExternalContentUri(uri.scheme, uri.authority, uri.path, packageName)
            }
            val (acceptedCount, truncatedCount) = capSharedItemsCount(allowed.size)
            val acceptedUris = allowed.take(acceptedCount)
            if (sharedText == null && acceptedUris.isEmpty()) return null
            RawInboundShareIntent(
                text = sharedText,
                subject = subject,
                shortcutId = shortcutId,
                fallbackMime = fallbackMime,
                uris = acceptedUris,
                truncatedItemCount = truncatedCount,
            )
        } catch (e: BadParcelableException) {
            Log.w(TAG, "Ignoring inbound share intent with corrupt parcelable extras", e); null
        } catch (e: ClassCastException) {
            Log.w(TAG, "Ignoring inbound share intent with unexpected extra types", e); null
        } catch (e: SecurityException) {
            Log.w(TAG, "Ignoring inbound share intent due to security exception", e); null
        }
    }

    /** Resolves `ContentResolver` metadata strictly on `Dispatchers.IO`. */
    suspend fun resolveRawIntent(
        context: Context,
        raw: RawInboundShareIntent,
    ): InboundSharePayload? = withContext(Dispatchers.IO) {
        val items = raw.uris.map { uri -> resolveItemMetadata(context, uri, raw.fallbackMime) }
        val payload = InboundSharePayload(
            text = raw.text,
            subject = raw.subject,
            items = items,
            directShareBranchId = null,
            directShareShortcutId = raw.shortcutId,
            truncatedItemCount = raw.truncatedItemCount,
        )
        payload.takeIf { it.hasContent }
    }

    /**
     * Eagerly copies accepted `content://` streams into cache on `Dispatchers.IO` while the
     * incoming Intent read grant is still active.
     */
    suspend fun stageItemsToCache(
        context: Context,
        scope: ServerIdentityScope?,
        items: List<InboundShareItem>,
        maxBytesPerFile: Long = MAX_SHARED_FILE_BYTES,
        outInFlightPaths: MutableSet<String>? = null,
    ): List<InboundShareItem> = withContext(Dispatchers.IO) {
        if (items.isEmpty()) return@withContext emptyList()
        val dir = if (scope != null) scopedCacheDir(context.cacheDir, scope) else pendingCacheDir(context.cacheDir)
        if (!dir.exists() && !dir.mkdirs()) {
            Log.w(TAG, "Unable to create inbound share cache directory")
            return@withContext emptyList()
        }
        items.mapNotNull { item ->
            val uri = Uri.parse(item.uriString)
            if (isStagedShareFileUri(item.uriString, context.cacheDir)) {
                return@mapNotNull promoteStagedFile(dir, item, outInFlightPaths)
            }
            if (!MediaPathRules.isAllowedExternalContentUri(uri.scheme, uri.authority, uri.path, context.packageName)) return@mapNotNull null
            copySingleStream(context, dir, uri, item, maxBytesPerFile, outInFlightPaths)
        }
    }

    fun isStagedShareFileUri(uriString: String, cacheDir: File): Boolean {
        val file = fileFromUriString(uriString) ?: return false
        return isUnderDirectory(file, File(cacheDir, INBOUND_SHARE_CACHE_SUBDIR)) && file.isFile
    }

    fun markInFlight(items: List<InboundShareItem>, cacheDir: File): MutableSet<String> {
        val marked = LinkedHashSet<String>()
        val root = File(cacheDir, INBOUND_SHARE_CACHE_SUBDIR)
        for (item in items) {
            val file = fileFromUriString(item.uriString) ?: continue
            if (isUnderDirectory(file, root)) registerInFlightFile(file)?.let { marked.add(it) }
        }
        return marked
    }

    fun unmarkInFlight(paths: Set<String>) {
        for (path in paths) unregisterInFlightPath(path)
    }

    private fun registerInFlightFile(file: File): String? {
        val canonical = safeCanonicalPath(file) ?: return null
        inFlightStagedCounts.compute(canonical) { _, count -> (count ?: 0) + 1 }
        return canonical
    }

    private fun unregisterInFlightPath(canonical: String?) {
        if (canonical == null) return
        inFlightStagedCounts.computeIfPresent(canonical) { _, count -> if (count > 1) count - 1 else null }
    }

    fun purgeOrphanShareCache(cacheDir: File, referencedUris: Set<String>) {
        val root = File(cacheDir, INBOUND_SHARE_CACHE_SUBDIR)
        if (!root.exists()) return
        val protectedPaths = HashSet<String>(inFlightStagedCounts.keys)
        for (raw in referencedUris) {
            fileFromUriString(raw)?.let { safeCanonicalPath(it) }?.let { protectedPaths.add(it) }
        }
        root.walkBottomUp().forEach { entry ->
            if (entry == root) return@forEach
            if (entry.isFile) {
                val canonical = safeCanonicalPath(entry) ?: return@forEach
                if (canonical !in protectedPaths && !entry.delete()) {
                    Log.w(TAG, "Failed deleting orphan inbound share cache file")
                }
            } else if (entry.isDirectory && entry.list()?.isEmpty() == true) {
                entry.delete()
            }
        }
    }

    fun deleteScopeShareCache(cacheDir: File, scope: ServerIdentityScope) {
        val dir = scopedCacheDir(cacheDir, scope)
        if (dir.exists() && !dir.deleteRecursively()) {
            Log.w(TAG, "Failed deleting scoped inbound share cache directory")
        }
    }

    fun deleteAllShareCache(cacheDir: File) {
        val root = File(cacheDir, INBOUND_SHARE_CACHE_SUBDIR)
        if (root.exists() && !root.deleteRecursively()) {
            Log.w(TAG, "Failed deleting inbound share cache directory")
        }
    }

    private fun promoteStagedFile(
        targetDir: File,
        item: InboundShareItem,
        outInFlightPaths: MutableSet<String>?,
    ): InboundShareItem? {
        val source = fileFromUriString(item.uriString) ?: return null
        if (isUnderDirectory(source, targetDir)) return item
        val dest = File(targetDir, "share_${UUID.randomUUID()}")
        val sourcePath = registerInFlightFile(source)
        val destPath = registerInFlightFile(dest)
        var succeeded = false
        try {
            if (source.renameTo(dest)) {
                succeeded = true
                if (outInFlightPaths != null && destPath != null) outInFlightPaths.add(destPath)
                return item.copy(uriString = Uri.fromFile(dest).toString(), sizeBytes = dest.length())
            }
            FileInputStream(source).use { input ->
                FileOutputStream(dest).use { output -> input.copyTo(output, COPY_BUFFER_BYTES) }
            }
            if (!source.delete()) Log.w(TAG, "Failed deleting promoted pending share file")
            succeeded = true
            if (outInFlightPaths != null && destPath != null) outInFlightPaths.add(destPath)
            return item.copy(uriString = Uri.fromFile(dest).toString(), sizeBytes = dest.length())
        } catch (e: IOException) {
            Log.w(TAG, "Failed promoting pending staged share file", e)
            return null
        } finally {
            if (!succeeded && dest.exists()) dest.delete()
            if (outInFlightPaths == null || !succeeded) unregisterInFlightPath(destPath)
            unregisterInFlightPath(sourcePath)
        }
    }

    private fun copySingleStream(
        context: Context, targetDir: File, uri: Uri, item: InboundShareItem, maxBytes: Long,
        outInFlightPaths: MutableSet<String>?,
    ): InboundShareItem? {
        val tempFile = File(targetDir, "share_${UUID.randomUUID()}")
        val tempPath = registerInFlightFile(tempFile)
        var succeeded = false
        return try {
            val input = context.contentResolver.openInputStream(uri) ?: return null
            var total = 0L
            input.use { stream ->
                FileOutputStream(tempFile).use { output ->
                    val buffer = ByteArray(COPY_BUFFER_BYTES)
                    while (true) {
                        val read = stream.read(buffer)
                        if (read <= 0) break
                        total += read
                        if (total > maxBytes) throw IOException("Shared file exceeds maximum allowed size")
                        output.write(buffer, 0, read)
                    }
                }
            }
            succeeded = true
            if (outInFlightPaths != null && tempPath != null) outInFlightPaths.add(tempPath)
            item.copy(uriString = Uri.fromFile(tempFile).toString(), sizeBytes = total)
        } catch (e: IOException) {
            Log.w(TAG, "Failed copying inbound shared stream", e); null
        } catch (e: SecurityException) {
            Log.w(TAG, "Permission denied copying inbound shared stream", e); null
        } finally {
            if (!succeeded && tempFile.exists()) tempFile.delete()
            if (outInFlightPaths == null || !succeeded) unregisterInFlightPath(tempPath)
        }
    }

    private fun resolveItemMetadata(context: Context, uri: Uri, fallbackMime: String): InboundShareItem {
        val resolvedMime = try {
            context.contentResolver.getType(uri)?.takeIf { it.isNotBlank() } ?: fallbackMime
        } catch (e: RuntimeException) {
            Log.w(TAG, "Unable to query MIME type for shared URI", e)
            fallbackMime
        }
        var displayName = sanitizeDisplayName(uri.lastPathSegment.orEmpty())
        var sizeBytes = 0L
        try {
            context.contentResolver.query(
                uri,
                arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE),
                null,
                null,
                null,
            )?.use { cursor ->
                if (cursor.moveToFirst()) {
                    val nameIdx = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME)
                    if (nameIdx >= 0 && !cursor.isNull(nameIdx)) {
                        displayName = sanitizeDisplayName(cursor.getString(nameIdx).orEmpty())
                    }
                    val sizeIdx = cursor.getColumnIndex(OpenableColumns.SIZE)
                    if (sizeIdx >= 0 && !cursor.isNull(sizeIdx)) {
                        sizeBytes = cursor.getLong(sizeIdx).coerceAtLeast(0L)
                    }
                }
            }
        } catch (e: RuntimeException) {
            Log.w(TAG, "Unable to query metadata for shared URI", e)
        }
        if (displayName.isBlank()) {
            displayName = if (resolvedMime.startsWith("image/", ignoreCase = true)) "shared_image.jpg" else "shared_file"
        }
        return InboundShareItem(uriString = uri.toString(), displayName = displayName, mimeType = resolvedMime, sizeBytes = sizeBytes)
    }

    private fun fileFromUriString(uriString: String): File? {
        val parsed = try { java.net.URI(uriString) } catch (e: java.net.URISyntaxException) { return null } catch (e: IllegalArgumentException) { return null }
        return if ("file".equals(parsed.scheme, ignoreCase = true)) {
            try { File(parsed) } catch (e: IllegalArgumentException) { parsed.path?.takeIf { it.isNotBlank() }?.let(::File) }
        } else null
    }

    private fun isUnderDirectory(file: File, dir: File): Boolean {
        val filePath = safeCanonicalPath(file) ?: return false
        val dirPath = safeCanonicalPath(dir) ?: return false
        return filePath.startsWith(dirPath + File.separator)
    }

    private fun safeCanonicalPath(file: File): String? = try {
        file.canonicalPath
    } catch (e: IOException) {
        null
    }

    private fun sanitizeDisplayName(raw: String): String =
        raw.substringAfterLast('/').substringAfterLast('\\').filterNot { it.isISOControl() }.trim().take(128)

    private fun pendingCacheDir(cacheDir: File): File = File(File(cacheDir, INBOUND_SHARE_CACHE_SUBDIR), PENDING_SUBDIR)

    private fun scopedCacheDir(cacheDir: File, scope: ServerIdentityScope): File {
        val digest = MessageDigest.getInstance("SHA-256").digest(scope.storageKey.toByteArray(Charsets.UTF_8))
            .joinToString("") { "%02x".format(it) }.take(24)
        return File(File(cacheDir, INBOUND_SHARE_CACHE_SUBDIR), digest)
    }
}
