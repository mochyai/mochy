package com.mochy.android.features.chat.transcript

import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.absolutePadding
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBars
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.symbols.MochyEmptyWatermark
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.layout.AdaptiveViewportTier
import com.mochy.android.domain.session.WorkMode
import kotlin.math.max
import kotlin.math.min

/**
 * IME-invariant empty conversation poster positioned outside the `24.dp` bottom dissolve mask
 * (`ANDROID-NATIVE-R2-06`).
 *
 * Strictly ignores `WindowInsets.ime` so the greeting heading and bottom-right `-12°`
 * [MochyEmptyWatermark] remain completely stationary while the soft keyboard rises or dismisses.
 */
@Composable
fun EmptyChatPoster(
    workMode: WorkMode,
    isLoadingHistory: Boolean,
    modifier: Modifier = Modifier,
    restingComposerHeight: Dp = 112.dp,
    highContrastEnabled: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val adaptiveMetrics = LocalMochyAdaptiveMetrics.current
    val density = LocalDensity.current
    val statusBarTop = WindowInsets.statusBars.asPaddingValues().calculateTopPadding()
    var originWindowXdp by remember { mutableFloatStateOf(0f) }
    var originWindowYdp by remember { mutableFloatStateOf(0f) }

    BoxWithConstraints(
        modifier = modifier
            .fillMaxSize()
            .onGloballyPositioned { coords ->
                val pos = coords.positionInWindow()
                with(density) {
                    val xDp = pos.x.toDp().value
                    val yDp = pos.y.toDp().value
                    if (xDp != originWindowXdp) originWindowXdp = xDp
                    if (yDp != originWindowYdp) originWindowYdp = yDp
                }
            }
            .clipToBounds(),
    ) {
        if (isLoadingHistory) {
            HistoryLoadingArc(
                reducedMotion = reducedMotion,
                modifier = Modifier.align(Alignment.Center),
            )
            return@BoxWithConstraints
        }

        val containerWidthDp = maxWidth.value
        val imeBottomDp = with(density) { WindowInsets.ime.getBottom(density).toDp().value }
        val navBottomDp = with(density) { WindowInsets.navigationBars.getBottom(density).toDp().value }
        val imeDeltaDp = (imeBottomDp - navBottomDp).coerceAtLeast(0f)
        // Reconstruct non-IME resting container height so opening the keyboard never shrinks the
        // layout tier or pushes the greeting title up into the floating header islands.
        val restingContainerHeightDp = maxHeight.value + imeDeltaDp
        val nonImeComposerHeightDp = (restingComposerHeight.value - imeDeltaDp).coerceAtLeast(72f)
        val baseHorizontalPaddingDp = when {
            adaptiveMetrics.isUltraNarrowCompact -> 16f
            !adaptiveMetrics.isRegularShell -> 24f
            adaptiveMetrics.tier == AdaptiveViewportTier.REGULAR_MEDIUM -> 32f
            else -> max(0f, (containerWidthDp - 1488f) * 0.5f) + 40f
        }
        val containerLeftInRootDp = originWindowXdp - adaptiveMetrics.windowOriginXDp
        val (textLeftPaddingDp, textRightPaddingDp) = adaptiveMetrics.resolveVerticalHingeAvoidancePadding(
            containerLeftInWindowDp = containerLeftInRootDp,
            containerRightInWindowDp = containerLeftInRootDp + containerWidthDp,
            includeSeparating = true,
            basePadDp = baseHorizontalPaddingDp,
        )
        val isShortLandscape = adaptiveMetrics.isShortLandscapeCompact || restingContainerHeightDp < 480f
        val topAnchor = resolveEmptyPosterTopAnchorDp(
            statusBarTopDp = statusBarTop.value,
            containerHeightDp = restingContainerHeightDp,
            isShortLandscape = isShortLandscape,
            localFoldTopDp = if (adaptiveMetrics.isTabletopHalfOpened) {
                adaptiveMetrics.foldTopInLocalDp(originWindowYdp)
            } else {
                null
            },
        ).dp
        val baseMarkSizeDp = when {
            isShortLandscape -> min(160f, max(112f, restingContainerHeightDp * 0.40f))
            adaptiveMetrics.isUltraNarrowCompact -> min(200f, max(144f, containerWidthDp * 0.54f))
            else -> min(
                max(230f, min(340f, containerWidthDp * 0.50f)),
                max(180f, restingContainerHeightDp * 0.40f),
            )
        }
        val markSizeDp = if (adaptiveMetrics.isTabletopHalfOpened && adaptiveMetrics.tabletopSplitBottomDp != null) {
            min(baseMarkSizeDp, max(120f, adaptiveMetrics.tabletopSplitBottomDp * 0.55f))
        } else {
            baseMarkSizeDp
        }
        val rightBleed = if (adaptiveMetrics.tier != AdaptiveViewportTier.REGULAR_EXPANDED) {
            28.dp
        } else {
            max(0f, (containerWidthDp - 1488f) * 0.5f - 36f).dp
        }
        val restingBottomOffsetDp = (nonImeComposerHeightDp - 40f - markSizeDp * 0.10f).coerceAtLeast(8f)
        // Compensate downward by imeDeltaDp so the watermark stays pinned at its resting screen Y
        // behind the rising keyboard instead of sliding upward into the headline.
        val watermarkOffsetY = (imeDeltaDp - restingBottomOffsetDp).dp

        MochyEmptyWatermark(
            tint = tokens.watermark,
            size = markSizeDp.dp,
            rotationDegrees = -12f,
            strokeScale = 0.65f,
            isAgentMode = workMode == WorkMode.AGENT,
            highContrastEnabled = highContrastEnabled,
            modifier = Modifier
                .align(Alignment.BottomEnd)
                .offset(x = rightBleed, y = watermarkOffsetY),
        )

        val (headingText, subtitleText) = when (workMode) {
            WorkMode.AGENT -> "有什么想完成的？" to "直接开始，需要时再调整能力。"
            WorkMode.CHAT -> "和当前模型聊聊" to "只对话，不调用工具。"
        }

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .absolutePadding(left = textLeftPaddingDp.dp, right = textRightPaddingDp.dp)
                .padding(top = topAnchor),
            verticalArrangement = Arrangement.spacedBy(if (isShortLandscape) 6.dp else 12.dp),
        ) {
            MochyText(
                text = headingText,
                style = typography.displayPoster(
                    if (adaptiveMetrics.isUltraNarrowCompact) min(containerWidthDp, 320f) else containerWidthDp,
                ),
                color = tokens.ink,
            )
            MochyText(
                text = subtitleText,
                style = typography.heading,
                color = tokens.ink2,
            )
        }
    }
}

private const val EMPTY_POSTER_MIN_HEADER_CLEARANCE_DP = 56f

private fun resolveEmptyPosterTopAnchorDp(
    statusBarTopDp: Float,
    containerHeightDp: Float,
    isShortLandscape: Boolean,
    localFoldTopDp: Float?,
): Float {
    val minHeaderClearTop = statusBarTopDp + EMPTY_POSTER_MIN_HEADER_CLEARANCE_DP
    if (localFoldTopDp != null) {
        val maxTop = (localFoldTopDp - 116f).coerceAtLeast(minHeaderClearTop)
        return max(minHeaderClearTop, localFoldTopDp * 0.24f).coerceAtMost(maxTop)
    }
    if (isShortLandscape) {
        val maxTop = (containerHeightDp - 120f).coerceAtLeast(minHeaderClearTop)
        return max(minHeaderClearTop, containerHeightDp * 0.14f).coerceAtMost(maxTop)
    }
    return max(statusBarTopDp + 94f, containerHeightDp * 0.28f)
}

@Composable
private fun HistoryLoadingArc(
    reducedMotion: Boolean,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val sweepAngle = if (reducedMotion) {
        -45f
    } else {
        val infinite = rememberInfiniteTransition(label = "empty_history_loader")
        val angle by infinite.animateFloat(
            initialValue = 0f,
            targetValue = 360f,
            animationSpec = infiniteRepeatable(
                animation = tween(durationMillis = 850, easing = LinearEasing),
                repeatMode = RepeatMode.Restart,
            ),
            label = "empty_history_loader_angle",
        )
        angle
    }

    Canvas(
        modifier = modifier
            .size(24.dp)
            .semantics { contentDescription = "正在加载会话历史" },
    ) {
        val strokePx = 1.75.dp.toPx()
        val inset = strokePx * 0.5f
        val arcSize = Size(size.width - strokePx, size.height - strokePx)
        drawArc(
            color = tokens.ink3.copy(alpha = 0.20f),
            startAngle = 0f,
            sweepAngle = 360f,
            useCenter = false,
            topLeft = Offset(inset, inset),
            size = arcSize,
            style = Stroke(width = strokePx),
        )
        drawArc(
            color = tokens.ink3,
            startAngle = sweepAngle,
            sweepAngle = 110f,
            useCenter = false,
            topLeft = Offset(inset, inset),
            size = arcSize,
            style = Stroke(width = strokePx, cap = StrokeCap.Round),
        )
    }
}
