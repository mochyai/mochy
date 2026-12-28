package com.mochy.android.features.chat.panel

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.StatusLamp
import com.mochy.android.designsystem.components.StatusLampState
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

/**
 * Compact 5-state control tile (`PNL-02`) used in the 2-column `SessionPanelLayout.TILES` grid.
 */
@Composable
internal fun SessionTileCard(
    label: String,
    value: String,
    icon: MochyIconName,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    isLit: Boolean = false,
    isToggleOn: Boolean = false,
    lampState: StatusLampState? = null,
    enabled: Boolean = true,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val tactile = LocalTactileEngine.current
    val tileShape = RoundedCornerShape(MochyRadius.Lg)

    val tileBg = if (isToggleOn) tokens.accentFill1 else tokens.fill1
    val circleBg = when {
        isToggleOn -> tokens.accent
        isLit -> tokens.accentFill1
        else -> tokens.surface.copy(alpha = 0.60f)
    }
    val iconTint = when {
        isToggleOn -> tokens.onAccent
        isLit -> tokens.accentInk
        else -> tokens.ink3
    }
    val valueColor = if (isToggleOn) tokens.accentInk else tokens.ink
    val contentAlpha = if (enabled) 1f else 0.45f

    Row(
        modifier = modifier
            .defaultMinSize(minHeight = 56.dp)
            .clip(tileShape)
            .background(tileBg, tileShape)
            .mochyClickable(
                enabled = enabled,
                role = Role.Button,
                feedback = if (isToggleOn) MochyPressFeedback.AccentFill else MochyPressFeedback.RaisedNeutralFill,
                shape = tileShape,
                onClick = {
                    tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                    onClick()
                },
            )
            .padding(10.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(
            modifier = Modifier
                .size(28.dp)
                .graphicsLayer { alpha = contentAlpha }
                .clip(CircleShape)
                .background(circleBg, CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            MochyHugeicon(name = icon, tint = iconTint, size = 16.dp)
        }

        Column(
            modifier = Modifier.weight(1f).graphicsLayer { alpha = contentAlpha },
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            MochyText(text = label, style = typography.meta, color = tokens.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Row(horizontalArrangement = Arrangement.spacedBy(5.dp), verticalAlignment = Alignment.CenterVertically) {
                if (lampState != null) StatusLamp(state = lampState)
                MochyText(
                    text = value,
                    style = typography.captionMedium,
                    color = valueColor,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    tabularNums = true,
                )
            }
        }
    }
}

/**
 * 2-column compact tile grid overview for `SessionPanelLayout.TILES` (`PNL-01`..`PNL-10`).
 */
@Composable
internal fun SessionPanelTilesOverview(
    config: SessionPanelConfig,
    enabledToolCount: Int,
    enabledSkillCount: Int,
    branchCount: Int,
    runningSubagentCount: Int,
    totalSubagentCount: Int,
    runningTaskCount: Int,
    totalTaskCount: Int,
    fileCount: Int,
    activeMonitorCount: Int,
    onSelectSection: (SessionPanelSection) -> Unit,
    onToggleEnvironmentLock: (Boolean) -> Unit,
) {
    val isAgentMode = config.workMode == WorkMode.AGENT
    val (envLabel, envLamp) = resolveEnvironmentTileSummary(
        sandboxes = config.sandboxes,
        pairedMachines = config.pairedMachines,
        branchEnv = config.branchEnv,
        hasSandbox = config.hasSandbox,
    )

    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            SessionTileCard(
                label = "环境",
                value = envLabel,
                icon = MochyIconName.Laptop,
                isLit = config.branchEnv.focusMachineId != null || config.branchEnv.focusWorldId != null,
                lampState = envLamp,
                enabled = isAgentMode,
                onClick = { onSelectSection(SessionPanelSection.Environment) },
                modifier = Modifier.weight(1f),
            )
            SessionTileCard(
                label = "锁定环境",
                value = if (config.isEnvironmentLocked) "已锁定 · 只读" else "未锁定",
                icon = MochyIconName.Lock,
                isToggleOn = config.isEnvironmentLocked && isAgentMode,
                enabled = isAgentMode && !config.isEnvironmentBusy,
                onClick = { onToggleEnvironmentLock(!config.isEnvironmentLocked) },
                modifier = Modifier.weight(1f),
            )
        }

        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            SessionTileCard(
                label = "能力",
                value = "$enabledToolCount 项已开",
                icon = MochyIconName.SlidersHorizontal,
                isLit = enabledToolCount > 0,
                enabled = isAgentMode,
                onClick = { onSelectSection(SessionPanelSection.Capabilities) },
                modifier = Modifier.weight(1f),
            )
            SessionTileCard(
                label = "Skills",
                value = if (enabledSkillCount > 0) "$enabledSkillCount 个已开" else "未开启",
                icon = MochyIconName.Layers,
                isLit = enabledSkillCount > 0,
                enabled = isAgentMode,
                onClick = { onSelectSection(SessionPanelSection.Skills) },
                modifier = Modifier.weight(1f),
            )
        }

        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            SessionTileCard(
                label = "分支",
                value = if (branchCount > 0) "$branchCount 条分支" else "主分支",
                icon = MochyIconName.GitBranch,
                isLit = branchCount > 1,
                onClick = { onSelectSection(SessionPanelSection.Branches) },
                modifier = Modifier.weight(1f),
            )
            SessionTileCard(
                label = "Monitor",
                value = if (activeMonitorCount > 0) "$activeMonitorCount 个运行中" else "无",
                icon = MochyIconName.Eye,
                isLit = activeMonitorCount > 0,
                lampState = if (activeMonitorCount > 0) StatusLampState.Run else null,
                onClick = { onSelectSection(SessionPanelSection.Monitors) },
                modifier = Modifier.weight(1f),
            )
        }

        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            SessionTileCard(
                label = "子 Agent",
                value = when {
                    runningSubagentCount > 0 -> "$runningSubagentCount 运行中"
                    totalSubagentCount > 0 -> "$totalSubagentCount 个"
                    else -> "无"
                },
                icon = MochyIconName.Workflow,
                isLit = runningSubagentCount > 0,
                lampState = if (runningSubagentCount > 0) StatusLampState.Run else null,
                onClick = { onSelectSection(SessionPanelSection.Subagents) },
                modifier = Modifier.weight(1f),
            )
            SessionTileCard(
                label = "后台任务",
                value = when {
                    runningTaskCount > 0 -> "$runningTaskCount 运行中"
                    totalTaskCount > 0 -> "$totalTaskCount 个"
                    else -> "无"
                },
                icon = MochyIconName.TerminalSquare,
                isLit = runningTaskCount > 0,
                lampState = if (runningTaskCount > 0) StatusLampState.Run else null,
                onClick = { onSelectSection(SessionPanelSection.Tasks) },
                modifier = Modifier.weight(1f),
            )
        }

        SessionTileCard(
            label = "上下文",
            value = formatUsageTileValue(config.pathUsage),
            icon = MochyIconName.BarChart3,
            isLit = config.pathUsage.hasData,
            onClick = { onSelectSection(SessionPanelSection.Usage) },
            modifier = Modifier.fillMaxWidth(),
        )

        SessionTileCard(
            label = "文件",
            value = if (fileCount > 0) "$fileCount 个" else "无",
            icon = MochyIconName.Folder,
            isLit = fileCount > 0,
            onClick = { onSelectSection(SessionPanelSection.Files) },
            modifier = Modifier.fillMaxWidth(),
        )

        if (!isAgentMode) {
            MochyText(
                text = "Chat 模式只对话，环境、能力和 Skills 不生效。",
                style = MochyTheme.typography.meta,
                color = MochyTheme.tokens.ink3,
                modifier = Modifier.padding(horizontal = 4.dp),
            )
        }
    }
}
