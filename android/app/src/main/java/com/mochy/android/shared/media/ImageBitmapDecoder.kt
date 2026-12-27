package com.mochy.android.shared.media

import android.graphics.BitmapFactory
import android.util.Log
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import java.io.File
import kotlin.math.max
import kotlinx.coroutines.CancellationException

/**
 * Shared safe image bitmap decoder with bounds preflight, power-of-two downsampling,
 * and OOM/runtime exception protection.
 */
object ImageBitmapDecoder {
    private const val TAG = "ImageBitmapDecoder"
    const val DEFAULT_MAX_DIMENSION_PX: Int = 2048

    fun decode(
        bytes: ByteArray? = null,
        localFile: File? = null,
        maxDimensionPx: Int = DEFAULT_MAX_DIMENSION_PX,
    ): ImageBitmap? = when {
        bytes != null -> decodeBytes(bytes, maxDimensionPx)
        localFile != null -> decodeFile(localFile, maxDimensionPx)
        else -> null
    }

    fun decodeBytes(
        bytes: ByteArray,
        maxDimensionPx: Int = DEFAULT_MAX_DIMENSION_PX,
    ): ImageBitmap? {
        return try {
            val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
            BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
            if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return null
            val sampleSize = computeInSampleSize(bounds.outWidth, bounds.outHeight, maxDimensionPx)
            val decodeOpts = BitmapFactory.Options().apply { inSampleSize = sampleSize }
            BitmapFactory.decodeByteArray(bytes, 0, bytes.size, decodeOpts)?.asImageBitmap()
        } catch (e: CancellationException) {
            throw e
        } catch (e: OutOfMemoryError) {
            Log.w(TAG, "Out of memory decoding image bytes", e)
            null
        } catch (e: RuntimeException) {
            Log.w(TAG, "Failed decoding image bytes into bitmap", e)
            null
        }
    }

    fun decodeFile(
        file: File,
        maxDimensionPx: Int = DEFAULT_MAX_DIMENSION_PX,
    ): ImageBitmap? {
        return try {
            val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
            BitmapFactory.decodeFile(file.absolutePath, bounds)
            if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return null
            val sampleSize = computeInSampleSize(bounds.outWidth, bounds.outHeight, maxDimensionPx)
            val decodeOpts = BitmapFactory.Options().apply { inSampleSize = sampleSize }
            BitmapFactory.decodeFile(file.absolutePath, decodeOpts)?.asImageBitmap()
        } catch (e: CancellationException) {
            throw e
        } catch (e: OutOfMemoryError) {
            Log.w(TAG, "Out of memory decoding image file ${file.name}", e)
            null
        } catch (e: RuntimeException) {
            Log.w(TAG, "Failed decoding image file ${file.name} into bitmap", e)
            null
        }
    }

    internal fun computeInSampleSize(
        outWidth: Int,
        outHeight: Int,
        maxDimensionPx: Int,
    ): Int {
        val safeMax = maxDimensionPx.coerceAtLeast(1)
        var sampleSize = 1
        while (max(outWidth / sampleSize, outHeight / sampleSize) > safeMax) {
            sampleSize *= 2
        }
        return sampleSize
    }
}
