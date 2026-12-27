package com.mochy.android.features.cloudspace

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyInputSurfaceStyle
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySurfaceInput
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.CloudSpaceBreadcrumb
import com.mochy.android.domain.workspace.CloudSpacePathRules
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.media.MediaShareSaver
import kotlinx.coroutines.delay

private const val COPY_PATH_FEEDBACK_MS = 1600L

/**
 * Horizontal scrollable breadcrumb chips (`根目录 / folder / sub`) built from
 * `CloudSpaceUiState.breadcrumbItems`, paired with inline search, sort, hidden-entry,
 * and multi-select controls.
 */
@Composable
fun CloudSpaceBreadcrumbsBar(
    currentPath: String,
    breadcrumbItems: List<CloudSpaceBreadcrumb>,
    searchQuery: String,
    isSearchVisible: Boolean,
    sortMode: CloudSpaceSortMode,
    showHidden: Boolean,
    isSelectionMode: Boolean,
    onNavigateToPath: (String) -> Unit,
    onSearchQueryChange: (String) -> Unit,
    onToggleSearch: () -> Unit,
    onCycleSortMode: () -> Unit,
    onToggleShowHidden: () -> Unit,
    onToggleSelectionMode: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val context = LocalContext.current
    val tactile = LocalTactileEngine.current
    val breadcrumbScrollState = rememberScrollState()
    var copiedPath by remember(currentPath) { mutableStateOf(false) }

    LaunchedEffect(breadcrumbItems.size, currentPath) {
        breadcrumbScrollState.animateScrollTo(breadcrumbScrollState.maxValue)
    }
    LaunchedEffect(copiedPath) {
        if (copiedPath) {
            delay(COPY_PATH_FEEDBACK_MS)
            copiedPath = false
        }
    }

    val normalizedCrumbs = remember(breadcrumbItems) {
        breadcrumbItems.ifEmpty { listOf(CloudSpaceBreadcrumb(label = "~", normalizedPath = "")) }
    }
    val contextBadgeLabel = remember(currentPath) { resolvePathContextBadge(currentPath) }
    val searchPlaceholder = remember(currentPath) { resolveSearchPlaceholder(currentPath) }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .padding(horizontal = 12.dp, vertical = 4.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Row(
                modifier = Modifier
                    .weight(1f)
                    .horizontalScroll(breadcrumbScrollState),
                horizontalArrangement = Arrangement.spacedBy(2.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                normalizedCrumbs.forEachIndexed { index, crumb ->
                    val isLast = index == normalizedCrumbs.lastIndex
                    BreadcrumbChip(
                        label = if (crumb.normalizedPath.isEmpty()) "根目录" else crumb.label,
                        isRoot = crumb.normalizedPath.isEmpty(),
                        isActive = isLast,
                        onClick = {
                            if (!isLast) {
                                tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                                onNavigateToPath(crumb.normalizedPath)
                            }
                        },
                    )
                    if (!isLast) {
                        MochyHugeicon(name = MochyIconName.ChevronRight, tint = tokens.ink3, size = 12.dp)
                    }
                }
                if (contextBadgeLabel != null) {
                    MochyBadge(
                        text = contextBadgeLabel,
                        variant = if (currentPath.startsWith(".agents/")) {
                            MochyBadgeVariant.Brand
                        } else {
                            MochyBadgeVariant.Neutral
                        },
                        modifier = Modifier.padding(start = 6.dp),
                    )
                }
            }

            MochyIconButton(
                onClick = {
                    val spaceRef = CloudSpacePathRules.toSpaceColonReference(currentPath)
                        ?: CloudSpacePathRules.SPACE_COLON_PREFIX
                    MediaShareSaver.copyTextToClipboard(context, "文件空间路径", spaceRef)
                        .onSuccess {
                            copiedPath = true
                            tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                        }
                },
                contentDescription = "复制当前路径",
                size = MochyIconButtonSize.Sm,
            ) {
                MochyHugeicon(
                    name = if (copiedPath) MochyIconName.Check else MochyIconName.Copy,
                    tint = if (copiedPath) tokens.okInk else tokens.ink2,
                    size = 16.dp,
                )
            }
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState()),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            ToolbarFilterChip(
                icon = MochyIconName.Search,
                label = if (searchQuery.isNotBlank()) "筛选中" else "搜索",
                active = isSearchVisible || searchQuery.isNotBlank(),
                onClick = onToggleSearch,
            )
            ToolbarFilterChip(
                icon = MochyIconName.SlidersHorizontal,
                label = "排序·${sortMode.labelZh}",
                active = sortMode != CloudSpaceSortMode.DEFAULT,
                onClick = {
                    tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                    onCycleSortMode()
                },
            )
            ToolbarFilterChip(
                icon = MochyIconName.CheckSquare,
                label = if (isSelectionMode) "完成多选" else "多选",
                active = isSelectionMode,
                onClick = {
                    tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                    onToggleSelectionMode()
                },
            )
            ToolbarFilterChip(
                icon = if (showHidden) MochyIconName.Eye else MochyIconName.EyeOff,
                label = "隐藏项",
                active = showHidden,
                onClick = {
                    tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                    onToggleShowHidden()
                },
            )
            ToolbarFilterChip(
                icon = MochyIconName.BookOpenText,
                label = "记忆",
                active = currentPath == ".agents/memories" || currentPath.startsWith(".agents/memories/"),
                onClick = {
                    tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                    onNavigateToPath(".agents/memories")
                },
            )
            ToolbarFilterChip(
                icon = MochyIconName.Zap,
                label = "技能",
                active = currentPath == ".agents/skills" || currentPath.startsWith(".agents/skills/"),
                onClick = {
                    tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                    onNavigateToPath(".agents/skills")
                },
            )
        }

        AnimatedVisibility(
            visible = isSearchVisible || searchQuery.isNotBlank(),
            enter = fadeIn(MochyMotion.fadeSpec(reducedMotion)) +
                expandVertically(MochyMotion.layoutSpec(reducedMotion)),
            exit = fadeOut(MochyMotion.fadeSpec(reducedMotion)) +
                shrinkVertically(MochyMotion.layoutSpec(reducedMotion)),
        ) {
            MochySurfaceInput(
                value = searchQuery,
                onValueChange = onSearchQueryChange,
                placeholder = searchPlaceholder,
                surfaceStyle = MochyInputSurfaceStyle.QuietFill,
                singleLine = true,
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
                keyboardActions = KeyboardActions(onSearch = {}),
                leadingIcon = {
                    MochyHugeicon(name = MochyIconName.Search, tint = tokens.ink3, size = 16.dp)
                },
                trailingIcon = if (searchQuery.isNotEmpty()) {
                    {
                        MochyIconButton(
                            onClick = { onSearchQueryChange("") },
                            contentDescription = "清空搜索",
                            size = MochyIconButtonSize.Sm,
                        ) {
                            MochyHugeicon(name = MochyIconName.X, tint = tokens.ink2, size = 14.dp)
                        }
                    }
                } else {
                    null
                },
                textStyle = typography.body,
            )
        }
    }
}

@Composable
private fun BreadcrumbChip(
    label: String,
    isRoot: Boolean,
    isActive: Boolean,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Sm)

    Row(
        modifier = Modifier
            .clip(shape)
            .let { mod ->
                if (isActive) {
                    mod.background(tokens.fill1, shape)
                } else {
                    mod.mochyClickable(
                        role = Role.Button,
                        feedback = MochyPressFeedback.NeutralFill,
                        shape = shape,
                        onClick = onClick,
                    )
                }
            }
            .padding(horizontal = 8.dp, vertical = 5.dp),
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (isRoot) {
            MochyHugeicon(
                name = MochyIconName.Home,
                tint = if (isActive) tokens.ink else tokens.ink3,
                size = 13.dp,
            )
        }
        MochyText(
            text = label,
            style = if (isActive) typography.captionMedium else typography.caption,
            color = if (isActive) tokens.ink else tokens.ink2,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
private fun ToolbarFilterChip(
    icon: MochyIconName,
    label: String,
    active: Boolean,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Md)
    val bg = if (active) tokens.accentFill1 else tokens.fill1
    val fg = if (active) tokens.accentInk else tokens.ink2

    Row(
        modifier = Modifier
            .clip(shape)
            .background(bg, shape)
            .mochyClickable(
                role = Role.Button,
                feedback = if (active) MochyPressFeedback.AccentFill else MochyPressFeedback.RaisedNeutralFill,
                shape = shape,
                onClick = onClick,
            )
            .padding(horizontal = 10.dp, vertical = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(5.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(name = icon, tint = fg, size = 14.dp)
        MochyText(text = label, style = typography.captionMedium, color = fg, maxLines = 1)
    }
}

private fun resolvePathContextBadge(currentPath: String): String? = when {
    currentPath == ".agents/memories" || currentPath.startsWith(".agents/memories/") -> "记忆"
    currentPath == ".agents/skills" || currentPath.startsWith(".agents/skills/") -> "技能"
    currentPath.split('/').any { it.startsWith(".") } -> "隐藏"
    else -> null
}

private fun resolveSearchPlaceholder(currentPath: String): String = when {
    currentPath == ".agents/memories" || currentPath.startsWith(".agents/memories/") -> "搜索记忆…"
    currentPath == ".agents/skills" || currentPath.startsWith(".agents/skills/") -> "搜索技能…"
    else -> "筛选当前目录文件…"
}
