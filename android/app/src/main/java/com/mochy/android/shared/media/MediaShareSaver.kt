package com.mochy.android.shared.media

import android.app.Activity
import android.content.ActivityNotFoundException
import android.content.ClipData
import android.content.ClipboardManager
import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Environment
import android.provider.MediaStore
import android.util.Log
import androidx.core.content.FileProvider
import java.io.File
import java.io.IOException
import java.util.Locale

/**
 * Pure Android OS bridge for gallery saving, system sharing, and clipboard copy
 * (`ANDROID-NATIVE-R2-05`). Requires zero legacy storage permissions on API 35/36.
 */
object MediaShareSaver {
    private const val TAG = "MediaShareSaver"

    const val FILE_PROVIDER_AUTHORITY_SUFFIX: String = ".fileprovider"
    const val SHARED_MEDIA_CACHE_DIR: String = "shared_media"
    const val CAMERA_CAPTURES_CACHE_DIR: String = "camera_captures"
    private const val GALLERY_SUBFOLDER: String = "Mochy"

    /**
     * Writes image bytes into `Pictures/Mochy` through `MediaStore.Images.Media` using atomic
     * `IS_PENDING` publication.
     */
    fun saveImageToGallery(
        context: Context,
        bytes: ByteArray,
        displayName: String,
        mimeType: String = "image/png",
    ): Result<Uri> {
        val resolver = context.contentResolver
        val normalizedMime = mimeType.ifBlank { "image/png" }
        val safeName = ensureExtension(sanitizeFileName(displayName, "mochy_image"), normalizedMime)
        val values = ContentValues().apply {
            put(MediaStore.Images.Media.DISPLAY_NAME, safeName)
            put(MediaStore.Images.Media.MIME_TYPE, normalizedMime)
            put(
                MediaStore.Images.Media.RELATIVE_PATH,
                "${Environment.DIRECTORY_PICTURES}/$GALLERY_SUBFOLDER",
            )
            put(MediaStore.Images.Media.IS_PENDING, 1)
        }

        val insertedUri = try {
            resolver.insert(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, values)
        } catch (e: RuntimeException) {
            Log.w(TAG, "Failed to insert MediaStore row for $safeName", e)
            return Result.failure(e)
        } ?: return Result.failure(IOException("MediaStore rejected image insert"))

        return try {
            val stream = resolver.openOutputStream(insertedUri)
                ?: throw IOException("Unable to open MediaStore output stream")
            stream.use { output ->
                output.write(bytes)
                output.flush()
            }
            val publish = ContentValues().apply {
                put(MediaStore.Images.Media.IS_PENDING, 0)
            }
            resolver.update(insertedUri, publish, null, null)
            Result.success(insertedUri)
        } catch (e: IOException) {
            cleanupPendingMediaRow(context, insertedUri)
            Log.w(TAG, "Failed writing image bytes to gallery", e)
            Result.failure(e)
        } catch (e: SecurityException) {
            cleanupPendingMediaRow(context, insertedUri)
            Log.w(TAG, "Security error writing image bytes to gallery", e)
            Result.failure(e)
        } catch (e: RuntimeException) {
            cleanupPendingMediaRow(context, insertedUri)
            Log.w(TAG, "Runtime error writing image bytes to gallery", e)
            Result.failure(e)
        }
    }

    /**
     * Writes an image to `cacheDir/shared_media/` and opens Android's `ACTION_SEND` chooser.
     */
    fun shareImage(
        context: Context,
        bytes: ByteArray,
        displayName: String,
        mimeType: String = "image/png",
        chooserTitle: String = "分享图片",
    ): Result<Unit> = shareFile(
        context = context,
        bytes = bytes,
        displayName = ensureExtension(sanitizeFileName(displayName, "mochy_image"), mimeType),
        mimeType = mimeType.ifBlank { "image/png" },
        chooserTitle = chooserTitle,
    )

    /**
     * Writes any file payload to `cacheDir/shared_media/` and opens Android's `ACTION_SEND` chooser.
     */
    fun shareFile(
        context: Context,
        bytes: ByteArray,
        displayName: String,
        mimeType: String = "application/octet-stream",
        chooserTitle: String = "分享文件",
    ): Result<Unit> {
        val safeName = sanitizeFileName(displayName, "mochy_file")
        val normalizedMime = mimeType.ifBlank { "application/octet-stream" }
        val uri = writeToSharedCacheUri(context, bytes, safeName)
            .getOrElse { return Result.failure(it) }

        return try {
            val sendIntent = Intent(Intent.ACTION_SEND).apply {
                type = normalizedMime
                putExtra(Intent.EXTRA_STREAM, uri)
                clipData = ClipData.newUri(context.contentResolver, safeName, uri)
                addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
            }
            val chooser = Intent.createChooser(sendIntent, chooserTitle).apply {
                addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                if (context !is Activity) {
                    addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                }
            }
            context.startActivity(chooser)
            Result.success(Unit)
        } catch (e: ActivityNotFoundException) {
            Log.w(TAG, "No share target activity available", e)
            Result.failure(e)
        } catch (e: SecurityException) {
            Log.w(TAG, "Permission error launching share sheet", e)
            Result.failure(e)
        }
    }

    /**
     * Launches Android's system share sheet for plain text content.
     */
    fun shareText(
        context: Context,
        text: String,
        subject: String? = null,
        chooserTitle: String = "分享",
    ): Result<Unit> = try {
        val sendIntent = Intent(Intent.ACTION_SEND).apply {
            type = "text/plain"
            putExtra(Intent.EXTRA_TEXT, text)
            if (!subject.isNullOrBlank()) {
                putExtra(Intent.EXTRA_SUBJECT, subject)
            }
        }
        val chooser = Intent.createChooser(sendIntent, chooserTitle).apply {
            if (context !is Activity) {
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            }
        }
        context.startActivity(chooser)
        Result.success(Unit)
    } catch (e: ActivityNotFoundException) {
        Log.w(TAG, "No activity available to share text", e)
        Result.failure(e)
    } catch (e: RuntimeException) {
        Log.w(TAG, "Failed launching text share sheet", e)
        Result.failure(e)
    }

    /**
     * Writes an image into `cacheDir/shared_media/` and copies its `FileProvider` URI to clipboard.
     */
    fun copyImageToClipboard(
        context: Context,
        bytes: ByteArray,
        displayName: String,
        mimeType: String = "image/png",
    ): Result<Unit> {
        val safeName = ensureExtension(sanitizeFileName(displayName, "mochy_image"), mimeType)
        val uri = writeToSharedCacheUri(context, bytes, safeName)
            .getOrElse { return Result.failure(it) }
        return try {
            val clipboard = context.getSystemService(ClipboardManager::class.java)
                ?: return Result.failure(IllegalStateException("ClipboardManager unavailable"))
            clipboard.setPrimaryClip(ClipData.newUri(context.contentResolver, safeName, uri))
            Result.success(Unit)
        } catch (e: RuntimeException) {
            Log.w(TAG, "Failed copying image URI to clipboard", e)
            Result.failure(e)
        }
    }

    /**
     * Copies plain text to the Android system clipboard.
     */
    fun copyTextToClipboard(
        context: Context,
        label: String,
        text: String,
    ): Result<Unit> = try {
        val clipboard = context.getSystemService(ClipboardManager::class.java)
            ?: return Result.failure(IllegalStateException("ClipboardManager unavailable"))
        clipboard.setPrimaryClip(ClipData.newPlainText(label.ifBlank { "Mochy" }, text))
        Result.success(Unit)
    } catch (e: RuntimeException) {
        Log.w(TAG, "Failed copying text to clipboard", e)
        Result.failure(e)
    }

    private fun writeToSharedCacheUri(
        context: Context,
        bytes: ByteArray,
        safeFileName: String,
    ): Result<Uri> = try {
        val cacheDir = File(context.cacheDir, SHARED_MEDIA_CACHE_DIR)
        if (!cacheDir.exists() && !cacheDir.mkdirs()) {
            Result.failure(IOException("Unable to create shared_media cache directory"))
        } else {
            val file = File(cacheDir, safeFileName)
            file.writeBytes(bytes)
            val authority = "${context.packageName}$FILE_PROVIDER_AUTHORITY_SUFFIX"
            Result.success(FileProvider.getUriForFile(context, authority, file))
        }
    } catch (e: IOException) {
        Log.w(TAG, "Failed writing shared media cache file", e)
        Result.failure(e)
    } catch (e: IllegalArgumentException) {
        Log.w(TAG, "FileProvider authority misconfigured", e)
        Result.failure(e)
    }

    private fun cleanupPendingMediaRow(context: Context, uri: Uri) {
        try {
            context.contentResolver.delete(uri, null, null)
        } catch (e: RuntimeException) {
            Log.w(TAG, "Failed cleaning up pending MediaStore row $uri", e)
        }
    }

    private fun sanitizeFileName(rawName: String, fallback: String): String {
        val base = rawName.trim().substringAfterLast('/').substringAfterLast('\\')
        val cleaned = buildString(base.length) {
            for (ch in base) {
                if (ch.code >= 0x20 && ch != '/' && ch != '\\' && ch != ':' && ch != '*' &&
                    ch != '?' && ch != '"' && ch != '<' && ch != '>' && ch != '|'
                ) {
                    append(ch)
                }
            }
        }.trim().trimStart('.')
        return cleaned.ifEmpty { fallback }
    }

    private fun ensureExtension(name: String, mimeType: String): String {
        if (name.contains('.')) return name
        val ext = when (mimeType.trim().lowercase(Locale.ROOT)) {
            "image/jpeg", "image/jpg" -> "jpg"
            "image/webp" -> "webp"
            "image/gif" -> "gif"
            "image/heic" -> "heic"
            else -> "png"
        }
        return "$name.$ext"
    }
}
