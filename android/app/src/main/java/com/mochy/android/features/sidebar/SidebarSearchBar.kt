package com.mochy.android.features.sidebar

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.input.pointer.PointerIcon
import androidx.compose.ui.input.pointer.pointerHoverIcon
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.MochyRunningSpinnerArc
import com.mochy.android.designsystem.components.MochyInputSurfaceStyle
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySurfaceInput
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.EscapePriority
import com.mochy.android.designsystem.tokens.LocalMochyEscapeRegistrar
import com.mochy.android.designsystem.tokens.LocalMochyIsImeComposing
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme

/**
 * Recessed sidebar search bar (`MochyInputSurfaceStyle.QuietFill`) wired to
 * `ConversationListStore.setSearchQuery` (`200ms` debounce) with an inline progress indicator
 * and clear button.
 */
@Composable
fun SidebarSearchBar(
    query: String,
    isSearching: Boolean,
    onQueryChange: (String) -> Unit,
    onClear: () -> Unit,
    modifier: Modifier = Modifier,
    focusRequester: FocusRequester? = null,
    onFocusTargetAttachedChange: ((Boolean) -> Unit)? = null,
    escapePriority: Int = EscapePriority.SEARCH_OR_SELECTION,
    horizontalPadding: Dp = 16.dp,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val focusManager = LocalFocusManager.current
    val escapeRegistrar = LocalMochyEscapeRegistrar.current
    val currentQuery by rememberUpdatedState(query)
    val currentOnClear by rememberUpdatedState(onClear)
    val currentIsImeComposing by rememberUpdatedState(LocalMochyIsImeComposing.current)
    val currentOnAttachedChange by rememberUpdatedState(onFocusTargetAttachedChange)

    DisposableEffect(focusRequester) {
        onDispose { currentOnAttachedChange?.invoke(false) }
    }

    DisposableEffect(escapeRegistrar, query.isNotEmpty(), escapePriority) {
        if (escapeRegistrar == null || query.isEmpty()) {
            onDispose {}
        } else {
            val unregister = escapeRegistrar.register(escapePriority) {
                if (currentIsImeComposing || currentQuery.isEmpty()) {
                    false
                } else {
                    currentOnClear()
                    focusManager.clearFocus()
                    true
                }
            }
            onDispose { unregister() }
        }
    }

    MochySurfaceInput(
        value = query,
        onValueChange = onQueryChange,
        modifier = modifier
            .fillMaxWidth()
            .let { mod -> if (horizontalPadding > 0.dp) mod.padding(horizontal = horizontalPadding) else mod }
            .let { mod ->
                if (focusRequester != null) {
                    mod
                        .focusRequester(focusRequester)
                        .onGloballyPositioned { coords -> currentOnAttachedChange?.invoke(coords.isAttached) }
                } else {
                    mod
                }
            }
            .testTag("sidebar.searchInput"),
        placeholder = "搜索对话",
        singleLine = true,
        minHeight = 40.dp,
        surfaceStyle = MochyInputSurfaceStyle.QuietFill,
        shape = RoundedCornerShape(MochyRadius.Md),
        keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
        keyboardActions = KeyboardActions(
            onSearch = { focusManager.clearFocus() },
        ),
        leadingIcon = {
            MochyHugeicon(
                name = MochyIconName.Search,
                tint = if (query.isEmpty()) tokens.ink3 else tokens.ink2,
                size = 16.dp,
            )
        },
        trailingIcon = if (query.isNotEmpty() || isSearching) {
            {
                Row(
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    if (isSearching) {
                        MochyRunningSpinnerArc(
                            isDark = tokens.isDark,
                            size = 13.dp,
                            strokeWidth = 1.5.dp,
                            reducedMotion = reducedMotion,
                            arcColor = tokens.ink2,
                            trackColor = tokens.fill2,
                        )
                    }
                    if (query.isNotEmpty()) {
                        Box(
                            modifier = Modifier
                                .defaultMinSize(minWidth = 28.dp, minHeight = 28.dp)
                                .pointerHoverIcon(PointerIcon.Hand)
                                .mochyClickable(
                                    role = Role.Button,
                                    feedback = MochyPressFeedback.NeutralFill,
                                    shape = CircleShape,
                                    onClickLabel = "清除搜索",
                                    onClick = onClear,
                                )
                                .testTag("sidebar.searchClearButton"),
                            contentAlignment = Alignment.Center,
                        ) {
                            MochyHugeicon(
                                name = MochyIconName.XCircle,
                                tint = tokens.ink3,
                                size = 15.dp,
                                contentDescription = "清除搜索",
                            )
                        }
                    }
                }
            }
        } else {
            null
        },
    )
}
