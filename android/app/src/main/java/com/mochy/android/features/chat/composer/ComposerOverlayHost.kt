package com.mochy.android.features.chat.composer

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import com.mochy.android.domain.chat.ImageGenParams
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.ModelRoutePlan
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.domain.workspace.PairedMachine
import com.mochy.android.domain.workspace.SandboxEnvironment
import com.mochy.android.stores.DraftUiState

/**
 * Identifies which in-window composer bottom sheet is currently open.
 */
enum class ActiveComposerSheet {
    NONE,
    ATTACH,
    RESPONDER,
    THINKING,
    ENVIRONMENT,
    IMAGE_PARAMS,
}

/**
 * Renders composer bottom sheets strictly in-window via [MochySheetScaffold] (no separate-window
 * `Dialog` wrapper that would steal focus and forcibly dismiss the soft keyboard).
 * Retains the last active sheet during dismissal so exit slide-out animations complete cleanly.
 */
@Composable
internal fun ComposerOverlayHost(
    activeSheet: ActiveComposerSheet,
    draft: DraftUiState,
    workMode: WorkMode,
    models: List<ModelCatalogEntry>,
    agentPresets: List<AgentPreset>,
    sandboxes: List<SandboxEnvironment>,
    pairedMachines: List<PairedMachine>,
    activeModel: ModelCatalogEntry?,
    activeAgent: AgentPreset?,
    effectiveModelId: String?,
    effectiveThinkingTier: String? = null,
    maxImages: Int,
    remainingImages: Int,
    routePlan: ModelRoutePlan?,
    focusedEnvironmentId: String? = draft.selectedEnvironmentId,
    environmentLocked: Boolean,
    pairingEnabled: Boolean,
    cloudSpaceEnabled: Boolean,
    onSelectWorkMode: ((WorkMode) -> Unit)?,
    onToggleEnvironmentLock: ((Boolean) -> Unit)?,
    onPickPhotos: () -> Unit,
    onCaptureCamera: () -> Unit,
    onPickDocuments: () -> Unit,
    onPickCloudSpaceFile: (() -> Unit)?,
    onSelectModel: (ModelCatalogEntry) -> Unit,
    onSelectAgent: (AgentPreset) -> Unit,
    onSelectThinkingTier: (String) -> Unit,
    onSelectEnvironment: (String?) -> Unit,
    onUpdateImageGenParams: (ImageGenParams) -> Unit,
    onRequestPairing: () -> Unit,
    onDismiss: () -> Unit,
) {
    var displayedSheet by remember { mutableStateOf(activeSheet) }
    if (activeSheet != ActiveComposerSheet.NONE) {
        displayedSheet = activeSheet
    }

    when (displayedSheet) {
        ActiveComposerSheet.ATTACH -> ComposerAttachMenuSheet(
            visible = activeSheet == ActiveComposerSheet.ATTACH,
            canPickImages = maxImages > 0,
            remainingImageSlots = remainingImages,
            canPickDocuments = workMode == WorkMode.AGENT || activeModel?.supportsAgentTools == true,
            canPickCloudSpace = cloudSpaceEnabled && onPickCloudSpaceFile != null,
            onPickPhotos = onPickPhotos,
            onCaptureCamera = onCaptureCamera,
            onPickDocuments = onPickDocuments,
            onPickCloudSpace = { onPickCloudSpaceFile?.invoke() },
            onDismiss = onDismiss,
        )

        ActiveComposerSheet.RESPONDER -> ComposerResponderMenu(
            visible = activeSheet == ActiveComposerSheet.RESPONDER,
            workMode = workMode,
            models = models,
            agentPresets = agentPresets,
            selectedModelId = effectiveModelId,
            selectedAgentId = draft.selectedAgentId,
            routePlan = routePlan,
            onSelectWorkMode = onSelectWorkMode,
            onSelectModel = onSelectModel,
            onSelectAgent = onSelectAgent,
            onDismiss = onDismiss,
        )

        ActiveComposerSheet.THINKING -> ThinkingControlPopup(
            visible = activeSheet == ActiveComposerSheet.THINKING,
            selectedTier = effectiveThinkingTier ?: draft.thinkingLevel ?: activeAgent?.spec?.thinkingTier ?: "auto",
            thinkingLadder = activeModel?.thinkingLadder.orEmpty(),
            modelName = activeModel?.name.orEmpty(),
            onSelectTier = onSelectThinkingTier,
            onDismiss = onDismiss,
        )

        ActiveComposerSheet.ENVIRONMENT -> ComposerEnvironmentControl(
            visible = activeSheet == ActiveComposerSheet.ENVIRONMENT,
            selectedEnvironmentId = focusedEnvironmentId,
            sandboxes = sandboxes,
            pairedMachines = pairedMachines,
            environmentLocked = environmentLocked,
            pairingEnabled = pairingEnabled,
            onToggleEnvironmentLock = onToggleEnvironmentLock,
            onSelectEnvironment = onSelectEnvironment,
            onRequestPairing = onRequestPairing,
            onDismiss = onDismiss,
        )

        ActiveComposerSheet.IMAGE_PARAMS -> {
            val caps = activeModel?.imageCapabilities
            if (caps != null) {
                ImageGenParamsSheet(
                    visible = activeSheet == ActiveComposerSheet.IMAGE_PARAMS,
                    params = draft.imageGenParams,
                    capabilities = caps,
                    onUpdateParams = onUpdateImageGenParams,
                    onDismiss = onDismiss,
                )
            } else if (activeSheet == ActiveComposerSheet.IMAGE_PARAMS) {
                LaunchedEffect(activeSheet) { onDismiss() }
            }
        }

        ActiveComposerSheet.NONE -> Unit
    }
}
