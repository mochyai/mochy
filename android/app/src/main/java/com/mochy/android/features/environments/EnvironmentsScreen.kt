package com.mochy.android.features.environments

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.RemoteFileEntry
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.navigation.MochyPageHeader
import com.mochy.android.shared.navigation.MochyRegularSplitLayout
import com.mochy.android.shared.navigation.MochyStackHost
import com.mochy.android.shared.navigation.RegularCollapsedGlassNavCapsule
import com.mochy.android.stores.CapabilitiesStore
import com.mochy.android.stores.EnvironmentsStore
import com.mochy.android.stores.TerminalSessionStore
import com.mochy.android.stores.state.EnvironmentsUiState
import com.mochy.android.stores.state.PairingStatusUiState
import kotlinx.coroutines.delay

private const val CATALOG_POLL_INTERVAL_MS: Long = 15_000L

/**
 * Capability-gated master-detail Environments feature screen composing `MochyPageHeader`,
 * three-section environment list (online paired machines / cloud sandboxes / offline devices),
 * `EnvironmentDetailPane` (native ANSI Canvas terminal, remote files, port previews),
 * `PairingSheet`, and lifecycle / `409 world_busy` modals.
 */
@Composable
fun EnvironmentsScreen(
    environmentsStore: EnvironmentsStore,
    terminalSessionStore: TerminalSessionStore,
    capabilitiesStore: CapabilitiesStore,
    onOpenRemoteFilePreview: (envId: String, entry: RemoteFileEntry) -> Unit,
    onOpenExternalUrl: (String) -> Unit,
    modifier: Modifier = Modifier,
    onOpenPairingSheet: () -> Unit = {},
    onNavigateToBranch: ((String) -> Unit)? = null,
    isMasterVisible: Boolean = !LocalMochyAdaptiveMetrics.current.prefersOverlayMasterWhenExpanded,
    onToggleMaster: () -> Unit = {},
    onDismissOverlayMaster: () -> Unit = {},
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val tactile = LocalTactileEngine.current
    val metrics = LocalMochyAdaptiveMetrics.current

    val envState by environmentsStore.state.collectAsStateWithLifecycle()
    val terminalState by terminalSessionStore.state.collectAsStateWithLifecycle()
    val capState by capabilitiesStore.state.collectAsStateWithLifecycle()

    val capabilities = capState.capabilities
    val environmentsEnabled = capabilities?.showEnvironmentsTab != false
    val canPairMachine = capabilities?.machinesEnabled != false

    var isDetailOpenOnCompact by rememberSaveable { mutableStateOf(false) }
    var activeModal by remember { mutableStateOf<EnvironmentModalRequest?>(null) }
    var actionMenuTarget by remember { mutableStateOf<SelectedEnvironmentTarget?>(null) }

    val isWideLayout = metrics.isRegularShell
    val useOverlayMaster = isWideLayout && metrics.prefersOverlayMasterWhenExpanded
    val showMasterToggle = isWideLayout && (!isMasterVisible || useOverlayMaster)

    LaunchedEffect(environmentsEnabled) {
        if (!environmentsEnabled) return@LaunchedEffect
        while (true) {
            environmentsStore.refreshCatalog()
            delay(CATALOG_POLL_INTERVAL_MS)
        }
    }

    val selectedTarget = remember(envState.selectedEnvironmentId, envState.pairedMachines, envState.sandboxes) {
        resolveSelectedEnvironmentTarget(envState)
    }

    LaunchedEffect(isWideLayout, selectedTarget?.id) {
        if (isWideLayout && selectedTarget != null) {
            isDetailOpenOnCompact = true
        } else if (selectedTarget == null) {
            isDetailOpenOnCompact = false
        }
    }

    LaunchedEffect(envState.pairingStatus) {
        if (envState.pairingStatus is PairingStatusUiState.Paired) {
            tactile?.trigger(TactileBoundary.RUN_ENDED)
        }
    }

    val selectEnvironmentWithTerminalSwitch: (String) -> Unit = { id ->
        val prevId = envState.selectedEnvironmentId
        if (prevId != null && prevId != id) {
            terminalSessionStore.disconnectTerminalOnUserLeave(prevId)
        }
        environmentsStore.selectEnvironment(id)
        isDetailOpenOnCompact = true
        if (useOverlayMaster) onDismissOverlayMaster()
    }

    Box(
        modifier = modifier.fillMaxSize(),
    ) {
        if (!environmentsEnabled) {
            Column(modifier = Modifier.fillMaxSize()) {
                MochyPageHeader(title = "环境", applyStatusBarPadding = !isWideLayout)
                EnvironmentCenteredStateCard(
                    icon = MochyIconName.Server,
                    title = "环境功能未启用",
                    body = "当前服务器尚未开启云端沙箱或电脑配对能力。",
                    actionLabel = "重新检测",
                    actionVariant = MochyButtonVariant.Quiet,
                    onAction = { capabilitiesStore.refreshAsync() },
                    modifier = Modifier.weight(1f),
                )
            }
            return@Box
        }

        if (isWideLayout) {
            MochyRegularSplitLayout(
                metrics = metrics,
                isMasterVisible = isMasterVisible,
                onDismissOverlayMaster = onDismissOverlayMaster,
                useOverlayMaster = useOverlayMaster,
                masterPane = { masterModifier ->
                    MasterPaneColumn(
                        envState = envState,
                        canPairMachine = canPairMachine,
                        highlightSelectedRow = true,
                        isRegularShell = true,
                        onRefresh = { environmentsStore.refreshCatalog() },
                        onOpenPairing = onOpenPairingSheet,
                        onSelectEnvironment = selectEnvironmentWithTerminalSwitch,
                        onOpenEnvironmentActions = { actionMenuTarget = it },
                        modifier = masterModifier,
                    )
                },
                detailContent = {
                    if (selectedTarget != null) {
                        EnvironmentDetailPaneWiring(
                            target = selectedTarget,
                            envState = envState,
                            terminalState = terminalState,
                            environmentsStore = environmentsStore,
                            terminalSessionStore = terminalSessionStore,
                            showBackNavigation = false,
                            showMasterToggle = showMasterToggle,
                            isMasterVisible = isMasterVisible,
                            onToggleMaster = if (showMasterToggle) onToggleMaster else null,
                            onBack = {},
                            onRequestModal = { activeModal = it },
                            onOpenRemoteFilePreview = onOpenRemoteFilePreview,
                            onOpenExternalUrl = onOpenExternalUrl,
                            onNavigateToBranch = onNavigateToBranch,
                        )
                    } else {
                        Column(modifier = Modifier.fillMaxSize()) {
                            if (showMasterToggle) {
                                MochyPageHeader(
                                    title = "环境",
                                    applyStatusBarPadding = false,
                                    leadingContent = {
                                        RegularCollapsedGlassNavCapsule()
                                    },
                                )
                            }
                            Box(modifier = Modifier.weight(1f).fillMaxSize(), contentAlignment = Alignment.Center) {
                                MochyText(
                                    text = "从左侧选择一个环境查看终端、文件与端口预览",
                                    style = typography.caption,
                                    color = tokens.ink3,
                                )
                            }
                        }
                    }
                },
            )
        } else {
            val stackEntries = if (isDetailOpenOnCompact && selectedTarget != null) {
                listOf("env_master", "env_detail:${selectedTarget.id}")
            } else {
                listOf("env_master")
            }
            MochyStackHost(
                entries = stackEntries,
                keyOf = { it },
                onPop = { isDetailOpenOnCompact = false },
            ) { entry, _ ->
                if (entry == "env_master" || selectedTarget == null) {
                    MasterPaneColumn(
                        envState = envState,
                        canPairMachine = canPairMachine,
                        highlightSelectedRow = false,
                        isRegularShell = false,
                        onRefresh = { environmentsStore.refreshCatalog() },
                        onOpenPairing = onOpenPairingSheet,
                        onSelectEnvironment = selectEnvironmentWithTerminalSwitch,
                        onOpenEnvironmentActions = { actionMenuTarget = it },
                        modifier = Modifier.fillMaxSize(),
                    )
                } else {
                    EnvironmentDetailPaneWiring(
                        target = selectedTarget,
                        envState = envState,
                        terminalState = terminalState,
                        environmentsStore = environmentsStore,
                        terminalSessionStore = terminalSessionStore,
                        showBackNavigation = true,
                        onBack = { isDetailOpenOnCompact = false },
                        onRequestModal = { activeModal = it },
                        onOpenRemoteFilePreview = onOpenRemoteFilePreview,
                        onOpenExternalUrl = onOpenExternalUrl,
                        onNavigateToBranch = onNavigateToBranch,
                    )
                }
            }
        }

        EnvironmentRowActionSheet(
            target = actionMenuTarget,
            onOpen = selectEnvironmentWithTerminalSwitch,
            onWake = { environmentsStore.wake(it) },
            onSleep = { environmentsStore.sleep(it) },
            onRequestModal = { activeModal = it },
            onNavigateToBranch = onNavigateToBranch,
            onDismiss = { actionMenuTarget = null },
        )

        EnvironmentLifecycleModals(
            activeModal = activeModal,
            worldBusyConflict = envState.worldBusyConflict,
            onConfirmRename = { id, isMachine, newName ->
                activeModal = null
                if (isMachine) environmentsStore.renameMachine(id, newName)
                else environmentsStore.renameEnvironment(id, newName)
            },
            onConfirmUnpair = { machineId ->
                activeModal = null
                environmentsStore.unpairMachine(machineId)
            },
            onConfirmResetOrDelete = { envId ->
                activeModal = null
                environmentsStore.resetOrDelete(envId)
            },
            onDismissModal = { activeModal = null },
            onDismissWorldBusy = { environmentsStore.dismissWorldBusy() },
        )
    }
}

@Composable
private fun MasterPaneColumn(
    envState: EnvironmentsUiState,
    canPairMachine: Boolean,
    highlightSelectedRow: Boolean,
    isRegularShell: Boolean,
    onRefresh: () -> Unit,
    onOpenPairing: () -> Unit,
    onSelectEnvironment: (String) -> Unit,
    onOpenEnvironmentActions: (SelectedEnvironmentTarget) -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    Column(modifier = modifier) {
        if (isRegularShell) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(start = 12.dp, end = 12.dp, top = 2.dp, bottom = 2.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp, Alignment.End),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (canPairMachine) {
                    MochyButton(
                        text = "+ 配对电脑",
                        onClick = onOpenPairing,
                        variant = MochyButtonVariant.Quiet,
                        size = MochyButtonSize.Sm,
                        modifier = Modifier.weight(1f),
                    )
                }
                MochyIconButton(onClick = onRefresh, contentDescription = "刷新环境列表", size = MochyIconButtonSize.Sm) {
                    MochyHugeicon(name = MochyIconName.RefreshCw, tint = tokens.ink2, size = 16.dp)
                }
            }
        } else {
            MochyPageHeader(
                title = "环境",
                applyStatusBarPadding = true,
                actions = {
                    MochyIconButton(onClick = onRefresh, contentDescription = "刷新环境列表", size = MochyIconButtonSize.Sm) {
                        MochyHugeicon(name = MochyIconName.RefreshCw, tint = tokens.ink2, size = 16.dp)
                    }
                    if (canPairMachine) {
                        MochyButton(
                            text = "+ 配对电脑",
                            onClick = onOpenPairing,
                            variant = MochyButtonVariant.Quiet,
                            size = MochyButtonSize.Sm,
                        )
                    }
                },
            )
        }
        EnvironmentErrorBanner(message = envState.errorMessage)
        EnvironmentsMasterList(
            pairedMachines = envState.pairedMachines,
            sandboxes = envState.sandboxes,
            selectedEnvironmentId = envState.selectedEnvironmentId,
            highlightSelectedRow = highlightSelectedRow,
            isRegularShell = isRegularShell,
            isLoading = envState.isLoading,
            canPairMachine = canPairMachine,
            onSelectEnvironment = onSelectEnvironment,
            onOpenEnvironmentActions = onOpenEnvironmentActions,
            onOpenPairingSheet = onOpenPairing,
            modifier = Modifier.weight(1f),
        )
    }
}
