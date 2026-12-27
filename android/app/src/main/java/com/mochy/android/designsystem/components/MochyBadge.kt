package com.mochy.android.designsystem.components

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.tokens.LocalMochyContentColor
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.designsystem.tokens.MochyTokens

/**
 * Semantic badge & chip color roles matching `web/src/assets/styles/utilities/badge.css`
 * (`.ms-badge`, `.ms-chip`) and status soft pills.
 */
enum class MochyBadgeVariant {
    /** `.ms-badge` — brand state badge (`accentFill1` bg + `accentInk` fg, e.g. `官方`, `已单独排序`). */
    Brand,

    /** `.ms-chip` — neutral factual tag (`fill1` bg + `ink2` fg, e.g. `默认`, `已保存`, `macOS · arm64`). */
    Neutral,

    /** Positive status pill (`okSoft` bg + `okInk` fg). */
    Ok,

    /** Active/running status pill (`runSoft` bg + `runInk` fg). */
    Run,

    /** Warning status pill (`warnSoft` bg + `warnInk` fg). */
    Warn,

    /** Error/deletion status pill (`dangerSoft` bg + `dangerInk` fg). */
    Danger,

    /** High-contrast solid tag (`tagBg` + `tagFg`). */
    Tag,
}

/**
 * Compact `4.dp`-radius (`MochyRadius.Sm`) semantic pill (`11.sp` `meta`, `18.dp` min height, `6.dp` horizontal padding).
 */
@Composable
fun MochyBadge(
    text: String,
    modifier: Modifier = Modifier,
    variant: MochyBadgeVariant = MochyBadgeVariant.Brand,
    leadingIcon: (@Composable () -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val (bg, fg) = resolveBadgeColors(tokens = tokens, variant = variant)
    val shape = RoundedCornerShape(MochyRadius.Sm)

    Row(
        modifier = modifier
            .defaultMinSize(minHeight = 18.dp)
            .clip(shape)
            .background(bg, shape)
            .padding(horizontal = 6.dp, vertical = 1.dp),
        horizontalArrangement = Arrangement.spacedBy(4.dp, Alignment.CenterHorizontally),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        CompositionLocalProvider(LocalMochyContentColor provides fg) {
            if (leadingIcon != null) {
                leadingIcon()
            }
            MochyText(
                text = text,
                style = MochyTheme.typography.meta,
                color = fg,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

/**
 * Convenience neutral `.ms-chip` factual tag (`fill1` background + `ink2` text).
 */
@Composable
fun MochyChip(
    text: String,
    modifier: Modifier = Modifier,
    leadingIcon: (@Composable () -> Unit)? = null,
) {
    MochyBadge(
        text = text,
        modifier = modifier,
        variant = MochyBadgeVariant.Neutral,
        leadingIcon = leadingIcon,
    )
}

private fun resolveBadgeColors(
    tokens: MochyTokens,
    variant: MochyBadgeVariant,
): Pair<Color, Color> = when (variant) {
    MochyBadgeVariant.Brand -> tokens.accentFill1 to tokens.accentInk
    MochyBadgeVariant.Neutral -> tokens.fill1 to tokens.ink2
    MochyBadgeVariant.Ok -> tokens.okSoft to tokens.okInk
    MochyBadgeVariant.Run -> tokens.runSoft to tokens.runInk
    MochyBadgeVariant.Warn -> tokens.warnSoft to tokens.warnInk
    MochyBadgeVariant.Danger -> tokens.dangerSoft to tokens.dangerInk
    MochyBadgeVariant.Tag -> tokens.tagBg to tokens.tagFg
}
