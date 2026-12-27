package com.mochy.android.shared.navigation

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.captionBar
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyTheme

private val PageHeaderHeight = 52.dp

/**
 * Standard `52.dp` top page header placed below `WindowInsets.statusBars` unioned with
 * `WindowInsets.captionBar` so full-screen overlays and freeform/desktop windows never draw
 * page titles underneath the system caption bar.
 */
@Composable
fun MochyPageHeader(
    title: String,
    modifier: Modifier = Modifier,
    subtitle: String? = null,
    onBack: (() -> Unit)? = null,
    backContentDescription: String = "返回",
    applyStatusBarPadding: Boolean = true,
    leadingNavContent: (@Composable RowScope.() -> Unit)? = null,
    leadingContent: (@Composable RowScope.() -> Unit)? = null,
    actions: @Composable RowScope.() -> Unit = {},
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography

    Row(
        modifier = modifier
            .fillMaxWidth()
            .let { mod ->
                if (applyStatusBarPadding) {
                    mod.windowInsetsPadding(WindowInsets.statusBars.union(WindowInsets.captionBar))
                } else {
                    mod
                }
            }
            .height(PageHeaderHeight)
            .padding(
                start = when {
                    leadingNavContent != null -> 8.dp
                    onBack != null -> 4.dp
                    leadingContent != null -> 8.dp
                    else -> 16.dp
                },
                end = 12.dp,
            ),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (leadingNavContent != null) {
            leadingNavContent()
        }

        if (onBack != null) {
            MochyIconButton(
                onClick = onBack,
                contentDescription = backContentDescription,
                size = MochyIconButtonSize.Md,
            ) {
                MochyHugeicon(
                    name = MochyIconName.ArrowLeft,
                    tint = tokens.ink,
                    size = 18.dp,
                )
            }
        }

        if (leadingContent != null) {
            leadingContent()
        }

        Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.Center,
        ) {
            MochyText(
                text = title,
                style = typography.pageTitle,
                color = tokens.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (!subtitle.isNullOrBlank()) {
                MochyText(
                    text = subtitle,
                    style = typography.caption,
                    color = tokens.ink3,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }

        Row(
            horizontalArrangement = Arrangement.spacedBy(2.dp),
            verticalAlignment = Alignment.CenterVertically,
            content = actions,
        )
    }
}
