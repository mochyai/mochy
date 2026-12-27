package com.mochy.android.features.sidebar

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.input.pointer.PointerIcon
import androidx.compose.ui.input.pointer.pointerHoverIcon
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.MochyRunningSpinnerArc
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.StatusLamp
import com.mochy.android.designsystem.components.StatusLampSize
import com.mochy.android.designsystem.components.StatusLampState
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.auth.ServerProfile
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import kotlinx.coroutines.delay

private const val SYNC_BADGE_DELAY_MS = 1000L

/**
 * Sidebar top header positioned below `WindowInsets.statusBars` showing `"消息"`, delayed feed
 * status badge, conditional multi-server switcher pill rendered ONLY when `servers.size > 1`
 * (`ANDROID-NATIVE-R2-04`), and the new-conversation glass island button.
 */
@Composable
fun SidebarTopBar(
    servers: List<ServerProfile>,
    activeServer: ServerProfile?,
    isStreamConnected: Boolean,
    isRefreshing: Boolean,
    streamErrorMessage: String?,
    isServerSheetOpen: Boolean,
    onOpenServerSwitcher: () -> Unit,
    onRetryStream: () -> Unit,
    onNewConversation: () -> Unit,
    modifier: Modifier = Modifier,
    applyStatusBarPadding: Boolean = !LocalMochyAdaptiveMetrics.current.isRegularShell,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val tactile = LocalTactileEngine.current
    val isUltraNarrow = LocalMochyAdaptiveMetrics.current.isUltraNarrowCompact

    Row(
        modifier = modifier
            .fillMaxWidth()
            .let { if (applyStatusBarPadding) it.windowInsetsPadding(WindowInsets.statusBars) else it }
            .padding(
                start = if (isUltraNarrow) 12.dp else 16.dp,
                end = if (isUltraNarrow) 8.dp else 12.dp,
                top = 8.dp,
                bottom = 8.dp,
            )
            .height(44.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Row(
            horizontalArrangement = Arrangement.spacedBy(if (isUltraNarrow) 6.dp else 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            modifier = Modifier.weight(1f),
        ) {
            MochyText(
                text = "消息",
                style = if (isUltraNarrow) typography.pageTitle else typography.displayXL,
                color = tokens.ink,
                maxLines = 1,
            )
            FeedStatusBadge(
                isStreamConnected = isStreamConnected,
                isRefreshing = isRefreshing,
                hasError = !streamErrorMessage.isNullOrBlank(),
                onRetry = onRetryStream,
            )
            if (servers.size > 1 && activeServer != null) {
                MultiServerSwitcherPill(
                    activeServer = activeServer,
                    isStreamConnected = isStreamConnected,
                    hasError = !streamErrorMessage.isNullOrBlank(),
                    isExpanded = isServerSheetOpen,
                    isUltraNarrow = isUltraNarrow,
                    onClick = {
                        tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                        onOpenServerSwitcher()
                    },
                )
            }
        }

        NewConversationIslandButton(
            onClick = {
                tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                onNewConversation()
            },
        )
    }
}

/**
 * Compact Regular-shell sidebar header positioned directly beneath `RegularMasterGlassNavBar`:
 * omits the redundant `"消息"` title and places the search bar (`weight(1f)`) beside the
 * new-conversation button, surfacing status/server controls only when needed.
 */
@Composable
fun RegularSidebarActionHeader(
    servers: List<ServerProfile>,
    activeServer: ServerProfile?,
    isStreamConnected: Boolean,
    isRefreshing: Boolean,
    streamErrorMessage: String?,
    isServerSheetOpen: Boolean,
    onOpenServerSwitcher: () -> Unit,
    onRetryStream: () -> Unit,
    onNewConversation: () -> Unit,
    searchBar: @Composable (Modifier) -> Unit,
    modifier: Modifier = Modifier,
) {
    val tactile = LocalTactileEngine.current
    Column(
        modifier = modifier.fillMaxWidth().padding(start = 12.dp, end = 12.dp, top = 2.dp, bottom = 2.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            searchBar(Modifier.weight(1f))
            NewConversationIslandButton(
                onClick = {
                    tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                    onNewConversation()
                },
            )
        }
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            if (servers.size > 1 && activeServer != null) {
                Box(modifier = Modifier.padding(top = 6.dp)) {
                    MultiServerSwitcherPill(
                        activeServer = activeServer,
                        isStreamConnected = isStreamConnected,
                        hasError = !streamErrorMessage.isNullOrBlank(),
                        isExpanded = isServerSheetOpen,
                        isUltraNarrow = false,
                        onClick = {
                            tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                            onOpenServerSwitcher()
                        },
                    )
                }
            }
            FeedStatusBadge(
                isStreamConnected = isStreamConnected,
                isRefreshing = isRefreshing,
                hasError = !streamErrorMessage.isNullOrBlank(),
                onRetry = onRetryStream,
                modifier = Modifier.padding(top = 6.dp),
            )
        }
    }
}

@Composable
internal fun SidebarHeaderSection(
    isRegularShell: Boolean,
    servers: List<ServerProfile>,
    activeServer: ServerProfile?,
    isStreamConnected: Boolean,
    isRefreshing: Boolean,
    streamErrorMessage: String?,
    isServerSheetOpen: Boolean,
    searchQuery: String,
    isSearching: Boolean,
    searchFocusRequester: FocusRequester,
    searchEscapePriority: Int,
    onOpenServerSwitcher: () -> Unit,
    onRetryStream: () -> Unit,
    onNewConversation: () -> Unit,
    onSearchQueryChange: (String) -> Unit,
    onClearSearch: () -> Unit,
    onFocusTargetAttachedChange: (Boolean) -> Unit,
) {
    if (isRegularShell) {
        RegularSidebarActionHeader(
            servers = servers,
            activeServer = activeServer,
            isStreamConnected = isStreamConnected,
            isRefreshing = isRefreshing,
            streamErrorMessage = streamErrorMessage,
            isServerSheetOpen = isServerSheetOpen,
            onOpenServerSwitcher = onOpenServerSwitcher,
            onRetryStream = onRetryStream,
            onNewConversation = onNewConversation,
            searchBar = { searchModifier ->
                SidebarSearchBar(
                    query = searchQuery,
                    isSearching = isSearching,
                    onQueryChange = onSearchQueryChange,
                    onClear = onClearSearch,
                    modifier = searchModifier,
                    focusRequester = searchFocusRequester,
                    onFocusTargetAttachedChange = onFocusTargetAttachedChange,
                    escapePriority = searchEscapePriority,
                    horizontalPadding = 0.dp,
                )
            },
        )
    } else {
        SidebarTopBar(
            servers = servers,
            activeServer = activeServer,
            isStreamConnected = isStreamConnected,
            isRefreshing = isRefreshing,
            streamErrorMessage = streamErrorMessage,
            isServerSheetOpen = isServerSheetOpen,
            onOpenServerSwitcher = onOpenServerSwitcher,
            onRetryStream = onRetryStream,
            onNewConversation = onNewConversation,
            applyStatusBarPadding = true,
        )
        SidebarSearchBar(
            query = searchQuery,
            isSearching = isSearching,
            onQueryChange = onSearchQueryChange,
            onClear = onClearSearch,
            focusRequester = searchFocusRequester,
            onFocusTargetAttachedChange = onFocusTargetAttachedChange,
            escapePriority = searchEscapePriority,
        )
    }
}

@Composable
private fun NewConversationIslandButton(onClick: () -> Unit) {
    val tokens = MochyTheme.tokens
    MochyIconButton(
        onClick = onClick,
        contentDescription = "新建对话",
        size = MochyIconButtonSize.Md,
        isIsland = true,
        modifier = Modifier.pointerHoverIcon(PointerIcon.Hand).testTag("conversationList.newChatButton"),
    ) {
        MochyHugeicon(name = MochyIconName.Plus, tint = tokens.accentInk, size = 18.dp, strokeWidth = 1.8.dp)
    }
}

@Composable
private fun FeedStatusBadge(
    isStreamConnected: Boolean,
    isRefreshing: Boolean,
    hasError: Boolean,
    onRetry: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    var showSyncingLabel by remember { mutableStateOf(false) }

    LaunchedEffect(isStreamConnected, isRefreshing, hasError) {
        if (isStreamConnected || isRefreshing || hasError) {
            showSyncingLabel = false
        } else {
            delay(SYNC_BADGE_DELAY_MS)
            showSyncingLabel = true
        }
    }

    val showOffline = !isRefreshing && !isStreamConnected && hasError
    val showSyncing = !isRefreshing && !isStreamConnected && !hasError && showSyncingLabel

    AnimatedVisibility(
        visible = showOffline || showSyncing,
        enter = fadeIn(animationSpec = MochyMotion.fadeSpec(reducedMotion)),
        exit = fadeOut(animationSpec = MochyMotion.fadeSpec(reducedMotion)),
        modifier = modifier,
    ) {
        if (showOffline) {
            val shape = RoundedCornerShape(MochyRadius.Sm)
            MochyText(
                text = "未连接",
                style = typography.captionMedium,
                color = tokens.dangerInk,
                maxLines = 1,
                modifier = Modifier
                    .clip(shape)
                    .pointerHoverIcon(PointerIcon.Hand)
                    .mochyClickable(
                        role = Role.Button,
                        feedback = MochyPressFeedback.NeutralFill,
                        shape = shape,
                        onClickLabel = "重新连接",
                        onClick = onRetry,
                    )
                    .padding(horizontal = 4.dp, vertical = 2.dp),
            )
        } else {
            Row(horizontalArrangement = Arrangement.spacedBy(4.dp), verticalAlignment = Alignment.CenterVertically) {
                MochyRunningSpinnerArc(
                    isDark = tokens.isDark,
                    size = 12.dp,
                    strokeWidth = 1.6.dp,
                    reducedMotion = reducedMotion,
                    arcColor = tokens.ink2,
                    trackColor = tokens.fill2,
                )
                MochyText(text = "收取中", style = typography.captionMedium, color = tokens.ink2, maxLines = 1)
            }
        }
    }
}

@Composable
private fun MultiServerSwitcherPill(
    activeServer: ServerProfile,
    isStreamConnected: Boolean,
    hasError: Boolean,
    isExpanded: Boolean,
    isUltraNarrow: Boolean,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val lampState = when {
        isStreamConnected -> StatusLampState.Ok
        hasError -> StatusLampState.Danger
        else -> StatusLampState.Run
    }

    Row(
        modifier = Modifier
            .height(26.dp)
            .clip(CircleShape)
            .background(if (isExpanded) tokens.fill2 else tokens.fill1, CircleShape)
            .pointerHoverIcon(PointerIcon.Hand)
            .mochyClickable(
                role = Role.DropdownList,
                feedback = MochyPressFeedback.NeutralFill,
                shape = CircleShape,
                onClickLabel = "切换服务器",
                onClick = onClick,
            )
            .padding(start = 7.dp, end = 8.dp)
            .testTag("sidebar.serverSwitcherPill"),
        horizontalArrangement = Arrangement.spacedBy(5.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        StatusLamp(state = lampState, size = StatusLampSize.Regular)
        MochyText(
            text = activeServer.effectiveLabel,
            style = MochyTheme.typography.captionMedium,
            color = tokens.ink2,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.widthIn(max = if (isUltraNarrow) 84.dp else 120.dp),
        )
        MochyHugeicon(name = MochyIconName.ChevronDown, tint = tokens.ink3, size = 12.dp)
    }
}
