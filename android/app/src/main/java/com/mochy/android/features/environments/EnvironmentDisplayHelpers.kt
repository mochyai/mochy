package com.mochy.android.features.environments

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.key
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.StatusLampState
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.RemoteFileEntry
import com.mochy.android.domain.workspace.SandboxEnvironment
import com.mochy.android.domain.workspace.SandboxRuntimeState
import com.mochy.android.stores.EnvironmentsStore
import com.mochy.android.stores.TerminalSessionStore
import com.mochy.android.stores.TerminalSessionUiState
import com.mochy.android.stores.state.EnvironmentsUiState
import java.util.Locale

/**
 * Shared inline danger banner used across environment master/detail tabs.
 */
@Composable
internal fun EnvironmentErrorBanner(
    message: String?,
    modifier: Modifier = Modifier,
    onDismiss: (() -> Unit)? = null,
) {
    if (message.isNullOrBlank()) return
    val tokens = MochyTheme.tokens
    val errShape = RoundedCornerShape(MochyRadius.Md)
    Row(
        modifier = modifier
            .fillMaxWidth()
            .padding(horizontal = 16.dp, vertical = 4.dp)
            .clip(errShape)
            .background(tokens.dangerSoft, errShape)
            .padding(horizontal = 12.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(name = MochyIconName.AlertCircle, tint = tokens.dangerInk, size = 15.dp)
        MochyText(
            text = message,
            style = MochyTheme.typography.caption,
            color = tokens.dangerInk,
            modifier = Modifier.weight(1f),
        )
        if (onDismiss != null) {
            MochyIconButton(
                onClick = onDismiss,
                contentDescription = "关闭提示",
                size = MochyIconButtonSize.Sm,
            ) {
                MochyHugeicon(name = MochyIconName.X, tint = tokens.dangerInk, size = 14.dp)
            }
        }
    }
}

/**
 * Shared centered neutral state card for sleeping, offline, empty, or capability-disabled states.
 */
@Composable
internal fun EnvironmentCenteredStateCard(
    icon: MochyIconName,
    title: String,
    body: String,
    modifier: Modifier = Modifier,
    actionLabel: String? = null,
    actionVariant: MochyButtonVariant = MochyButtonVariant.Primary,
    onAction: (() -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val cardShape = RoundedCornerShape(MochyRadius.Lg)

    Box(
        modifier = modifier
            .fillMaxSize()
            .padding(24.dp),
        contentAlignment = Alignment.Center,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(cardShape)
                .background(tokens.fill1, cardShape)
                .padding(20.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            MochyHugeicon(name = icon, tint = tokens.ink3, size = 24.dp)
            MochyText(text = title, style = typography.bodyMedium, color = tokens.ink)
            if (body.isNotBlank()) {
                MochyText(text = body, style = typography.caption, color = tokens.ink2)
            }
            if (!actionLabel.isNullOrBlank() && onAction != null) {
                MochyButton(
                    text = actionLabel,
                    onClick = onAction,
                    variant = actionVariant,
                    size = MochyButtonSize.Md,
                )
            }
        }
    }
}

@Composable
internal fun EnvironmentDetailPaneWiring(
    target: SelectedEnvironmentTarget,
    envState: EnvironmentsUiState,
    terminalState: TerminalSessionUiState,
    environmentsStore: EnvironmentsStore,
    terminalSessionStore: TerminalSessionStore,
    showBackNavigation: Boolean,
    onBack: () -> Unit,
    onRequestModal: (EnvironmentModalRequest) -> Unit,
    onOpenRemoteFilePreview: (envId: String, entry: RemoteFileEntry) -> Unit,
    onOpenExternalUrl: (String) -> Unit,
    onNavigateToBranch: ((String) -> Unit)?,
    showMasterToggle: Boolean = false,
    isMasterVisible: Boolean = true,
    onToggleMaster: (() -> Unit)? = null,
) {
    val isSelectionMatched = envState.selectedEnvironmentId == target.id
    key(target.id) {
        EnvironmentDetailPane(
            target = target,
            terminalState = terminalState,
            remotePath = envState.remotePath,
            remoteFiles = if (isSelectionMatched) envState.remoteFiles else emptyList(),
            portPreviews = if (isSelectionMatched) envState.portPreviews else emptyList(),
            isLoading = envState.isLoading,
            showBackNavigation = showBackNavigation,
            onBack = onBack,
            onWake = { environmentsStore.wake(it) },
            onSleep = { environmentsStore.sleep(it) },
            onRequestRename = onRequestModal,
            onRequestUnpair = onRequestModal,
            onRequestResetOrDelete = onRequestModal,
            onConnectTerminal = { envId, cols, rows -> terminalSessionStore.ensureConnected(envId, cols, rows) },
            onTerminalSendText = { terminalSessionStore.sendText(it) },
            onTerminalSendRawBytes = { terminalSessionStore.sendRawBytes(it) },
            onTerminalResize = { cols, rows -> terminalSessionStore.resize(cols, rows) },
            onTerminalToggleCtrl = { terminalSessionStore.toggleCtrl() },
            onTerminalToggleAlt = { terminalSessionStore.toggleAlt() },
            terminalScrollState = terminalSessionStore.scrollStateFor(target.id, terminalState.sessionGeneration),
            onTerminalScrollStateChange = { offsetLines, pinned ->
                terminalSessionStore.updateScrollState(target.id, terminalState.sessionGeneration, offsetLines, pinned)
            },
            onTerminalLineSelectionChange = { selection ->
                terminalSessionStore.updateLineSelection(target.id, terminalState.sessionGeneration, selection)
            },
            onClearTerminalError = { terminalSessionStore.clearError() },
            onBrowseRemoteFiles = { envId, path ->
                if (environmentsStore.state.value.selectedEnvironmentId == target.id && envId == target.id) {
                    environmentsStore.browseRemoteFiles(envId, path)
                }
            },
            onOpenRemoteFilePreview = onOpenRemoteFilePreview,
            onUploadRemoteFile = { envId, path, bytes ->
                if (environmentsStore.state.value.selectedEnvironmentId == target.id && envId == target.id) {
                    environmentsStore.writeRemoteFile(envId, path, bytes)
                }
            },
            onDeleteRemoteFile = { envId, path ->
                if (environmentsStore.state.value.selectedEnvironmentId == target.id && envId == target.id) {
                    environmentsStore.deleteRemoteFile(envId, path)
                }
            },
            onRefreshPortPreviews = { envId -> environmentsStore.refreshPortPreviews(envId) },
            onCreatePortPreview = { envId, port, title, path ->
                environmentsStore.createPortPreview(envId, port, title, path)
            },
            onRevokePortPreview = { envId, previewId -> environmentsStore.revokePortPreview(envId, previewId) },
            onResolvePortOpenUrl = { envId, previewId -> environmentsStore.resolvePortOpenUrl(envId, previewId) },
            onOpenExternalUrl = onOpenExternalUrl,
            selectedEnvironmentId = envState.selectedEnvironmentId,
            detailGeneration = envState.detailGeneration,
            selectedWorkTabKey = envState.selectedWorkTabByEnvId[target.id],
            onSelectWorkTab = { envId, tabKey -> environmentsStore.setSelectedWorkTab(envId, tabKey) },
            onReconnectTerminal = { envId, cols, rows -> terminalSessionStore.connect(envId, cols, rows) },
            showMasterToggle = showMasterToggle,
            isMasterVisible = isMasterVisible,
            onToggleMaster = onToggleMaster,
            onNavigateToBranch = onNavigateToBranch,
        )
    }
}

internal fun resolveSelectedEnvironmentTarget(state: EnvironmentsUiState): SelectedEnvironmentTarget? {
    val selectedId = state.selectedEnvironmentId ?: return null
    state.pairedMachines.firstOrNull { it.id == selectedId }?.let { return SelectedEnvironmentTarget.Machine(it) }
    state.sandboxes.firstOrNull { it.id == selectedId }?.let { return SelectedEnvironmentTarget.Sandbox(it) }
    return null
}

internal fun sandboxLampState(sandbox: SandboxEnvironment): StatusLampState = when {
    sandbox.hasActiveHolds -> StatusLampState.Run
    sandbox.state == SandboxRuntimeState.RUNNING -> StatusLampState.Ok
    sandbox.state == SandboxRuntimeState.SLEEPING -> StatusLampState.Warn
    sandbox.state == SandboxRuntimeState.STARTING || sandbox.state == SandboxRuntimeState.STOPPING ->
        StatusLampState.Run
    else -> StatusLampState.Offline
}

internal fun sandboxStatusLabel(sandbox: SandboxEnvironment): String = when {
    sandbox.hasActiveHolds -> sandbox.activeHoldsChineseSummary
    sandbox.state == SandboxRuntimeState.RUNNING -> "运行中"
    sandbox.state == SandboxRuntimeState.SLEEPING -> "已休眠"
    sandbox.state == SandboxRuntimeState.STARTING -> "启动中"
    sandbox.state == SandboxRuntimeState.STOPPING -> "停止中"
    else -> "已销毁"
}

internal fun formatByteSize(bytes: Long): String = when {
    bytes < 1024L -> "$bytes B"
    bytes < 1024L * 1024L -> String.format(Locale.US, "%.1f KB", bytes / 1024.0)
    bytes < 1024L * 1024L * 1024L -> String.format(Locale.US, "%.1f MB", bytes / (1024.0 * 1024.0))
    else -> String.format(Locale.US, "%.2f GB", bytes / (1024.0 * 1024.0 * 1024.0))
}

internal data class RemoteBreadcrumbSegment(val label: String, val fullPath: String)

internal fun buildRemotePathSegments(path: String): List<RemoteBreadcrumbSegment> {
    val parts = path.trim().ifBlank { "/" }.split('/').filter { it.isNotEmpty() }
    val out = ArrayList<RemoteBreadcrumbSegment>(parts.size + 1)
    out += RemoteBreadcrumbSegment(label = "/", fullPath = "/")
    var acc = ""
    for (part in parts) {
        acc = "$acc/$part"
        out += RemoteBreadcrumbSegment(label = part, fullPath = acc)
    }
    return out
}

internal fun joinRemoteFilePath(dir: String, fileName: String): String {
    val cleanDir = dir.trimEnd('/')
    return if (cleanDir.isEmpty()) "/$fileName" else "$cleanDir/$fileName"
}

internal fun resolveRemoteEntryIcon(
    entry: RemoteFileEntry,
    accentInk: Color,
    okInk: Color,
    runInk: Color,
    ink2: Color,
): Pair<MochyIconName, Color> {
    if (entry.isDir) return MochyIconName.Folder to accentInk
    return when (entry.name.substringAfterLast('.', "").lowercase(Locale.ROOT)) {
        "png", "jpg", "jpeg", "webp", "gif", "svg" -> MochyIconName.Image to okInk
        "kt", "java", "go", "ts", "tsx", "js", "py", "rs", "json", "yaml", "yml", "toml", "sh", "sql" ->
            MochyIconName.Code2 to runInk
        "md", "txt", "log", "csv" -> MochyIconName.FileText to ink2
        else -> MochyIconName.File to ink2
    }
}
