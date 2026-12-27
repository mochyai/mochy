package com.mochy.android.features.environments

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
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySheetScaffold
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.RemoteFileEntry
import com.mochy.android.domain.workspace.SandboxRuntimeState

/**
 * Secondary-click and long-press action sheet for an environment master row.
 */
@Composable
internal fun EnvironmentRowActionSheet(
    target: SelectedEnvironmentTarget?,
    onOpen: (String) -> Unit,
    onWake: (String) -> Unit,
    onSleep: (String) -> Unit,
    onRequestModal: (EnvironmentModalRequest) -> Unit,
    onNavigateToBranch: ((String) -> Unit)?,
    onDismiss: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography

    MochySheetScaffold(
        visible = target != null,
        onDismissRequest = onDismiss,
        sheetTitle = target?.displayName ?: "环境操作",
    ) {
        if (target != null) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .verticalScroll(rememberScrollState())
                    .padding(start = 12.dp, end = 12.dp, top = 2.dp, bottom = 14.dp),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                MochyText(
                    text = target.displayName,
                    style = typography.heading,
                    color = tokens.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.padding(horizontal = 8.dp, vertical = 6.dp),
                )

                EnvSheetActionRow(
                    icon = MochyIconName.Terminal,
                    label = "打开环境",
                    onClick = {
                        onDismiss()
                        onOpen(target.id)
                    },
                )

                when (target) {
                    is SelectedEnvironmentTarget.Sandbox -> {
                        val sb = target.sandbox
                        if (sb.state == SandboxRuntimeState.SLEEPING) {
                            EnvSheetActionRow(
                                icon = MochyIconName.Play,
                                label = "唤醒环境",
                                onClick = {
                                    onDismiss()
                                    onWake(sb.id)
                                },
                            )
                        } else if (sb.state == SandboxRuntimeState.RUNNING) {
                            EnvSheetActionRow(
                                icon = MochyIconName.Moon,
                                label = "休眠环境",
                                onClick = {
                                    onDismiss()
                                    onSleep(sb.id)
                                },
                            )
                        }
                        if (!sb.isEphemeral) {
                            EnvSheetActionRow(
                                icon = MochyIconName.Pencil,
                                label = "重命名环境",
                                onClick = {
                                    onDismiss()
                                    onRequestModal(
                                        EnvironmentModalRequest.Rename(sb.id, sb.effectiveDisplayName, isMachine = false),
                                    )
                                },
                            )
                        } else if (!sb.sourceBranchId.isNullOrBlank() && onNavigateToBranch != null) {
                            EnvSheetActionRow(
                                icon = MochyIconName.ArrowUpRight,
                                label = "打开所属对话",
                                onClick = {
                                    onDismiss()
                                    onNavigateToBranch(sb.sourceBranchId)
                                },
                            )
                        }
                        Box(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(vertical = 4.dp, horizontal = 8.dp)
                                .height(0.5.dp)
                                .background(tokens.line),
                        )
                        EnvSheetActionRow(
                            icon = MochyIconName.Trash2,
                            label = "销毁环境",
                            danger = true,
                            onClick = {
                                onDismiss()
                                onRequestModal(
                                    EnvironmentModalRequest.ResetOrDelete(sb.id, sb.effectiveDisplayName, sb.isEphemeral),
                                )
                            },
                        )
                    }

                    is SelectedEnvironmentTarget.Machine -> {
                        val m = target.machine
                        if (!m.isLocalHost) {
                            EnvSheetActionRow(
                                icon = MochyIconName.Pencil,
                                label = "重命名设备",
                                onClick = {
                                    onDismiss()
                                    onRequestModal(
                                        EnvironmentModalRequest.Rename(m.id, m.effectiveDisplayName, isMachine = true),
                                    )
                                },
                            )
                            Box(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .padding(vertical = 4.dp, horizontal = 8.dp)
                                    .height(0.5.dp)
                                    .background(tokens.line),
                            )
                            EnvSheetActionRow(
                                icon = MochyIconName.Unlink,
                                label = "解绑设备",
                                danger = true,
                                onClick = {
                                    onDismiss()
                                    onRequestModal(
                                        EnvironmentModalRequest.UnpairMachine(m.id, m.effectiveDisplayName),
                                    )
                                },
                            )
                        }
                    }
                }
            }
        }
    }
}

/**
 * Secondary-click and long-press action sheet for a remote file entry inside [EnvironmentFilesTab].
 */
@Composable
internal fun RemoteFileActionSheet(
    entry: RemoteFileEntry?,
    onOpen: (RemoteFileEntry) -> Unit,
    onCopyPath: (RemoteFileEntry) -> Unit,
    onRequestDelete: (RemoteFileEntry) -> Unit,
    onDismiss: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography

    MochySheetScaffold(
        visible = entry != null,
        onDismissRequest = onDismiss,
        sheetTitle = entry?.name ?: "文件操作",
    ) {
        if (entry != null) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .verticalScroll(rememberScrollState())
                    .padding(start = 12.dp, end = 12.dp, top = 2.dp, bottom = 14.dp),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                Column(
                    modifier = Modifier.padding(horizontal = 8.dp, vertical = 6.dp),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    MochyText(
                        text = entry.name,
                        style = typography.heading,
                        color = tokens.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    MochyText(
                        text = entry.path,
                        style = typography.metaMono,
                        color = tokens.ink3,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }

                EnvSheetActionRow(
                    icon = if (entry.isDir) MochyIconName.FolderOpen else MochyIconName.Eye,
                    label = if (entry.isDir) "打开文件夹" else "预览文件",
                    onClick = {
                        onDismiss()
                        onOpen(entry)
                    },
                )
                EnvSheetActionRow(
                    icon = MochyIconName.Copy,
                    label = "复制路径",
                    onClick = {
                        onDismiss()
                        onCopyPath(entry)
                    },
                )
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(vertical = 4.dp, horizontal = 8.dp)
                        .height(0.5.dp)
                        .background(tokens.line),
                )
                EnvSheetActionRow(
                    icon = MochyIconName.Trash2,
                    label = "删除",
                    danger = true,
                    onClick = {
                        onDismiss()
                        onRequestDelete(entry)
                    },
                )
            }
        }
    }
}

@Composable
private fun EnvSheetActionRow(
    icon: MochyIconName,
    label: String,
    onClick: () -> Unit,
    danger: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val fg = if (danger) tokens.dangerInk else tokens.ink
    val iconTint = if (danger) tokens.dangerInk else tokens.ink2
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 44.dp)
            .mochyClickable(
                role = Role.Button,
                feedback = MochyPressFeedback.NeutralFill,
                shape = RoundedCornerShape(MochyRadius.Md),
                onClick = onClick,
            )
            .padding(horizontal = 10.dp, vertical = 10.dp),
        horizontalArrangement = Arrangement.spacedBy(12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(name = icon, tint = iconTint, size = 18.dp)
        MochyText(
            text = label,
            style = MochyTheme.typography.body,
            color = fg,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}
