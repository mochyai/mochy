package com.mochy.android.shared.workspace

import android.content.Context
import android.graphics.Bitmap
import android.graphics.Canvas as AndroidCanvas
import android.graphics.Color as AndroidColor
import android.graphics.pdf.PdfRenderer
import android.os.ParcelFileDescriptor
import android.util.Log
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import java.io.File
import java.io.IOException
import java.util.UUID
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

private const val TAG = "PdfDocumentHandle"
private const val PDF_CACHE_SUBDIR = "pdf_preview"
private const val MAX_RENDER_DIM_PX = 2048
internal const val MIN_PDF_RENDER_WIDTH_PX = 960

/**
 * Thread-safe native handle owning a `PdfRenderer`, its backing `ParcelFileDescriptor`, and any
 * temporary cache file created from in-memory bytes. Guarantees deterministic resource release.
 */
internal class PdfDocumentHandle(
    private val descriptor: ParcelFileDescriptor,
    private val renderer: PdfRenderer,
    private val tempFileToDelete: File?,
) {
    private val renderMutex = Mutex()
    private val stateLock = Any()
    private var closed = false
    private var rendering = false
    private var released = false

    val pageCount: Int = renderer.pageCount

    suspend fun renderPage(pageIndex: Int, targetWidthPx: Int): ImageBitmap? = renderMutex.withLock {
        if (pageIndex !in 0 until pageCount) return@withLock null
        val canRender = synchronized(stateLock) {
            if (closed) {
                false
            } else {
                rendering = true
                true
            }
        }
        if (!canRender) return@withLock null
        try {
            val page = renderer.openPage(pageIndex)
            try {
                val safePageWidth = page.width.coerceAtLeast(1)
                val safePageHeight = page.height.coerceAtLeast(1)
                val desiredWidth = targetWidthPx.coerceIn(MIN_PDF_RENDER_WIDTH_PX, MAX_RENDER_DIM_PX)
                val aspect = safePageHeight.toFloat() / safePageWidth.toFloat()
                var outWidth = desiredWidth
                var outHeight = (desiredWidth * aspect).toInt().coerceAtLeast(1)
                if (outHeight > MAX_RENDER_DIM_PX) {
                    outHeight = MAX_RENDER_DIM_PX
                    outWidth = (outHeight / aspect).toInt().coerceAtLeast(1)
                }
                val bitmap = Bitmap.createBitmap(outWidth, outHeight, Bitmap.Config.ARGB_8888)
                val canvas = AndroidCanvas(bitmap)
                canvas.drawColor(AndroidColor.WHITE)
                page.render(bitmap, null, null, PdfRenderer.Page.RENDER_MODE_FOR_DISPLAY)
                bitmap.asImageBitmap()
            } finally {
                page.close()
            }
        } finally {
            finishRenderAndReleaseIfClosed()
        }
    }

    /**
     * Marks this handle closed without blocking the caller; if a render is in flight on an IO
     * thread, native teardown is deferred until `page.close()` finishes in `renderPage`'s finally.
     */
    fun closeQuietly() {
        val releaseNow = synchronized(stateLock) {
            closed = true
            if (!rendering && !released) {
                released = true
                true
            } else {
                false
            }
        }
        if (releaseNow) releaseNativeResources()
    }

    private fun finishRenderAndReleaseIfClosed() {
        val releaseNow = synchronized(stateLock) {
            rendering = false
            if (closed && !released) {
                released = true
                true
            } else {
                false
            }
        }
        if (releaseNow) releaseNativeResources()
    }

    private fun releaseNativeResources() {
        try {
            renderer.close()
        } catch (e: RuntimeException) {
            Log.w(TAG, "Error closing PdfRenderer", e)
        }
        try {
            descriptor.close()
        } catch (e: IOException) {
            Log.w(TAG, "Error closing ParcelFileDescriptor", e)
        }
        val temp = tempFileToDelete
        if (temp != null && temp.exists() && !temp.delete()) {
            Log.w(TAG, "Failed deleting temp PDF cache file ${temp.name}")
        }
    }
}

internal fun openPdfHandle(
    context: Context,
    pdfBytes: ByteArray?,
    pdfFile: File?,
): Result<PdfDocumentHandle> {
    var createdTemp: File? = null
    var descriptor: ParcelFileDescriptor? = null
    var renderer: PdfRenderer? = null
    return try {
        val targetFile = when {
            pdfFile != null -> pdfFile
            pdfBytes != null -> {
                val dir = File(context.cacheDir, PDF_CACHE_SUBDIR)
                if (!dir.exists() && !dir.mkdirs()) {
                    throw IOException("Unable to create PDF cache directory")
                }
                val temp = File(dir, "doc_${UUID.randomUUID()}.pdf")
                temp.writeBytes(pdfBytes)
                createdTemp = temp
                temp
            }
            else -> throw IllegalArgumentException("PDF source is empty")
        }
        descriptor = ParcelFileDescriptor.open(targetFile, ParcelFileDescriptor.MODE_READ_ONLY)
        renderer = PdfRenderer(descriptor)
        Result.success(PdfDocumentHandle(descriptor, renderer, createdTemp))
    } catch (e: IOException) {
        cleanupOpenFailure(renderer, descriptor, createdTemp)
        Log.w(TAG, "I/O error opening PDF document", e)
        Result.failure(e)
    } catch (e: SecurityException) {
        cleanupOpenFailure(renderer, descriptor, createdTemp)
        Log.w(TAG, "Password-protected or unreadable PDF document", e)
        Result.failure(e)
    } catch (e: RuntimeException) {
        cleanupOpenFailure(renderer, descriptor, createdTemp)
        Log.w(TAG, "Unexpected error opening PDF document", e)
        Result.failure(e)
    }
}

private fun cleanupOpenFailure(
    renderer: PdfRenderer?,
    descriptor: ParcelFileDescriptor?,
    tempFile: File?,
) {
    try {
        renderer?.close()
    } catch (e: RuntimeException) {
        Log.w(TAG, "Failed closing partial PdfRenderer", e)
    }
    try {
        descriptor?.close()
    } catch (e: IOException) {
        Log.w(TAG, "Failed closing partial ParcelFileDescriptor", e)
    }
    if (tempFile != null && tempFile.exists() && !tempFile.delete()) {
        Log.w(TAG, "Failed removing temp PDF file after open failure")
    }
}
