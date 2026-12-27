package com.mochy.android.features.chat.panel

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
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.StatusLamp
import com.mochy.android.designsystem.components.StatusLampState
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.MonitorRecord
import com.mochy.android.domain.session.MonitorSchedule
import kotlinx.coroutines.delay

@Composable
internal fun SessionMonitorsSection(
    monitors: List<MonitorRecord>,
    onPauseMonitor: (String) -> Unit,
    onResumeMonitor: (String) -> Unit,
    onDeleteMonitor: (String) -> Unit,
) {
    var nowMs by remember { mutableLongStateOf(System.currentTimeMillis()) }
    var showFinished by remember { mutableStateOf(false) }

    // 30-second client-side cadence tick while panel is open (PNL-09).
    LaunchedEffect(Unit) {
        while (true) {
            delay(30_000L)
            nowMs = System.currentTimeMillis()
        }
    }

    val activeMonitors = remember(monitors) { monitors.filter { it.active } }
    val finishedMonitors = remember(monitors) { monitors.filterNot { it.active } }

    if (monitors.isEmpty()) {
        EmptySectionPlaceholder("没有运行中的 Monitor。")
        return
    }

    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        if (activeMonitors.isEmpty()) {
            EmptySectionPlaceholder("没有运行中的 Monitor。")
        } else {
            activeMonitors.forEach { monitor ->
                MonitorRowCard(
                    monitor = monitor,
                    nowMs = nowMs,
                    onPause = { onPauseMonitor(monitor.id) },
                    onResume = null,
                    onDelete = { onDeleteMonitor(monitor.id) },
                )
            }
        }
        if (finishedMonitors.isNotEmpty()) {
            CollapsibleFinishedHeader(
                count = finishedMonitors.size,
                expanded = showFinished,
                onToggle = { showFinished = !showFinished },
            )
            if (showFinished) {
                finishedMonitors.forEach { monitor ->
                    MonitorRowCard(
                        monitor = monitor,
                        nowMs = nowMs,
                        onPause = null,
                        onResume = { onResumeMonitor(monitor.id) },
                        onDelete = { onDeleteMonitor(monitor.id) },
                        modifier = Modifier.graphicsLayer { alpha = 0.70f },
                    )
                }
            }
        }
    }
}

@Composable
private fun MonitorRowCard(
    monitor: MonitorRecord,
    nowMs: Long,
    onPause: (() -> Unit)?,
    onResume: (() -> Unit)?,
    onDelete: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val scheduleText = remember(monitor, nowMs) {
        if (monitor.active) {
            MonitorSchedule.formatScheduleSummary(monitor, nowMs)
        } else {
            monitor.endReason?.chineseLabel ?: "已暂停"
        }
    }
    val rowShape = RoundedCornerShape(MochyRadius.Md)
    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(rowShape)
            .background(tokens.fill1, rowShape)
            .padding(horizontal = 12.dp, vertical = 10.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            StatusLamp(state = if (monitor.active) StatusLampState.Run else StatusLampState.Offline)
            MochyText(
                text = monitor.effectiveTitle,
                style = typography.captionMedium,
                color = tokens.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
        }
        if (scheduleText.isNotBlank()) {
            MochyText(
                text = scheduleText,
                style = typography.meta,
                color = if (monitor.active) tokens.ink2 else tokens.ink3,
                maxLines = 1,
                tabularNums = true,
            )
        }
        MochyText(
            text = monitor.checkModeSubtitle,
            style = typography.meta,
            color = tokens.ink3,
            maxLines = 1,
            tabularNums = true,
        )
        if (!monitor.lastError.isNullOrBlank()) {
            MochyText(
                text = monitor.lastError,
                style = typography.meta,
                color = tokens.dangerInk,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End),
        ) {
            if (onPause != null) {
                MochyButton(
                    text = "暂停",
                    onClick = onPause,
                    variant = MochyButtonVariant.Quiet,
                    size = MochyButtonSize.Sm,
                )
            }
            if (onResume != null) {
                MochyButton(
                    text = "恢复",
                    onClick = onResume,
                    variant = MochyButtonVariant.Quiet,
                    size = MochyButtonSize.Sm,
                )
            }
            MochyButton(
                text = "删除",
                onClick = onDelete,
                variant = MochyButtonVariant.GhostDanger,
                size = MochyButtonSize.Sm,
            )
        }
    }
}
