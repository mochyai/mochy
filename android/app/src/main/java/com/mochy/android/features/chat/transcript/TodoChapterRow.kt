package com.mochy.android.features.chat.transcript

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.ToolStatusTick
import com.mochy.android.designsystem.components.ToolTickState
import com.mochy.android.designsystem.components.ToolTickVariant
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyAnimatedCheckIcon
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.TodoChapterState
import com.mochy.android.domain.chat.TodoChapterVisualStatus
import com.mochy.android.domain.chat.TodoItem
import com.mochy.android.domain.chat.TodoStatus
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import kotlinx.coroutines.delay

/**
 * Sticky / collapsible Plan HUD row displaying completed, in-progress, and pending plan steps,
 * chapter status icon, live elapsed seconds, and step tally. Locked open when
 * [TodoChapterVisualStatus.BLOCKED].
 */
@Composable
fun TodoChapterRow(
    chapter: TodoChapterState,
    modifier: Modifier = Modifier,
    defaultExpanded: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current

    val isBlocked = chapter.status == TodoChapterVisualStatus.BLOCKED
    var expanded by rememberSaveable(chapter.id) { mutableStateOf(defaultExpanded || isBlocked) }
    val effectiveExpanded = expanded || isBlocked

    var nowMs by rememberSaveable(chapter.id) { mutableLongStateOf(System.currentTimeMillis()) }
    LaunchedEffect(chapter.status, chapter.startedAtMs) {
        if (chapter.status == TodoChapterVisualStatus.IN_PROGRESS && chapter.startedAtMs != null) {
            while (true) {
                nowMs = System.currentTimeMillis()
                delay(1000L)
            }
        }
    }

    val chevronRotation by animateFloatAsState(
        targetValue = if (effectiveExpanded) 90f else 0f,
        animationSpec = MochyMotion.layoutSpec(reducedMotion),
        label = "todo_chapter_chevron",
    )
    val inProgressCount = chapter.items.count { it.status == TodoStatus.IN_PROGRESS }
    val pendingCount = chapter.items.count { it.status == TodoStatus.PENDING }
    val elapsedMs = chapter.startedAtMs?.let { start ->
        ((chapter.endedAtMs ?: nowMs) - start).coerceAtLeast(0L)
    }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(MochyRadius.Md))
            .background(tokens.fill1)
            .padding(horizontal = 8.dp, vertical = 6.dp),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .mochyClickable(
                    enabled = !isBlocked,
                    feedback = MochyPressFeedback.NeutralFill,
                    shape = RoundedCornerShape(MochyRadius.Md),
                    onClick = {
                        tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                        expanded = !expanded
                    },
                )
                .padding(vertical = 2.dp),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            TodoChapterStatusGlyph(status = chapter.status)
            MochyText(
                text = chapter.title,
                style = if (chapter.status == TodoChapterVisualStatus.COMPLETED || chapter.status == TodoChapterVisualStatus.CANCELLED) {
                    typography.caption
                } else {
                    typography.captionMedium
                },
                color = when (chapter.status) {
                    TodoChapterVisualStatus.COMPLETED -> tokens.ink2
                    TodoChapterVisualStatus.CANCELLED -> tokens.ink3
                    else -> tokens.inkSoft
                },
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            TodoChapterTrailingMeta(
                status = chapter.status,
                elapsedMs = elapsedMs,
                completedCount = chapter.completedItemCount,
                totalCount = chapter.items.size,
                inProgressCount = inProgressCount,
                pendingCount = pendingCount,
            )
            if (!isBlocked) {
                MochyHugeicon(
                    name = MochyIconName.ChevronRight,
                    tint = tokens.ink3,
                    size = 13.dp,
                    modifier = Modifier.graphicsLayer { rotationZ = chevronRotation },
                )
            }
        }

        AnimatedVisibility(
            visible = effectiveExpanded && chapter.items.isNotEmpty(),
            enter = expandVertically(MochyMotion.layoutSpec(reducedMotion)) + fadeIn(MochyMotion.fadeSpec(reducedMotion)),
            exit = shrinkVertically(MochyMotion.layoutSpec(reducedMotion)) + fadeOut(MochyMotion.fadeSpec(reducedMotion)),
        ) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(top = 6.dp, start = 2.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                chapter.items.forEach { item ->
                    TodoStepItemRow(item = item)
                }
            }
        }
    }
}

@Composable
private fun TodoChapterStatusGlyph(status: TodoChapterVisualStatus) {
    val tokens = MochyTheme.tokens
    when (status) {
        TodoChapterVisualStatus.IN_PROGRESS -> ToolStatusTick(state = ToolTickState.Running, variant = ToolTickVariant.Glyph)
        TodoChapterVisualStatus.COMPLETED -> MochyAnimatedCheckIcon(
            tint = tokens.okInk,
            size = 14.dp,
            animate = true,
            reducedMotion = MochyTheme.reducedMotion,
        )
        TodoChapterVisualStatus.BLOCKED -> MochyHugeicon(MochyIconName.MessageQuestion, tokens.accentInk, size = 14.dp)
        TodoChapterVisualStatus.FAILED -> MochyHugeicon(MochyIconName.AlertCircle, tokens.dangerInk, size = 14.dp)
        TodoChapterVisualStatus.ABORTED -> MochyHugeicon(MochyIconName.Square, tokens.ink3.copy(alpha = 0.60f), size = 13.dp)
        TodoChapterVisualStatus.CANCELLED -> MochyHugeicon(MochyIconName.XCircle, tokens.ink3, size = 14.dp)
    }
}

@Composable
private fun TodoChapterTrailingMeta(
    status: TodoChapterVisualStatus,
    elapsedMs: Long?,
    completedCount: Int,
    totalCount: Int,
    inProgressCount: Int,
    pendingCount: Int,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography

    Row(
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        when (status) {
            TodoChapterVisualStatus.BLOCKED -> MochyText("待你确认", style = typography.captionMedium, color = tokens.accentInk)
            TodoChapterVisualStatus.FAILED -> MochyText("失败", style = typography.captionMedium, color = tokens.dangerInk)
            TodoChapterVisualStatus.ABORTED -> MochyText("已中止", style = typography.caption, color = tokens.ink3)
            else -> Unit
        }
        if (elapsedMs != null && elapsedMs > 0L) {
            val secs = elapsedMs / 1000L
            val label = if (secs < 60L) "${secs}s" else "${secs / 60L}m ${secs % 60L}s"
            MochyText(text = label, style = typography.metaMono, color = tokens.ink3, tabularNums = true)
        }
        if (totalCount > 0) {
            val tally = if (inProgressCount > 0 || pendingCount > 0) {
                "$completedCount/$totalCount"
            } else {
                "$totalCount"
            }
            Row(
                horizontalArrangement = Arrangement.spacedBy(2.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyHugeicon(
                    name = MochyIconName.Footprints,
                    tint = tokens.ink3,
                    size = 12.dp,
                    modifier = Modifier.graphicsLayer { rotationZ = 22f; scaleX = 0.9f; scaleY = 0.9f },
                )
                MochyText(text = tally, style = typography.metaMono, color = tokens.ink3, tabularNums = true)
            }
        }
    }
}

@Composable
private fun TodoStepItemRow(item: TodoItem) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        when (item.status) {
            TodoStatus.COMPLETED -> MochyHugeicon(MochyIconName.Check, tokens.okInk, size = 12.dp)
            TodoStatus.IN_PROGRESS -> ToolStatusTick(state = ToolTickState.Running, variant = ToolTickVariant.Glyph)
            TodoStatus.PENDING -> MochyHugeicon(MochyIconName.Minus, tokens.ink3, size = 12.dp)
            TodoStatus.CANCELLED -> MochyHugeicon(MochyIconName.X, tokens.ink3, size = 12.dp)
        }
        MochyText(
            text = item.content,
            style = if (item.status == TodoStatus.IN_PROGRESS) typography.captionMedium else typography.caption,
            color = when (item.status) {
                TodoStatus.IN_PROGRESS -> tokens.ink
                TodoStatus.COMPLETED -> tokens.ink2
                else -> tokens.ink3
            },
            maxLines = 2,
            overflow = TextOverflow.Ellipsis,
        )
    }
}
