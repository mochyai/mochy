package com.mochy.android.features.cloudspace

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.mochyElevation
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.CloudSpaceEntry
import com.mochy.android.domain.workspace.CloudSpacePathRules
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

const val CLOUD_SPACE_ROOT_PATH: String = ""
const val CLOUD_SPACE_MEMORIES_PATH: String = ".agents/memories"
const val CLOUD_SPACE_SKILLS_PATH: String = ".agents/skills"

/**
 * Three primary Cloud Space root destinations surfaced in [CloudSpaceMasterTree].
 */
enum class CloudSpaceMasterSection(
    val labelZh: String,
    val displayRootPath: String,
    val targetPath: String,
    val icon: MochyIconName,
) {
    WORKSPACE(
        labelZh = "工作区文件",
        displayRootPath = "/",
        targetPath = CLOUD_SPACE_ROOT_PATH,
        icon = MochyIconName.Home,
    ),
    MEMORIES(
        labelZh = "记忆",
        displayRootPath = "/memory",
        targetPath = CLOUD_SPACE_MEMORIES_PATH,
        icon = MochyIconName.BookOpenText,
    ),
    SKILLS(
        labelZh = "技能",
        displayRootPath = "/skills",
        targetPath = CLOUD_SPACE_SKILLS_PATH,
        icon = MochyIconName.Zap,
    ),
}

/**
 * Resolves which top-level master section owns [currentPath].
 */
fun resolveCloudSpaceMasterSection(currentPath: String): CloudSpaceMasterSection {
    val clean = currentPath.trim().trimStart('/')
    return when {
        clean == CLOUD_SPACE_MEMORIES_PATH ||
            clean.startsWith("$CLOUD_SPACE_MEMORIES_PATH/") ||
            clean == "memory" ||
            clean.startsWith("memory/") -> CloudSpaceMasterSection.MEMORIES
        clean == CLOUD_SPACE_SKILLS_PATH ||
            clean.startsWith("$CLOUD_SPACE_SKILLS_PATH/") ||
            clean == "skills" ||
            clean.startsWith("skills/") -> CloudSpaceMasterSection.SKILLS
        else -> CloudSpaceMasterSection.WORKSPACE
    }
}

/**
 * Three-section Cloud Space quick-jump master tree strip (`工作区文件` | `记忆` | `技能`) with
 * `selectedSurface` active pill highlight, live cached entry counts, and an expandable
 * [CloudSpaceTreeBranchPanel] listing pinned root folders, memory/skills shortcuts, hidden
 * dot-folders, and a `显示隐藏文件` switch.
 */
@Composable
fun CloudSpaceMasterTree(
    currentPath: String,
    entries: List<CloudSpaceEntry>,
    totalEntries: Int,
    showHidden: Boolean,
    onNavigateToPath: (String) -> Unit,
    onToggleShowHidden: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current

    val activeSection = remember(currentPath) { resolveCloudSpaceMasterSection(currentPath) }
    var treeExpanded by remember { mutableStateOf(false) }
    val sectionCounts = remember { mutableStateMapOf<CloudSpaceMasterSection, Int>() }
    val cachedRootDirs = remember { mutableStateOf<List<CloudSpaceEntry>>(emptyList()) }

    val isAtSectionRoot = remember(currentPath, activeSection) {
        val clean = currentPath.trim().trimStart('/')
        when (activeSection) {
            CloudSpaceMasterSection.WORKSPACE -> clean.isEmpty()
            CloudSpaceMasterSection.MEMORIES -> clean == CLOUD_SPACE_MEMORIES_PATH || clean == "memory"
            CloudSpaceMasterSection.SKILLS -> clean == CLOUD_SPACE_SKILLS_PATH || clean == "skills"
        }
    }

    LaunchedEffect(activeSection, isAtSectionRoot, totalEntries, entries) {
        if (isAtSectionRoot) {
            sectionCounts[activeSection] = totalEntries.coerceAtLeast(entries.size)
        }
        if (currentPath.isEmpty()) {
            val dirs = CloudSpacePathRules.sortEntries(entries.filter { it.isDir }, isRootDirectory = true)
            if (dirs.isNotEmpty()) cachedRootDirs.value = dirs
        }
    }

    val visibleRootDirs = remember(cachedRootDirs.value) { cachedRootDirs.value.filterNot { it.isHidden } }
    val hiddenRootDirs = remember(cachedRootDirs.value) { cachedRootDirs.value.filter { it.isHidden } }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .padding(horizontal = 12.dp, vertical = 4.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Row(
                modifier = Modifier
                    .weight(1f)
                    .horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                CloudSpaceMasterSection.entries.forEach { section ->
                    MasterSectionPill(
                        section = section,
                        selected = section == activeSection,
                        entryCount = sectionCounts[section],
                        onClick = {
                            tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                            onNavigateToPath(section.targetPath)
                        },
                    )
                }
            }

            Box(
                modifier = Modifier
                    .defaultMinSize(minWidth = 34.dp, minHeight = 34.dp)
                    .clip(RoundedCornerShape(MochyRadius.Md))
                    .background(
                        if (treeExpanded) tokens.selectedSurface else tokens.fill1,
                        RoundedCornerShape(MochyRadius.Md),
                    )
                    .mochyClickable(
                        role = Role.Button,
                        feedback = MochyPressFeedback.NeutralFill,
                        shape = RoundedCornerShape(MochyRadius.Md),
                        onClickLabel = if (treeExpanded) "收起目录树" else "展开目录树",
                        onClick = {
                            tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                            treeExpanded = !treeExpanded
                        },
                    ),
                contentAlignment = Alignment.Center,
            ) {
                MochyHugeicon(
                    name = if (treeExpanded) MochyIconName.ChevronUp else MochyIconName.FolderTree,
                    tint = if (treeExpanded) tokens.accentInk else tokens.ink2,
                    size = 15.dp,
                )
            }
        }

        AnimatedVisibility(
            visible = treeExpanded,
            enter = expandVertically(MochyMotion.layoutSpec(reducedMotion)) +
                fadeIn(MochyMotion.fadeSpec(reducedMotion)),
            exit = shrinkVertically(MochyMotion.layoutSpec(reducedMotion)) +
                fadeOut(MochyMotion.fadeSpec(reducedMotion)),
        ) {
            CloudSpaceTreeBranchPanel(
                currentPath = currentPath,
                activeSection = activeSection,
                visibleRootDirs = visibleRootDirs,
                hiddenRootDirs = hiddenRootDirs,
                showHidden = showHidden,
                onSelectPath = { path ->
                    treeExpanded = false
                    onNavigateToPath(path)
                },
                onToggleShowHidden = onToggleShowHidden,
            )
        }
    }
}

@Composable
private fun MasterSectionPill(
    section: CloudSpaceMasterSection,
    selected: Boolean,
    entryCount: Int?,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Md)

    Row(
        modifier = Modifier
            .defaultMinSize(minHeight = 34.dp)
            .let { mod -> if (selected) mod.mochyElevation(MochyElevation.Elev0, shape) else mod }
            .clip(shape)
            .background(if (selected) tokens.selectedSurface else tokens.fill1, shape)
            .mochyClickable(
                role = Role.Tab,
                feedback = MochyPressFeedback.NeutralFill,
                shape = shape,
                onClickLabel = section.labelZh,
                onClick = onClick,
            )
            .padding(horizontal = 10.dp, vertical = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(
            name = section.icon,
            tint = if (selected) tokens.accentInk else tokens.ink3,
            size = 15.dp,
        )
        MochyText(
            text = section.labelZh,
            style = typography.captionMedium,
            color = if (selected) tokens.ink else tokens.ink2,
            maxLines = 1,
        )
        if (entryCount != null) {
            MochyText(
                text = entryCount.toString(),
                style = typography.metaMono,
                color = if (selected) tokens.accentInk else tokens.ink3,
                tabularNums = true,
                maxLines = 1,
            )
        }
    }
}
