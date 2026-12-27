package com.mochy.android.features.chat.share

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Canvas
import android.graphics.Paint
import android.graphics.RectF
import android.util.Log
import androidx.compose.ui.graphics.toArgb
import com.mochy.android.designsystem.tokens.AccentSelection
import com.mochy.android.domain.session.LightStyle
import com.mochy.android.designsystem.tokens.MochyPalette
import com.mochy.android.designsystem.tokens.MochyTokens
import com.mochy.android.domain.chat.ChatMessage
import java.io.ByteArrayOutputStream
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import kotlin.math.ceil
import kotlin.math.max
import kotlin.math.min
import kotlin.math.sqrt
import kotlinx.coroutines.CancellationException

/**
 * Input configuration for [ChatShareLongImageRenderer].
 */
data class ShareImageRenderRequest(
    val title: String,
    val messages: List<ChatMessage>,
    val isDark: Boolean,
    val accentSelection: AccentSelection,
    val lightStyle: LightStyle = LightStyle.CLEAR,
    val showShadow: Boolean = true,
    val logicalWidthDp: Float = 390f,
    val density: Float = 3.0f,
    val generatedAtMs: Long = System.currentTimeMillis(),
)

/**
 * Rendered JPEG artifact produced by [ChatShareLongImageRenderer].
 */
data class ShareImageRenderResult(
    val jpegBytes: ByteArray,
    val widthPx: Int,
    val heightPx: Int,
    val suggestedFileName: String,
)

/**
 * Software-safe `2048px`-tiled `Bitmap.Config.ARGB_8888` offscreen Android `Canvas` renderer
 * generating Mochy-themed light/dark long JPEGs (`quality = 95`, zero GPU `GL_MAX_TEXTURE_SIZE`
 * crash, `SHR-03`, `ANDROID-NATIVE-R2-07`).
 */
object ChatShareLongImageRenderer {
    private const val TAG = "ChatShareLongImage"
    const val TILE_HEIGHT_PX: Int = 2048
    const val JPEG_QUALITY: Int = 95
    private const val MAX_EXPORT_WIDTH_PX: Int = 1440
    private const val MAX_EXPORT_HEIGHT_PX: Int = 24_000
    private const val MIN_EXPORT_WIDTH_PX: Int = 360
    private const val BYTES_PER_PIXEL_ARGB8888: Long = 4L
    private const val MIN_MEMORY_BUDGET_BYTES: Long = 24L * 1024L * 1024L
    private const val MAX_MEMORY_BUDGET_BYTES: Long = 48L * 1024L * 1024L

    private val fileTimestampFormat: DateTimeFormatter =
        DateTimeFormatter.ofPattern("yyyyMMdd-HHmmss").withZone(ZoneId.systemDefault())

    fun render(request: ShareImageRenderRequest): Result<ShareImageRenderResult> {
        val visibleMessages = request.messages.filterNot { it.hidden }
        if (visibleMessages.isEmpty()) {
            return Result.failure(IllegalArgumentException("No messages selected for share export"))
        }

        val tokens = MochyPalette.derive(
            selection = request.accentSelection,
            isDark = request.isDark,
            lightStyle = request.lightStyle,
            showShadow = request.showShadow,
        )

        return try {
            val logicalW = request.logicalWidthDp.coerceAtLeast(320f)
            val baseDensity = request.density.coerceIn(1.5f, 3.0f)
            val widthCappedDensity = min(baseDensity, MAX_EXPORT_WIDTH_PX.toFloat() / logicalW)
            val safeTitle = request.title.ifBlank { "Mochy 对话" }

            val budgetBytes = resolveBitmapBudgetBytes()
            val maxHeightForInitialWidth = computeMaxExportHeightPx(
                widthPx = (logicalW * widthCappedDensity).toInt().coerceIn(MIN_EXPORT_WIDTH_PX, MAX_EXPORT_WIDTH_PX),
                memoryBudgetBytes = budgetBytes,
            )

            var measured = ChatShareImageLayout.measureScene(
                title = safeTitle,
                messages = visibleMessages,
                tokens = tokens,
                logicalWidthDp = logicalW,
                scaleDensity = widthCappedDensity,
                generatedAtMs = request.generatedAtMs,
                minWidthPx = MIN_EXPORT_WIDTH_PX,
                maxWidthPx = MAX_EXPORT_WIDTH_PX,
            )

            val initialBudgetHeight = computeMaxExportHeightPx(measured.widthPx, budgetBytes)
            val targetMaxHeight = min(maxHeightForInitialWidth, initialBudgetHeight)
            val initialBytes = measured.widthPx.toLong() * measured.totalHeightPx.toLong() * BYTES_PER_PIXEL_ARGB8888
            if (measured.totalHeightPx > targetMaxHeight || initialBytes > budgetBytes) {
                val areaFactor = sqrt(budgetBytes.toDouble() / initialBytes.coerceAtLeast(1L).toDouble()).toFloat()
                val heightFactor = targetMaxHeight.toFloat() / measured.totalHeightPx.coerceAtLeast(1).toFloat()
                val scaledDensity = (widthCappedDensity * min(areaFactor, heightFactor)).coerceAtLeast(1.0f)
                measured = ChatShareImageLayout.measureScene(
                    title = safeTitle,
                    messages = visibleMessages,
                    tokens = tokens,
                    logicalWidthDp = logicalW,
                    scaleDensity = scaledDensity,
                    generatedAtMs = request.generatedAtMs,
                    minWidthPx = MIN_EXPORT_WIDTH_PX,
                    maxWidthPx = MAX_EXPORT_WIDTH_PX,
                )
            }

            val widthPx = measured.widthPx.coerceIn(MIN_EXPORT_WIDTH_PX, MAX_EXPORT_WIDTH_PX)
            val maxSafeHeightPx = computeMaxExportHeightPx(widthPx, budgetBytes)
            val totalHeightPx = measured.totalHeightPx.coerceIn(120, maxSafeHeightPx)
            val jpegBytes = rasterizeTiledToJpeg(measured, tokens, widthPx, totalHeightPx)
            val fileName = "mochy-share-${fileTimestampFormat.format(Instant.ofEpochMilli(request.generatedAtMs))}.jpg"

            Result.success(
                ShareImageRenderResult(
                    jpegBytes = jpegBytes,
                    widthPx = widthPx,
                    heightPx = totalHeightPx,
                    suggestedFileName = fileName,
                ),
            )
        } catch (e: OutOfMemoryError) {
            Log.w(TAG, "Out of memory while rendering share long image", e)
            Result.failure(e)
        } catch (e: RuntimeException) {
            Log.w(TAG, "Runtime error while rendering share long image", e)
            Result.failure(e)
        }
    }

    /**
     * Decodes a GPU-safe preview [Bitmap] sampled down so neither width nor height exceeds
     * [maxDimensionPx], preventing hardware texture limit exceptions inside the preview sheet.
     */
    fun decodePreviewBitmap(jpegBytes: ByteArray, maxDimensionPx: Int = TILE_HEIGHT_PX): Bitmap? {
        return try {
            val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
            BitmapFactory.decodeByteArray(jpegBytes, 0, jpegBytes.size, bounds)
            val srcW = bounds.outWidth
            val srcH = bounds.outHeight
            if (srcW <= 0 || srcH <= 0) return null
            var sample = 1
            while (max(srcW / sample, srcH / sample) > maxDimensionPx) {
                sample *= 2
            }
            val decodeOpts = BitmapFactory.Options().apply {
                inSampleSize = sample
                inPreferredConfig = Bitmap.Config.ARGB_8888
            }
            BitmapFactory.decodeByteArray(jpegBytes, 0, jpegBytes.size, decodeOpts)
        } catch (e: CancellationException) {
            throw e
        } catch (e: OutOfMemoryError) {
            Log.w(TAG, "Out of memory decoding preview bitmap", e)
            null
        } catch (e: RuntimeException) {
            Log.w(TAG, "Failed decoding preview bitmap", e)
            null
        }
    }

    private fun resolveBitmapBudgetBytes(): Long =
        (Runtime.getRuntime().maxMemory() / 4L)
            .coerceIn(MIN_MEMORY_BUDGET_BYTES, MAX_MEMORY_BUDGET_BYTES)

    private fun computeMaxExportHeightPx(widthPx: Int, memoryBudgetBytes: Long): Int {
        val safeWidth = widthPx.coerceAtLeast(1).toLong()
        val budgetHeight = (memoryBudgetBytes / (safeWidth * BYTES_PER_PIXEL_ARGB8888)).coerceAtLeast(120L)
        return min(MAX_EXPORT_HEIGHT_PX.toLong(), budgetHeight).toInt()
    }

    private fun rasterizeTiledToJpeg(
        scene: MeasuredShareScene,
        tokens: MochyTokens,
        widthPx: Int,
        totalHeightPx: Int,
    ): ByteArray {
        val finalBitmap = Bitmap.createBitmap(widthPx, totalHeightPx, Bitmap.Config.ARGB_8888)
        try {
            val finalCanvas = Canvas(finalBitmap)
            val tileCount = ceil(totalHeightPx.toDouble() / TILE_HEIGHT_PX.toDouble()).toInt().coerceAtLeast(1)
            if (tileCount == 1) {
                drawSceneSlice(
                    canvas = finalCanvas,
                    scene = scene,
                    tokens = tokens,
                    sliceTop = 0f,
                    sliceBottom = totalHeightPx.toFloat(),
                )
            } else {
                for (tileIdx in 0 until tileCount) {
                    val tileTop = tileIdx * TILE_HEIGHT_PX
                    val tileHeight = min(TILE_HEIGHT_PX, totalHeightPx - tileTop)
                    if (tileHeight <= 0) break
                    val tileBitmap = Bitmap.createBitmap(widthPx, tileHeight, Bitmap.Config.ARGB_8888)
                    try {
                        val tileCanvas = Canvas(tileBitmap)
                        tileCanvas.save()
                        tileCanvas.translate(0f, -tileTop.toFloat())
                        drawSceneSlice(
                            canvas = tileCanvas,
                            scene = scene,
                            tokens = tokens,
                            sliceTop = tileTop.toFloat(),
                            sliceBottom = (tileTop + tileHeight).toFloat(),
                        )
                        tileCanvas.restore()
                        finalCanvas.drawBitmap(tileBitmap, 0f, tileTop.toFloat(), null)
                    } finally {
                        tileBitmap.recycle()
                    }
                }
            }

            val output = ByteArrayOutputStream()
            val ok = finalBitmap.compress(Bitmap.CompressFormat.JPEG, JPEG_QUALITY, output)
            if (!ok) {
                throw IllegalStateException("Bitmap.compress failed for JPEG export")
            }
            return output.toByteArray()
        } finally {
            finalBitmap.recycle()
        }
    }

    private fun drawSceneSlice(
        canvas: Canvas,
        scene: MeasuredShareScene,
        tokens: MochyTokens,
        sliceTop: Float,
        sliceBottom: Float,
    ) {
        val fillPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply { style = Paint.Style.FILL }
        val strokePaint = Paint(Paint.ANTI_ALIAS_FLAG).apply { style = Paint.Style.STROKE }

        fillPaint.color = tokens.muted.toArgb()
        canvas.drawRect(0f, sliceTop, scene.widthPx.toFloat(), sliceBottom, fillPaint)

        val outerPad = scene.outerPadPx
        fillPaint.color = tokens.canvas.toArgb()
        canvas.drawRoundRect(
            RectF(outerPad, outerPad, scene.widthPx - outerPad, scene.totalHeightPx - outerPad),
            scene.cardRadiusPx,
            scene.cardRadiusPx,
            fillPaint,
        )

        if (scene.headerBottomPx >= sliceTop && outerPad <= sliceBottom) {
            canvas.save()
            canvas.translate(scene.contentLeftPx, scene.headerTitleTopPx)
            scene.titleLayout.draw(canvas)
            canvas.restore()

            canvas.save()
            canvas.translate(scene.contentLeftPx, scene.headerMetaTopPx)
            scene.metaLayout.draw(canvas)
            canvas.restore()

            strokePaint.color = tokens.edge.toArgb()
            strokePaint.strokeWidth = max(1f, scene.scaleDensity)
            canvas.drawLine(
                scene.contentLeftPx,
                scene.headerDividerYPx,
                scene.widthPx - scene.contentLeftPx,
                scene.headerDividerYPx,
                strokePaint,
            )
        }

        for (block in scene.blocks) {
            if (block.bottomPx < sliceTop || block.topPx > sliceBottom) continue
            if (block.senderLayout != null) {
                canvas.save()
                canvas.translate(block.senderX, block.senderY)
                block.senderLayout.draw(canvas)
                canvas.restore()
            }
            fillPaint.color = if (block.isUser) tokens.bubbleUser.toArgb() else tokens.bubbleAssistant.toArgb()
            canvas.drawRoundRect(block.bubbleRect, scene.bubbleRadiusPx, scene.bubbleRadiusPx, fillPaint)
            canvas.save()
            canvas.translate(block.textX, block.textY)
            block.bodyLayout.draw(canvas)
            canvas.restore()
        }

        if (scene.footerTopPx <= sliceBottom && scene.totalHeightPx >= sliceTop) {
            canvas.save()
            canvas.translate(scene.contentLeftPx, scene.footerTopPx)
            scene.footerLayout.draw(canvas)
            canvas.restore()
        }
    }
}
