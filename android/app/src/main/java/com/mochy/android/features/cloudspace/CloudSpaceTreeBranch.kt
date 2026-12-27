package com.mochy.android.features.cloudspace

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySwitch
import com.mochy.android.designsystem.components.MochySwitchSize
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.mochyElevation
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.CloudSpaceEntry
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

/**
 * Expandable three-group Cloud Space directory tree (`位置` / `记忆与技能` / `隐藏目录`)
 * with semantic folder icons, `selectedSurface` active row highlight, and a `显示隐藏文件` toggle.
 */
@Composable
internal fun CloudSpaceTreeBranchPanel(
    currentPath: String,
    activeSection: CloudSpaceMasterSection,
    visibleRootDirs: List<CloudSpaceEntry>,
    hiddenRootDirs: List<CloudSpaceEntry>,
    showHidden: Boolean,
    onSelectPath: (String) -> Unit,
    onToggleShowHidden: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val tactile = LocalTactileEngine.current

    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(MochyRadius.Lg))
            .background(tokens.fill1, RoundedCornerShape(MochyRadius.Lg))
            .padding(horizontal = 10.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        TreeSectionHeader(title = "位置", subtitle = "space:/")
        MasterTreeNavRow(
            icon = MochyIconName.Home,
            label = "主目录",
            trailingPath = "/",
            selected = currentPath.isEmpty(),
            onClick = {
                tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                onSelectPath(CLOUD_SPACE_ROOT_PATH)
            },
        )
        visibleRootDirs.forEach { dir ->
            MasterTreeNavRow(
                icon = semanticFolderIcon(dir.name),
                label = dir.name,
                trailingPath = null,
                selected = currentPath == dir.path || currentPath.startsWith("${dir.path}/"),
                indented = true,
                onClick = {
                    tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                    onSelectPath(dir.path)
                },
            )
        }

        TreeSectionHeader(title = "记忆与技能", subtitle = "/.agents")
        MasterTreeNavRow(
            icon = MochyIconName.BookOpenText,
            label = "记忆",
            trailingPath = "/memory",
            selected = activeSection == CloudSpaceMasterSection.MEMORIES,
            onClick = {
                tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                onSelectPath(CLOUD_SPACE_MEMORIES_PATH)
            },
        )
        MasterTreeNavRow(
            icon = MochyIconName.Zap,
            label = "技能",
            trailingPath = "/skills",
            selected = activeSection == CloudSpaceMasterSection.SKILLS,
            onClick = {
                tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                onSelectPath(CLOUD_SPACE_SKILLS_PATH)
            },
        )

        if (showHidden && hiddenRootDirs.isNotEmpty()) {
            TreeSectionHeader(title = "隐藏目录", subtitle = "dot-prefix")
            hiddenRootDirs.forEach { dir ->
                MasterTreeNavRow(
                    icon = MochyIconName.Folder,
                    label = dir.name,
                    trailingPath = null,
                    selected = currentPath == dir.path || currentPath.startsWith("${dir.path}/"),
                    monoLabel = true,
                    onClick = {
                        tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                        onSelectPath(dir.path)
                    },
                )
            }
        }

        Box(
            modifier = Modifier
                .fillMaxWidth()
                .height(1.dp)
                .background(
                    Brush.horizontalGradient(
                        listOf(tokens.line.copy(alpha = 0f), tokens.line, tokens.line.copy(alpha = 0f)),
                    ),
                ),
        )

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .defaultMinSize(minHeight = 40.dp)
                .clip(RoundedCornerShape(MochyRadius.Sm))
                .mochyClickable(
                    role = Role.Switch,
                    feedback = MochyPressFeedback.NeutralFill,
                    shape = RoundedCornerShape(MochyRadius.Sm),
                    onClickLabel = "显示隐藏文件",
                    onClick = {
                        tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                        onToggleShowHidden()
                    },
                )
                .padding(horizontal = 8.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyText(text = "显示隐藏文件", style = typography.caption, color = tokens.ink2)
            MochySwitch(checked = showHidden, onCheckedChange = null, size = MochySwitchSize.Small)
        }
    }
}

@Composable
private fun TreeSectionHeader(title: String, subtitle: String) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 8.dp, vertical = 2.dp),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyText(text = title, style = typography.meta, color = tokens.ink3, maxLines = 1)
        MochyText(text = subtitle, style = typography.metaMono, color = tokens.ink3, maxLines = 1)
    }
}

@Composable
private fun MasterTreeNavRow(
    icon: MochyIconName,
    label: String,
    trailingPath: String?,
    selected: Boolean,
    onClick: () -> Unit,
    indented: Boolean = false,
    monoLabel: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Sm)

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = if (indented) 16.dp else 0.dp)
            .defaultMinSize(minHeight = 38.dp)
            .let { mod -> if (selected) mod.mochyElevation(MochyElevation.Elev0, shape) else mod }
            .clip(shape)
            .background(if (selected) tokens.selectedSurface else tokens.surfaceTool, shape)
            .mochyClickable(
                role = Role.Button,
                feedback = MochyPressFeedback.NeutralFill,
                shape = shape,
                onClickLabel = label,
                onClick = onClick,
            )
            .padding(horizontal = 8.dp, vertical = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(
            name = icon,
            tint = if (selected) tokens.accentInk else tokens.ink3,
            size = if (indented) 15.dp else 16.dp,
        )
        MochyText(
            text = label,
            style = if (monoLabel) typography.codeSmall else typography.body,
            color = if (selected) tokens.ink else tokens.inkSoft,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f),
        )
        if (!trailingPath.isNullOrBlank()) {
            MochyText(text = trailingPath, style = typography.metaMono, color = tokens.ink3, maxLines = 1)
        }
    }
}

private fun semanticFolderIcon(folderName: String): MochyIconName = when (folderName) {
    "Documents" -> MochyIconName.FileText
    "Pictures" -> MochyIconName.Image
    "Projects" -> MochyIconName.Code2
    "Downloads" -> MochyIconName.Download
    "Uploads" -> MochyIconName.Upload
    "memories" -> MochyIconName.BookOpenText
    "skills" -> MochyIconName.Zap
    else -> MochyIconName.Folder
}
