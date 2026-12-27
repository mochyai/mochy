package com.mochy.android.shared.media

import android.content.Context
import android.net.Uri
import android.provider.OpenableColumns
import android.util.Log
import android.webkit.MimeTypeMap
import androidx.compose.runtime.Immutable
import java.io.ByteArrayOutputStream
import java.io.IOException
import java.util.Locale

private const val TAG = "AttachmentResolver"
private const val DEFAULT_MAX_ATTACHMENT_BYTES: Long = 50L * 1024L * 1024L
private const val COPY_BUFFER_BYTES = 16 * 1024

/**
 * Normalized metadata snapshot for a locally picked photo, camera capture, or SAF document
 * (`ANDROID-NATIVE-R2-05`).
 */
@Immutable
data class PickedLocalAttachment(
    val uriString: String,
    val displayName: String,
    val mimeType: String,
    val sizeBytes: Long,
)

/**
 * Safely resolves display name, MIME type, and byte length for a `content://` or `file://` URI
 * through `ContentResolver`.
 */
fun resolveLocalAttachment(
    context: Context,
    uri: Uri,
    fallbackName: String = "attachment",
): Result<PickedLocalAttachment> = try {
    val resolver = context.contentResolver
    var displayName: String? = null
    var sizeBytes = -1L

    resolver.query(
        uri,
        arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE),
        null,
        null,
        null,
    )?.use { cursor ->
        if (cursor.moveToFirst()) {
            val nameIdx = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME)
            if (nameIdx >= 0 && !cursor.isNull(nameIdx)) {
                displayName = cursor.getString(nameIdx)
            }
            val sizeIdx = cursor.getColumnIndex(OpenableColumns.SIZE)
            if (sizeIdx >= 0 && !cursor.isNull(sizeIdx)) {
                sizeBytes = cursor.getLong(sizeIdx)
            }
        }
    }

    if (sizeBytes < 0L) {
        try {
            resolver.openAssetFileDescriptor(uri, "r")?.use { afd ->
                if (afd.length >= 0L) sizeBytes = afd.length
            }
        } catch (e: IOException) {
            Log.w(TAG, "Could not inspect asset length for $uri", e)
        } catch (e: SecurityException) {
            Log.w(TAG, "Permission denied inspecting asset length for $uri", e)
        }
    }

    val safeName = displayName?.trim()?.takeIf { it.isNotEmpty() }
        ?: uri.lastPathSegment?.substringAfterLast('/')?.takeIf { it.isNotBlank() }
        ?: fallbackName

    val resolvedMime = resolver.getType(uri)?.takeIf { it.isNotBlank() }
        ?: inferMimeTypeFromFileName(safeName)

    Result.success(
        PickedLocalAttachment(
            uriString = uri.toString(),
            displayName = safeName,
            mimeType = resolvedMime,
            sizeBytes = sizeBytes.coerceAtLeast(0L),
        ),
    )
} catch (e: SecurityException) {
    Log.w(TAG, "Permission denied resolving attachment metadata for $uri", e)
    Result.failure(e)
} catch (e: RuntimeException) {
    Log.w(TAG, "Unexpected error resolving attachment metadata for $uri", e)
    Result.failure(e)
}

/**
 * Safely reads attachment bytes from `ContentResolver` with an explicit byte ceiling to prevent OOM.
 */
fun readAttachmentBytes(
    context: Context,
    uriString: String,
    maxBytes: Long = DEFAULT_MAX_ATTACHMENT_BYTES,
): Result<ByteArray> = try {
    val uri = Uri.parse(uriString)
    val stream = context.contentResolver.openInputStream(uri)
        ?: return Result.failure(IOException("Unable to open input stream for URI"))
    stream.use { input ->
        val out = ByteArrayOutputStream()
        val buffer = ByteArray(COPY_BUFFER_BYTES)
        var total = 0L
        while (true) {
            val read = input.read(buffer)
            if (read <= 0) break
            total += read
            if (total > maxBytes) {
                return Result.failure(IOException("Attachment exceeds maximum size of $maxBytes bytes"))
            }
            out.write(buffer, 0, read)
        }
        Result.success(out.toByteArray())
    }
} catch (e: IOException) {
    Log.w(TAG, "I/O failure reading attachment bytes", e)
    Result.failure(e)
} catch (e: SecurityException) {
    Log.w(TAG, "Permission denied reading attachment bytes", e)
    Result.failure(e)
}

private fun inferMimeTypeFromFileName(fileName: String): String {
    val ext = fileName.substringAfterLast('.', missingDelimiterValue = "").lowercase(Locale.ROOT)
    if (ext.isEmpty()) return "application/octet-stream"
    return MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext) ?: "application/octet-stream"
}
