package com.mochy.android.features.environments

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPillOption
import com.mochy.android.designsystem.components.MochyPillToggle
import com.mochy.android.designsystem.components.MochyPillToggleStyle
import com.mochy.android.domain.workspace.PairedMachine
import com.mochy.android.domain.workspace.PortPreviewEntry
import com.mochy.android.domain.workspace.RemoteFileEntry
import com.mochy.android.domain.workspace.SandboxEnvironment
import com.mochy.android.domain.workspace.SandboxRuntimeState
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.stores.TerminalLineSelectionSnapshot
import com.mochy.android.stores.TerminalScrollState
import com.mochy.android.stores.TerminalSessionUiState

/**
 * Selected environment target rendered by [EnvironmentDetailPane].
 */
sealed interface SelectedEnvironmentTarget {
    val id: String
    val displayName: String

    data class Machine(val machine: PairedMachine) : SelectedEnvironmentTarget {
        override val id: String get() = machine.id
        override val displayName: String get() = machine.effectiveDisplayName
    }

    data class Sandbox(val sandbox: SandboxEnvironment) : SelectedEnvironmentTarget {
        override val id: String get() = sandbox.id
        override val displayName: String get() = sandbox.effectiveDisplayName
    }
}

enum class EnvironmentDetailTab(val label: String) {
    TERMINAL("终端"),
    FILES("文件"),
    PORTS("端口预览"),
}

/**
 * Master-detail environment pane with `StatusLamp` + `DeviceOsTag` header, wake/sleep/reset
 * lifecycle controls, and segmented `MochyPillToggle` switching across Terminal, Files, and Port
 * Previews. Predictive back is handled by the enclosing `MochyStackHost`.
 */
@Composable
fun EnvironmentDetailPane(
    target: SelectedEnvironmentTarget,
    terminalState: TerminalSessionUiState,
    remotePath: String,
    remoteFiles: List<RemoteFileEntry>,
    portPreviews: List<PortPreviewEntry>,
    isLoading: Boolean,
    showBackNavigation: Boolean,
    onBack: () -> Unit,
    onWake: (String) -> Unit,
    onSleep: (String) -> Unit,
    onRequestRename: (EnvironmentModalRequest.Rename) -> Unit,
    onRequestUnpair: (EnvironmentModalRequest.UnpairMachine) -> Unit,
    onRequestResetOrDelete: (EnvironmentModalRequest.ResetOrDelete) -> Unit,
    onConnectTerminal: (envId: String, cols: Int, rows: Int) -> Unit,
    onTerminalSendText: (String) -> Boolean,
    onTerminalSendRawBytes: (ByteArray) -> Boolean,
    onTerminalResize: (cols: Int, rows: Int) -> Unit,
    onTerminalToggleCtrl: () -> Unit,
    onTerminalToggleAlt: () -> Unit,
    onBrowseRemoteFiles: (envId: String, path: String) -> Unit,
    onOpenRemoteFilePreview: (envId: String, entry: RemoteFileEntry) -> Unit,
    onUploadRemoteFile: (envId: String, targetPath: String, bytes: ByteArray) -> Unit,
    onDeleteRemoteFile: (envId: String, path: String) -> Unit,
    onRefreshPortPreviews: (envId: String) -> Unit,
    onCreatePortPreview: (envId: String, port: Int, title: String, initialPath: String) -> Unit,
    onRevokePortPreview: (envId: String, previewId: String) -> Unit,
    onResolvePortOpenUrl: suspend (envId: String, previewId: String) -> String?,
    onOpenExternalUrl: (String) -> Unit,
    modifier: Modifier = Modifier,
    terminalScrollState: TerminalScrollState = TerminalScrollState(),
    onTerminalScrollStateChange: (scrollbackOffsetLines: Float, isPinnedToBottom: Boolean) -> Unit = { _, _ -> },
    onTerminalLineSelectionChange: ((TerminalLineSelectionSnapshot?) -> Unit)? = null,
    onClearTerminalError: () -> Unit = {},
    selectedEnvironmentId: String? = target.id,
    detailGeneration: Long = 0L,
    selectedWorkTabKey: String? = null,
    onSelectWorkTab: ((envId: String, tabKey: String) -> Unit)? = null,
    onReconnectTerminal: ((envId: String, cols: Int, rows: Int) -> Unit)? = null,
    showMasterToggle: Boolean = false,
    isMasterVisible: Boolean = true,
    onToggleMaster: (() -> Unit)? = null,
    onNavigateToBranch: ((String) -> Unit)? = null,
) {
    val tactile = LocalTactileEngine.current
    val isSelectionMatched = selectedEnvironmentId == target.id

    val showPortsTab = when (target) {
        is SelectedEnvironmentTarget.Sandbox -> true
        is SelectedEnvironmentTarget.Machine -> target.machine.machinePreview
    }
    val selectedTab = selectedWorkTabKey
        ?.let { key -> EnvironmentDetailTab.entries.firstOrNull { it.name == key } }
        ?.takeIf { it != EnvironmentDetailTab.PORTS || showPortsTab }
        ?: EnvironmentDetailTab.TERMINAL

    val isSleeping = target is SelectedEnvironmentTarget.Sandbox &&
        target.sandbox.state == SandboxRuntimeState.SLEEPING
    val isOffline = target is SelectedEnvironmentTarget.Machine && !target.machine.online
    val canRunLiveTools = !isSleeping && !isOffline

    LaunchedEffect(target.id, selectedTab, canRunLiveTools, isSelectionMatched) {
        if (!isSelectionMatched) return@LaunchedEffect
        when (selectedTab) {
            EnvironmentDetailTab.TERMINAL -> {
                if (canRunLiveTools) {
                    onConnectTerminal(target.id, terminalState.cols, terminalState.rows)
                }
            }
            EnvironmentDetailTab.FILES -> {
                if (canRunLiveTools) onBrowseRemoteFiles(target.id, remotePath)
            }
            EnvironmentDetailTab.PORTS -> {
                if (canRunLiveTools) onRefreshPortPreviews(target.id)
            }
        }
    }

    Column(modifier = modifier.fillMaxSize()) {
        EnvironmentDetailHeader(
            target = target,
            showBackNavigation = showBackNavigation,
            showMasterToggle = showMasterToggle,
            isMasterVisible = isMasterVisible,
            onToggleMaster = onToggleMaster,
            onBack = onBack,
            onWake = onWake,
            onSleep = onSleep,
            onRequestRename = onRequestRename,
            onRequestUnpair = onRequestUnpair,
            onRequestResetOrDelete = onRequestResetOrDelete,
            onNavigateToBranch = onNavigateToBranch,
        )

        val activePortCount = portPreviews.count { !it.expired }
        val options = buildList {
            add(MochyPillOption(EnvironmentDetailTab.TERMINAL, EnvironmentDetailTab.TERMINAL.label))
            add(MochyPillOption(EnvironmentDetailTab.FILES, EnvironmentDetailTab.FILES.label))
            if (showPortsTab) {
                add(
                    MochyPillOption(
                        value = EnvironmentDetailTab.PORTS,
                        label = EnvironmentDetailTab.PORTS.label,
                        trailingCount = activePortCount.takeIf { it > 0 }?.toString(),
                    ),
                )
            }
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyPillToggle(
                options = options,
                selectedValue = selectedTab,
                onSelect = { next ->
                    tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                    onSelectWorkTab?.invoke(target.id, next.name)
                },
                style = MochyPillToggleStyle.Standard,
            )
        }

        Box(modifier = Modifier.fillMaxWidth().weight(1f)) {
            when (selectedTab) {
                EnvironmentDetailTab.TERMINAL -> EnvironmentTerminalTabBody(
                    envId = target.id,
                    terminalState = terminalState,
                    isSleeping = isSleeping,
                    isOffline = isOffline,
                    onWake = if (target is SelectedEnvironmentTarget.Sandbox) ({ onWake(target.id) }) else null,
                    onReconnect = {
                        (onReconnectTerminal ?: onConnectTerminal).invoke(
                            target.id,
                            terminalState.cols,
                            terminalState.rows,
                        )
                    },
                    onSendText = onTerminalSendText,
                    onSendRawBytes = onTerminalSendRawBytes,
                    onResize = onTerminalResize,
                    onToggleCtrl = onTerminalToggleCtrl,
                    onToggleAlt = onTerminalToggleAlt,
                    initialScrollState = terminalScrollState,
                    onScrollStateChange = onTerminalScrollStateChange,
                    onLineSelectionChange = onTerminalLineSelectionChange,
                    onClearError = onClearTerminalError,
                )

                EnvironmentDetailTab.FILES -> EnvironmentFilesTab(
                    envId = target.id,
                    currentPath = remotePath,
                    entries = if (isSelectionMatched) remoteFiles else emptyList(),
                    isLoading = isLoading,
                    isSleeping = isSleeping,
                    isOffline = isOffline,
                    onBrowsePath = { path -> if (isSelectionMatched) onBrowseRemoteFiles(target.id, path) },
                    onRefresh = { if (isSelectionMatched) onBrowseRemoteFiles(target.id, remotePath) },
                    onOpenRemoteFilePreview = { entry -> if (isSelectionMatched) onOpenRemoteFilePreview(target.id, entry) },
                    onUploadFile = { path, bytes -> if (isSelectionMatched) onUploadRemoteFile(target.id, path, bytes) },
                    onDeleteFile = { capturedEnvId, path ->
                        if (isSelectionMatched && capturedEnvId == target.id) {
                            onDeleteRemoteFile(capturedEnvId, path)
                        }
                    },
                    selectedEnvironmentId = selectedEnvironmentId,
                    detailGeneration = detailGeneration,
                    onWakeEnvironment = if (target is SelectedEnvironmentTarget.Sandbox) {
                        { onWake(target.id) }
                    } else {
                        null
                    },
                )

                EnvironmentDetailTab.PORTS -> EnvironmentPortsTab(
                    previews = portPreviews,
                    isLoading = isLoading,
                    isSleeping = isSleeping,
                    isOffline = isOffline,
                    onRefresh = { onRefreshPortPreviews(target.id) },
                    onCreatePreview = { port, title, path -> onCreatePortPreview(target.id, port, title, path) },
                    onRevokePreview = { previewId -> onRevokePortPreview(target.id, previewId) },
                    onResolveOpenUrl = { previewId -> onResolvePortOpenUrl(target.id, previewId) },
                    onOpenExternalUrl = onOpenExternalUrl,
                )
            }
        }
    }
}
