package com.mochy.android.features.sidebar

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySheetScaffold
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.EscapePriority
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.auth.ServerProfile
import com.mochy.android.domain.auth.ServerUrlNormalizer
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

/**
 * Layer-3 bottom sheet rendered via [MochySheetScaffold] when the user taps the multi-server pill.
 */
@Composable
fun ServerSwitcherSheet(
    visible: Boolean,
    servers: List<ServerProfile>,
    activeServerId: String?,
    onSelectServer: (ServerProfile) -> Unit,
    onAddServer: (() -> Unit)?,
    onDismissRequest: () -> Unit,
    modifier: Modifier = Modifier,
    escapePriority: Int = EscapePriority.SHEET,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val tactile = LocalTactileEngine.current

    MochySheetScaffold(
        visible = visible,
        onDismissRequest = onDismissRequest,
        sheetTitle = "切换服务器",
        escapePriority = escapePriority,
        modifier = modifier,
    ) {
        Column(
            modifier = Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, top = 4.dp, bottom = 16.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            MochyText(
                text = "切换服务器",
                style = typography.heading,
                color = tokens.ink,
                modifier = Modifier.padding(horizontal = 4.dp, vertical = 4.dp),
            )

            Column(
                modifier = Modifier
                    .weight(1f, fill = false)
                    .fillMaxWidth()
                    .verticalScroll(rememberScrollState()),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                servers.forEach { profile ->
                    val isActive = profile.id == activeServerId
                    val rowShape = RoundedCornerShape(MochyRadius.Lg)
                    val host = remember(profile.baseUrl) { ServerUrlNormalizer.displayHost(profile.baseUrl) }
                    val subtitle = remember(host, profile.lastUserLabel) {
                        listOfNotNull(
                            host.takeIf { it.isNotBlank() && it != profile.effectiveLabel },
                            profile.lastUserLabel?.takeIf { it.isNotBlank() },
                        ).joinToString(" · ").ifBlank { host }
                    }

                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .defaultMinSize(minHeight = 52.dp)
                            .clip(rowShape)
                            .background(if (isActive) tokens.selectedSurface else tokens.fill1, rowShape)
                            .mochyClickable(feedback = MochyPressFeedback.NeutralFill, shape = rowShape) {
                                if (!isActive) {
                                    tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                                    onSelectServer(profile)
                                }
                                onDismissRequest()
                            }
                            .padding(horizontal = 14.dp, vertical = 8.dp),
                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                            MochyText(profile.effectiveLabel, style = typography.bodyMedium, color = tokens.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            if (subtitle.isNotBlank()) {
                                MochyText(subtitle, style = typography.caption, color = tokens.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            }
                        }
                        if (isActive) {
                            MochyHugeicon(MochyIconName.Check, tint = tokens.accentInk, size = 16.dp, contentDescription = "当前服务器")
                        }
                    }
                }
            }

            if (onAddServer != null) {
                Box(modifier = Modifier.fillMaxWidth().padding(vertical = 2.dp).height(1.dp).background(tokens.line))
                val addShape = RoundedCornerShape(MochyRadius.Md)
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .defaultMinSize(minHeight = 44.dp)
                        .clip(addShape)
                        .mochyClickable(feedback = MochyPressFeedback.NeutralFill, shape = addShape) {
                            onDismissRequest()
                            onAddServer()
                        }
                        .padding(horizontal = 12.dp, vertical = 8.dp),
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    MochyHugeicon(MochyIconName.Plus, tint = tokens.accentInk, size = 16.dp)
                    MochyText("添加服务器…", style = typography.bodyMedium, color = tokens.accentInk)
                }
            }
        }
    }
}
