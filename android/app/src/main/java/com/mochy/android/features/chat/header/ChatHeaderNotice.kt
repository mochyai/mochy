package com.mochy.android.features.chat.header

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.MochyTextLink
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyAnimatedCheckIcon
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.noticeGlass
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.designsystem.tokens.MochyTokens
import kotlin.math.roundToInt

/**
 * 3-tier priority notice severity (`Error` > `Warning` / `Waiting` > `Info` / `Success`)
 * matching `HDR-04` and `ANDROID-NATIVE-R1-02`.
 */
enum class ChatNoticeTier(val priorityRank: Int) {
    Error(priorityRank = 0),
    Warning(priorityRank = 1),
    Waiting(priorityRank = 1),
    Success(priorityRank = 2),
    Info(priorityRank = 2),
}

@Immutable
data class ChatHeaderNoticeItem(
    val id: String,
    val message: String,
    val tier: ChatNoticeTier,
    val icon: MochyIconName? = null,
    val actionLabel: String? = null,
    val onAction: (() -> Unit)? = null,
)

/**
 * Arbitrates multiple active header notices so the highest-priority tier always wins
 * (`Error` > `Warning` / `Waiting` > `Info` / `Success`).
 */
fun resolveTopChatHeaderNotice(
    notices: List<ChatHeaderNoticeItem>,
): ChatHeaderNoticeItem? = notices
    .filter { it.message.isNotBlank() }
    .minByOrNull { it.tier.priorityRank }

/**
 * Layer-2 floating semantic notice pill below [ChatHeaderIslands] (`HDR-04`, `ANDROID-NATIVE-R1-02`).
 * Uses `Modifier.noticeGlass` with semantic `*Soft` backing tint and `*Ink` foreground.
 */
@Composable
fun ChatHeaderNotice(
    notice: ChatHeaderNoticeItem?,
    modifier: Modifier = Modifier,
    onDismiss: (() -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val slideOffsetPx = with(LocalDensity.current) { (-4).dp.toPx().roundToInt() }

    AnimatedVisibility(
        visible = notice != null && notice.message.isNotBlank(),
        modifier = modifier,
        enter = fadeIn(MochyMotion.fadeSpec(reducedMotion)) +
            if (reducedMotion) fadeIn(MochyMotion.fadeSpec(true))
            else slideInVertically(MochyMotion.fadeSpec(false)) { slideOffsetPx },
        exit = fadeOut(MochyMotion.fadeSpec(reducedMotion)) +
            if (reducedMotion) fadeOut(MochyMotion.fadeSpec(true))
            else slideOutVertically(MochyMotion.fadeSpec(false)) { slideOffsetPx },
    ) {
        val current = notice ?: return@AnimatedVisibility
        val (softColor, inkColor, defaultIcon) = resolveNoticePalette(tokens, current.tier)
        val resolvedIcon = current.icon ?: defaultIcon

        Row(
            modifier = Modifier
                .widthIn(max = 360.dp)
                .defaultMinSize(minHeight = 32.dp)
                .noticeGlass(statusSoftColor = softColor, shape = CircleShape)
                .let { mod ->
                    if (onDismiss != null) {
                        mod.mochyClickable(
                            role = Role.Button,
                            feedback = MochyPressFeedback.None,
                            shape = CircleShape,
                            onClick = onDismiss,
                        )
                    } else {
                        mod
                    }
                }
                .padding(horizontal = 16.dp, vertical = 6.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            if (current.tier == ChatNoticeTier.Success && current.icon == null) {
                MochyAnimatedCheckIcon(
                    tint = inkColor,
                    size = 16.dp,
                    animate = true,
                    reducedMotion = reducedMotion,
                )
            } else {
                MochyHugeicon(
                    name = resolvedIcon,
                    tint = inkColor,
                    size = 16.dp,
                )
            }

            MochyText(
                text = current.message,
                style = typography.captionMedium,
                color = inkColor,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f, fill = false),
            )

            if (!current.actionLabel.isNullOrBlank() && current.onAction != null) {
                MochyTextLink(
                    text = current.actionLabel,
                    onClick = current.onAction,
                )
            }
        }
    }
}

/**
 * Convenience overload accepting a list of candidate notices and automatically rendering the
 * highest-priority pill (`Error` > `Warning/Waiting` > `Info`).
 */
@Composable
fun ChatHeaderNotice(
    notices: List<ChatHeaderNoticeItem>,
    modifier: Modifier = Modifier,
    onDismiss: ((ChatHeaderNoticeItem) -> Unit)? = null,
) {
    val top = remember(notices) { resolveTopChatHeaderNotice(notices) }
    ChatHeaderNotice(
        notice = top,
        modifier = modifier,
        onDismiss = if (top != null && onDismiss != null) {
            { onDismiss(top) }
        } else {
            null
        },
    )
}

private data class NoticePaletteTriple(
    val softColor: Color,
    val inkColor: Color,
    val defaultIcon: MochyIconName,
)

private fun resolveNoticePalette(
    tokens: MochyTokens,
    tier: ChatNoticeTier,
): NoticePaletteTriple = when (tier) {
    ChatNoticeTier.Error -> NoticePaletteTriple(
        softColor = tokens.dangerSoft,
        inkColor = tokens.dangerInk,
        defaultIcon = MochyIconName.AlertCircle,
    )
    ChatNoticeTier.Warning -> NoticePaletteTriple(
        softColor = tokens.warnSoft,
        inkColor = tokens.warnInk,
        defaultIcon = MochyIconName.AlertCircle,
    )
    ChatNoticeTier.Waiting -> NoticePaletteTriple(
        softColor = tokens.warnSoft,
        inkColor = tokens.warnInk,
        defaultIcon = MochyIconName.MessageQuestion,
    )
    ChatNoticeTier.Success -> NoticePaletteTriple(
        softColor = tokens.okSoft,
        inkColor = tokens.okInk,
        defaultIcon = MochyIconName.Check,
    )
    ChatNoticeTier.Info -> NoticePaletteTriple(
        softColor = tokens.island,
        inkColor = tokens.ink2,
        defaultIcon = MochyIconName.Info,
    )
}
