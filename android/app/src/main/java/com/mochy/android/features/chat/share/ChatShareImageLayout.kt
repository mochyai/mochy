package com.mochy.android.features.chat.share

import android.graphics.RectF
import android.graphics.Typeface
import android.text.Layout
import android.text.StaticLayout
import android.text.TextPaint
import androidx.compose.ui.graphics.toArgb
import com.mochy.android.designsystem.tokens.MochyTokens
import com.mochy.android.designsystem.tokens.MochyTypography
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.MessageRole
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt

internal data class MeasuredMessageBlock(
    val isUser: Boolean,
    val topPx: Float,
    val bottomPx: Float,
    val senderLayout: StaticLayout?,
    val senderX: Float,
    val senderY: Float,
    val bubbleRect: RectF,
    val bodyLayout: StaticLayout,
    val textX: Float,
    val textY: Float,
)

internal data class MeasuredShareScene(
    val widthPx: Int,
    val totalHeightPx: Int,
    val scaleDensity: Float,
    val outerPadPx: Float,
    val contentLeftPx: Float,
    val cardRadiusPx: Float,
    val bubbleRadiusPx: Float,
    val headerTitleTopPx: Float,
    val headerMetaTopPx: Float,
    val headerDividerYPx: Float,
    val headerBottomPx: Float,
    val titleLayout: StaticLayout,
    val metaLayout: StaticLayout,
    val blocks: List<MeasuredMessageBlock>,
    val footerTopPx: Float,
    val footerLayout: StaticLayout,
)

/**
 * Pure Android `StaticLayout` measurement pass for [ChatShareLongImageRenderer].
 * All pixel text sizes derive from `MochyTypography.Default.*.fontSize.value * scaleDensity`,
 * and all colors derive from `tokens.*.toArgb()`.
 */
internal object ChatShareImageLayout {
    private val headerDateFormat: DateTimeFormatter =
        DateTimeFormatter.ofPattern("yyyy/MM/dd HH:mm").withZone(ZoneId.systemDefault())

    fun measureScene(
        title: String,
        messages: List<ChatMessage>,
        tokens: MochyTokens,
        logicalWidthDp: Float,
        scaleDensity: Float,
        generatedAtMs: Long,
        minWidthPx: Int,
        maxWidthPx: Int,
    ): MeasuredShareScene {
        val d = scaleDensity
        val typography = MochyTypography.Default
        val widthPx = (logicalWidthDp * d).roundToInt().coerceIn(minWidthPx, maxWidthPx)
        val outerPad = 14f * d
        val innerPad = 16f * d
        val contentLeft = outerPad + innerPad
        val contentWidth = (widthPx - contentLeft * 2f).roundToInt().coerceAtLeast(120)

        val titlePaint = makeTextPaint(typography.heading.fontSize.value * d, tokens.ink.toArgb(), Typeface.DEFAULT_BOLD)
        val metaPaint = makeTextPaint(typography.caption.fontSize.value * d, tokens.ink3.toArgb(), Typeface.DEFAULT)
        val senderPaint = makeTextPaint(typography.captionMedium.fontSize.value * d, tokens.inkSoft.toArgb(), Typeface.DEFAULT_BOLD)
        val bodyPaint = makeTextPaint(typography.body.fontSize.value * d, tokens.ink.toArgb(), Typeface.DEFAULT)

        val titleLayout = buildStaticLayout(title, titlePaint, contentWidth)
        val headerMetaText = "${messages.size} 条消息 · ${headerDateFormat.format(Instant.ofEpochMilli(generatedAtMs))}"
        val metaLayout = buildStaticLayout(headerMetaText, metaPaint, contentWidth)

        val headerTitleTop = outerPad + innerPad
        val headerMetaTop = headerTitleTop + titleLayout.height + 4f * d
        val headerDividerY = headerMetaTop + metaLayout.height + 12f * d
        var cursorY = headerDividerY + 14f * d

        val bubblePadX = 14f * d
        val bubblePadY = 10f * d
        val maxBubbleWidth = (contentWidth * 0.86f).roundToInt().coerceAtLeast(100)
        val maxTextWidth = (maxBubbleWidth - bubblePadX * 2f).roundToInt().coerceAtLeast(80)

        val blocks = ArrayList<MeasuredMessageBlock>(messages.size)
        for (msg in messages) {
            val isUser = msg.role == MessageRole.USER
            val senderName = if (isUser) {
                "我"
            } else {
                msg.agentName?.takeIf { it.isNotBlank() }
                    ?: msg.modelName?.takeIf { it.isNotBlank() }
                    ?: msg.modelId?.takeIf { it.isNotBlank() }
                    ?: "助手"
            }
            val senderLayout = buildStaticLayout(senderName, senderPaint, maxBubbleWidth)
            val renderedBody = formatMessageForShare(msg)
            val bodyLayout = buildStaticLayout(renderedBody, bodyPaint, maxTextWidth)

            val naturalLineWidth = (0 until bodyLayout.lineCount).maxOfOrNull { bodyLayout.getLineWidth(it) } ?: 0f
            val bubbleW = min(maxBubbleWidth.toFloat(), max(naturalLineWidth + bubblePadX * 2f, 64f * d))
            val bubbleH = bodyLayout.height + bubblePadY * 2f

            val blockTop = cursorY
            val senderY = blockTop
            val bubbleTop = senderY + senderLayout.height + 4f * d
            val bubbleLeft = if (isUser) (widthPx - contentLeft - bubbleW) else contentLeft
            val senderX = if (isUser) (widthPx - contentLeft - senderLayout.getLineWidth(0)) else contentLeft

            blocks += MeasuredMessageBlock(
                isUser = isUser,
                topPx = blockTop,
                bottomPx = bubbleTop + bubbleH,
                senderLayout = senderLayout,
                senderX = senderX.coerceAtLeast(contentLeft),
                senderY = senderY,
                bubbleRect = RectF(bubbleLeft, bubbleTop, bubbleLeft + bubbleW, bubbleTop + bubbleH),
                bodyLayout = bodyLayout,
                textX = bubbleLeft + bubblePadX,
                textY = bubbleTop + bubblePadY,
            )
            cursorY = bubbleTop + bubbleH + 12f * d
        }

        val footerTop = cursorY + 4f * d
        val footerLayout = buildStaticLayout("由 Mochy 生成", metaPaint, contentWidth)
        val totalHeightPx = (footerTop + footerLayout.height + innerPad + outerPad).roundToInt()

        return MeasuredShareScene(
            widthPx = widthPx,
            totalHeightPx = totalHeightPx,
            scaleDensity = d,
            outerPadPx = outerPad,
            contentLeftPx = contentLeft,
            cardRadiusPx = 16f * d,
            bubbleRadiusPx = 12f * d,
            headerTitleTopPx = headerTitleTop,
            headerMetaTopPx = headerMetaTop,
            headerDividerYPx = headerDividerY,
            headerBottomPx = headerDividerY + 2f * d,
            titleLayout = titleLayout,
            metaLayout = metaLayout,
            blocks = blocks,
            footerTopPx = footerTop,
            footerLayout = footerLayout,
        )
    }

    private fun formatMessageForShare(message: ChatMessage): String {
        val segments = mutableListOf<String>()
        val text = message.plainText.trim()
        if (text.isNotEmpty()) segments += text
        val toolCount = message.toolCalls.size
        if (toolCount > 0) {
            val names = message.toolCalls.map { it.toolName }.distinct().take(3).joinToString("、")
            segments += "[工具调用 $toolCount 次：$names]"
        }
        val imageCount = message.parts.count { it is MessagePart.ImageAttachment }
        if (imageCount > 0) segments += "[图片 × $imageCount]"
        val fileCount = message.parts.count { it is MessagePart.FileReference }
        if (fileCount > 0) segments += "[文件 × $fileCount]"
        return segments.joinToString("\n").ifBlank { "（空消息）" }
    }

    private fun makeTextPaint(textSizePx: Float, argbColor: Int, typeface: Typeface): TextPaint =
        TextPaint(TextPaint.ANTI_ALIAS_FLAG).apply {
            color = argbColor
            textSize = textSizePx
            this.typeface = typeface
        }

    private fun buildStaticLayout(text: String, paint: TextPaint, maxWidthPx: Int): StaticLayout =
        StaticLayout.Builder.obtain(text, 0, text.length, paint, maxWidthPx.coerceAtLeast(1))
            .setAlignment(Layout.Alignment.ALIGN_NORMAL)
            .setLineSpacing(0f, 1.25f)
            .setIncludePad(false)
            .build()
}
