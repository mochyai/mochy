package com.mochy.android.stores.state

import com.mochy.android.domain.workspace.MachinePairingPreview
import com.mochy.android.domain.workspace.PairedMachine
import com.mochy.android.domain.workspace.PortPreviewEntry
import com.mochy.android.domain.workspace.RemoteFileEntry
import com.mochy.android.domain.workspace.SandboxEnvironment
import com.mochy.android.domain.workspace.WorldBusyConflict

/**
 * Typed progress state for the three-step desktop pairing workflow.
 */
sealed interface PairingStatusUiState {
    data object Idle : PairingStatusUiState

    data object Verifying : PairingStatusUiState

    data class PreviewReady(val preview: MachinePairingPreview) : PairingStatusUiState

    data object Confirming : PairingStatusUiState

    data class Paired(val displayName: String) : PairingStatusUiState

    data class Failed(val message: String) : PairingStatusUiState
}

/**
 * Domain-level pairing wizard step derived from [EnvironmentsUiState].
 */
enum class PairingWizardStep {
    ENTER_CODE,
    CONFIRM_HOST,
    POLLING_ONLINE,
}

/**
 * Pure UI-ready projection of the pairing wizard so root overlays do not duplicate step derivation.
 */
data class PairingWizardProjection(
    val step: PairingWizardStep = PairingWizardStep.ENTER_CODE,
    val statusMessage: String? = null,
    val errorMessage: String? = null,
    val isSubmitting: Boolean = false,
    val isPolling: Boolean = false,
    val isCompleted: Boolean = false,
) {
    companion object {
        fun from(
            state: EnvironmentsUiState,
            forceEnterStep: Boolean = false,
        ): PairingWizardProjection {
            val status = state.pairingStatus
            val step = when {
                forceEnterStep -> PairingWizardStep.ENTER_CODE
                status is PairingStatusUiState.PreviewReady -> PairingWizardStep.CONFIRM_HOST
                status is PairingStatusUiState.Confirming || status is PairingStatusUiState.Paired ->
                    PairingWizardStep.POLLING_ONLINE
                else -> PairingWizardStep.ENTER_CODE
            }
            val completedName = (status as? PairingStatusUiState.Paired)?.displayName
            return PairingWizardProjection(
                step = step,
                statusMessage = completedName?.takeIf { it.isNotBlank() }?.let { "已成功配对 $it" },
                errorMessage = (status as? PairingStatusUiState.Failed)?.message,
                isSubmitting = status is PairingStatusUiState.Verifying || status is PairingStatusUiState.Confirming,
                isPolling = status is PairingStatusUiState.Confirming,
                isCompleted = status is PairingStatusUiState.Paired,
            )
        }
    }
}

/**
 * Immutable UI snapshot for cloud sandboxes, paired machines, remote files, port previews,
 * busy-hold conflicts, and machine pairing.
 */
data class EnvironmentsUiState(
    val sandboxes: List<SandboxEnvironment> = emptyList(),
    val pairedMachines: List<PairedMachine> = emptyList(),
    val selectedEnvironmentId: String? = null,
    val detailGeneration: Long = 0L,
    val selectedWorkTabByEnvId: Map<String, String> = emptyMap(),
    val remotePath: String = "/",
    val remoteFiles: List<RemoteFileEntry> = emptyList(),
    val portPreviews: List<PortPreviewEntry> = emptyList(),
    val worldBusyConflict: WorldBusyConflict? = null,
    val pairingCode: String = "",
    val pairingCommand: String = "",
    val pairingPreview: MachinePairingPreview? = null,
    val pairingStatus: PairingStatusUiState = PairingStatusUiState.Idle,
    val isLoading: Boolean = false,
    val errorMessage: String? = null,
) {
    internal fun withSwitchedSelection(
        nextSelectedId: String?,
        nextDetailGeneration: Long,
        nextSandboxes: List<SandboxEnvironment> = sandboxes,
        nextMachines: List<PairedMachine> = pairedMachines,
    ): EnvironmentsUiState {
        val root = nextMachines.firstOrNull { it.id == nextSelectedId }?.initialBrowseRoot
            ?: nextSandboxes.firstOrNull { it.id == nextSelectedId }?.initialBrowseRoot
            ?: "/"
        return copy(
            sandboxes = nextSandboxes,
            pairedMachines = nextMachines,
            selectedEnvironmentId = nextSelectedId,
            detailGeneration = nextDetailGeneration,
            remotePath = root,
            remoteFiles = emptyList(),
            portPreviews = emptyList(),
            worldBusyConflict = null,
        )
    }

    internal fun nextSelectedAfterRemovingSandbox(id: String): Pair<List<SandboxEnvironment>, String?> {
        val remaining = sandboxes.filterNot { it.id == id }
        val next = if (selectedEnvironmentId == id) pairedMachines.firstOrNull()?.id ?: remaining.firstOrNull()?.id else selectedEnvironmentId
        return remaining to next
    }

    internal fun nextSelectedAfterRemovingMachine(id: String): Pair<List<PairedMachine>, String?> {
        val remaining = pairedMachines.filterNot { it.id == id }
        val next = if (selectedEnvironmentId == id) remaining.firstOrNull()?.id ?: sandboxes.firstOrNull()?.id else selectedEnvironmentId
        return remaining to next
    }

    internal fun withUpsertedSandbox(updated: SandboxEnvironment): EnvironmentsUiState = copy(
        sandboxes = if (sandboxes.any { it.id == updated.id }) {
            sandboxes.map { if (it.id == updated.id) updated else it }
        } else {
            sandboxes + updated
        },
    )
}
