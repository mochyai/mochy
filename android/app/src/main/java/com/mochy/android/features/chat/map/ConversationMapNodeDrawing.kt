package com.mochy.android.features.chat.map

import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Fill
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.withTransform
import androidx.compose.ui.text.TextMeasurer
import androidx.compose.ui.text.drawText
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Constraints
import com.mochy.android.designsystem.tokens.MochyTokens
import com.mochy.android.designsystem.tokens.MochyTypography
import com.mochy.android.domain.chat.ConversationTreeNode
import com.mochy.android.domain.chat.LiveRunNodeStatus
import com.mochy.android.domain.chat.MapWorkStatus
import com.mochy.android.domain.chat.MessageRole
import kotlin.math.floor
import kotlin.math.roundToInt

private const val DOT_GRID_STEP_DP = 20f
private const val DOT_RADIUS_DP = 0.8f

internal fun DrawScope.drawMapDotGrid(
    cameraX: Float,
    cameraY: Float,
    zoom: Float,
    densityPx: Float,
    dotColor: Color,
) {
    val stepPx = DOT_GRID_STEP_DP * zoom * densityPx
    if (stepPx < 6f) return
    val dotRadiusPx = (DOT_RADIUS_DP * zoom * densityPx).coerceIn(0.8f, 3.2f)
    val originX = cameraX * densityPx
    val originY = cameraY * densityPx
    val startX = originX - floor(originX / stepPx) * stepPx
    val startY = originY - floor(originY / stepPx) * stepPx

    var y = startY
    while (y <= size.height) {
        var x = startX
        while (x <= size.width) {
            drawCircle(color = dotColor, radius = dotRadiusPx, center = Offset(x, y))
            x += stepPx
        }
        y += stepPx
    }
}

internal fun DrawScope.drawMapNodeCard(
    node: ConversationTreeNode,
    screenRect: Rect,
    stackLayers: Int,
    isSelected: Boolean,
    isLeaf: Boolean,
    isActiveBranch: Boolean,
    scale: Float,
    pointerRockDeg: Float,
    tokens: MochyTokens,
    typography: MochyTypography,
    textMeasurer: TextMeasurer,
) {
    val isUser = node.role == MessageRole.USER
    val isWork = node.work != null
    val cardPath = ConversationMapGeometry.buildStackedCardUnionPath(
        frontRect = screenRect,
        stackLayers = stackLayers,
        isUser = isUser,
        isWork = isWork,
        scale = scale,
    )

    val baseFill = if (isUser) tokens.bubbleUser else tokens.bubbleAssistant
    val resolvedFill = if (stackLayers > 0) {
        baseFill.copy(alpha = (baseFill.alpha + 0.20f).coerceAtMost(1f))
    } else {
        baseFill
    }

    drawPath(path = cardPath, color = resolvedFill, style = Fill)

    if (isSelected) {
        drawPath(
            path = cardPath,
            color = tokens.accentInk.copy(alpha = 0.72f),
            style = Stroke(width = (1.5f * scale).coerceAtLeast(1.5f)),
        )
    } else if (stackLayers > 0) {
        drawPath(
            path = cardPath,
            color = tokens.edge,
            style = Stroke(width = (1f * scale).coerceAtLeast(1f)),
        )
    }

    val padX = (if (isWork) 14f else 10f) * scale
    val padY = (if (isWork) 10f else 8f) * scale
    val innerWidth = (screenRect.width - padX * 2f).roundToInt().coerceAtLeast(1)
    val innerHeight = (screenRect.height - padY * 2f).roundToInt().coerceAtLeast(1)

    val headerLabel = when {
        node.live != null -> node.live.status.chineseLabel
        node.work != null -> when (node.work.status) {
            MapWorkStatus.RUNNING -> "进行中"
            MapWorkStatus.DONE -> "已完成"
            MapWorkStatus.ERROR -> "有异常记录"
        }
        stackLayers > 0 -> "${node.coalescedToolCount} 项工具调用"
        isUser -> "用户"
        else -> "助手"
    }
    val headerColor = when {
        node.live?.status == LiveRunNodeStatus.RUNNING || node.work?.status == MapWorkStatus.RUNNING -> tokens.runInk
        node.live?.status == LiveRunNodeStatus.FAILED -> tokens.dangerInk
        node.work?.status == MapWorkStatus.ERROR -> tokens.warnInk
        node.work?.status == MapWorkStatus.DONE -> tokens.okInk
        else -> tokens.ink2
    }

    val headerLayout = textMeasurer.measure(
        text = headerLabel,
        style = typography.metaMedium.copy(color = headerColor),
        maxLines = 1,
        overflow = TextOverflow.Ellipsis,
        constraints = Constraints(maxWidth = innerWidth),
    )
    drawText(
        textLayoutResult = headerLayout,
        topLeft = Offset(screenRect.left + padX, screenRect.top + padY),
    )

    val bodyText = when {
        node.live != null && node.live.liveText.isNotBlank() -> node.live.liveText.takeLast(160)
        node.summary.isNotBlank() -> node.summary
        node.work != null -> "${node.work.messageCount} 条消息"
        else -> if (isUser) "用户输入" else "助手回复"
    }
    val bodyTop = screenRect.top + padY + headerLayout.size.height + 4f * scale
    val bodyAvailH = (screenRect.bottom - padY - bodyTop).roundToInt()
    if (bodyAvailH > 12) {
        val bodyLayout = textMeasurer.measure(
            text = bodyText,
            style = typography.caption.copy(color = tokens.ink),
            maxLines = if (isWork) 3 else 2,
            overflow = TextOverflow.Ellipsis,
            constraints = Constraints(maxWidth = innerWidth, maxHeight = bodyAvailH.coerceAtMost(innerHeight)),
        )
        drawText(textLayoutResult = bodyLayout, topLeft = Offset(screenRect.left + padX, bodyTop))
    }

    val isRunningLive = node.live?.status == LiveRunNodeStatus.RUNNING ||
        node.work?.status == MapWorkStatus.RUNNING
    if (isRunningLive) {
        drawRockingPenPointer(
            tip = Offset(screenRect.right - 18f * scale, screenRect.bottom - 14f * scale),
            scale = scale,
            rockDeg = pointerRockDeg,
            accentColor = tokens.runInk,
            dotColor = tokens.onRun,
        )
    }

    if (isLeaf && !node.branchName.isNullOrBlank()) {
        val labelColor = if (isActiveBranch) tokens.accentInk else tokens.ink2
        val leafLayout = textMeasurer.measure(
            text = node.branchName,
            style = typography.captionMedium.copy(color = labelColor),
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            constraints = Constraints(maxWidth = screenRect.width.roundToInt().coerceAtLeast(1)),
        )
        val labelX = screenRect.center.x - leafLayout.size.width * 0.5f
        val labelY = screenRect.bottom + 8f * scale
        drawText(textLayoutResult = leafLayout, topLeft = Offset(labelX, labelY))
    }
}

private fun DrawScope.drawRockingPenPointer(
    tip: Offset,
    scale: Float,
    rockDeg: Float,
    accentColor: Color,
    dotColor: Color,
) {
    // Rocking accent arrow pivoted at its tip (0,0) (`MAP-05`, 900ms cycle).
    withTransform({
        translate(left = tip.x, top = tip.y)
        rotate(degrees = rockDeg, pivot = Offset.Zero)
    }) {
        val arrow = Path().apply {
            moveTo(0f, 0f)
            lineTo(14f * scale, 5f * scale)
            lineTo(8f * scale, 8f * scale)
            lineTo(5f * scale, 14f * scale)
            close()
        }
        drawPath(path = arrow, color = accentColor, style = Fill)
        drawPath(
            path = arrow,
            color = accentColor,
            style = Stroke(width = 1.2f * scale, join = StrokeJoin.Round),
        )
    }

    // Stationary dual-dot pill tag offset at (+12dp, +11dp) from tip.
    val pillTopLeft = Offset(tip.x + 12f * scale, tip.y + 11f * scale)
    val pillW = 28f * scale
    val pillH = 14f * scale
    drawRoundRect(
        color = accentColor,
        topLeft = pillTopLeft,
        size = Size(pillW, pillH),
        cornerRadius = CornerRadius(pillH * 0.5f, pillH * 0.5f),
    )
    drawCircle(
        color = dotColor,
        radius = 2f * scale,
        center = Offset(pillTopLeft.x + pillW * 0.36f, pillTopLeft.y + pillH * 0.5f),
    )
    drawCircle(
        color = dotColor,
        radius = 2f * scale,
        center = Offset(pillTopLeft.x + pillW * 0.64f, pillTopLeft.y + pillH * 0.5f),
    )
}
