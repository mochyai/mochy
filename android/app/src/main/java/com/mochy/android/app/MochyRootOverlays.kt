package com.mochy.android.app

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.captionBar
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalContext
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.isAttachmentRefUri
import com.mochy.android.shared.media.ImageLightboxOverlay
import com.mochy.android.shared.media.LightboxImageItem
import com.mochy.android.shared.media.MediaShareSaver
import com.mochy.android.shared.navigation.MochyStackHost
import com.mochy.android.shared.pairing.PairingSheet
import com.mochy.android.shared.pairing.PairingSheetState
import com.mochy.android.shared.pairing.PairingStep
import com.mochy.android.shared.workspace.FilePreviewContent
import com.mochy.android.shared.workspace.FilePreviewPane
import com.mochy.android.shared.workspace.FilePreviewSource
import com.mochy.android.shared.workspace.ToolSourcePane
import com.mochy.android.shared.workspace.WorkspaceOverlayEntry
import com.mochy.android.stores.FilePreviewOrigin
import com.mochy.android.stores.FilePreviewRequest
import com.mochy.android.stores.state.EnvironmentsUiState
import com.mochy.android.stores.state.PairingStatusUiState
import com.mochy.android.stores.state.PairingWizardProjection
import com.mochy.android.stores.state.PairingWizardStep
import java.util.UUID

/**
 * Layer-3 global overlays hosted above the 4-tab shell:
 * - LIFO [com.mochy.android.shared.workspace.WorkspaceOverlayStack] (`FilePreviewPane`, `ToolSourcePane`)
 *   rendered strictly when not docked side-by-side per [WorkspaceOverlayPresentation], wrapped in a
 *   full-screen pointer blocker so loading/error/blank regions never allow click-through.
 * - Global [ImageLightboxOverlay] with authenticated `MediaDataClient` loading
 * - Global [PairingSheet] reachable from Composer and Environments
 */
@Composable
internal fun MochyRootOverlays(
    container: AppContainer,
    navState: AppNavigationSnapshot,
    presentation: WorkspaceOverlayPresentation,
) {
    if (presentation.visibleFullScreenOverlays.isNotEmpty()) {
        val overlaySafeInsets = WindowInsets.captionBar.only(WindowInsetsSides.Top)
            .union(WindowInsets.displayCutout.only(WindowInsetsSides.Horizontal))
            .union(WindowInsets.navigationBars.only(WindowInsetsSides.Horizontal))
        Box(
            modifier = Modifier
                .fillMaxSize()
                .pointerInput(Unit) {
                    awaitPointerEventScope {
                        while (true) {
                            val event = awaitPointerEvent(PointerEventPass.Final)
                            event.changes.forEach { it.consume() }
                        }
                    }
                }
                .windowInsetsPadding(overlaySafeInsets),
        ) {
            MochyStackHost(
                entries = presentation.visibleFullScreenOverlays,
                keyOf = { it.entryId },
                onPop = { container.navigationState.popWorkspaceOverlay() },
                backEnabled = navState.lightboxState == null && !navState.isPairingSheetOpen,
                modifier = Modifier.fillMaxSize(),
            ) { entry, _ ->
                WorkspaceOverlayHost(
                    entry = entry,
                    container = container,
                    onClose = { container.navigationState.popWorkspaceOverlay() },
                    modifier = Modifier.fillMaxSize(),
                )
            }
        }
    }

    val lightbox = navState.lightboxState
    if (lightbox != null && lightbox.images.isNotEmpty()) {
        RootLightboxHost(
            launchState = lightbox,
            container = container,
            onDismiss = { container.navigationState.dismissLightbox() },
        )
    }

    if (navState.isPairingSheetOpen) {
        RootPairingSheetHost(
            container = container,
            onDismiss = { container.navigationState.setPairingSheetOpen(false) },
        )
    }
}

@Composable
internal fun WorkspaceOverlayHost(
    entry: WorkspaceOverlayEntry,
    container: AppContainer,
    onClose: () -> Unit,
    modifier: Modifier = Modifier,
    isDocked: Boolean = false,
) {
    val context = LocalContext.current
    when (entry) {
        is WorkspaceOverlayEntry.ToolSource -> {
            val savedViewport = remember(entry.entryId) {
                container.filePreviewStore.viewportStateFor(entry.entryId)
            }
            ToolSourcePane(
                toolName = entry.toolName,
                status = entry.status,
                argumentsJson = entry.argumentsJson,
                outputText = entry.outputText,
                toolCallId = entry.toolCallId,
                elapsedMs = entry.elapsedMs,
                isError = entry.isError,
                initialScrollOffsetPx = savedViewport.scrollOffsetPx,
                onScrollOffsetChange = { offsetPx ->
                    container.filePreviewStore.updateViewportState(entry.entryId, scrollOffsetPx = offsetPx)
                },
                onClose = onClose,
                isDocked = isDocked,
                modifier = modifier,
            )
        }

        is WorkspaceOverlayEntry.FilePreview -> {
            val previewState by container.filePreviewStore.state.collectAsStateWithLifecycle()
            LaunchedEffect(entry.entryId) {
                val cur = container.filePreviewStore.state.value
                val alreadyLoaded = cur.entryId == entry.entryId &&
                    (cur.isLoading || cur.textContent != null || cur.binaryBytes != null || cur.errorMessage != null)
                if (alreadyLoaded) return@LaunchedEffect
                val origin = when (entry.source) {
                    FilePreviewSource.CLOUD_SPACE -> FilePreviewOrigin.CLOUD_SPACE
                    FilePreviewSource.ENVIRONMENT -> FilePreviewOrigin.ENVIRONMENT
                    FilePreviewSource.ATTACHMENT -> FilePreviewOrigin.ATTACHMENT
                }
                container.filePreviewStore.load(
                    FilePreviewRequest(
                        entryId = entry.entryId, fileName = entry.fileName, path = entry.path, origin = origin,
                        mimeType = entry.mimeType, sizeBytes = entry.sizeBytes,
                        cloudEntryId = entry.cloudEntryId, environmentId = entry.environmentId,
                    ),
                )
            }

            val content = remember(previewState, entry) {
                val matches = previewState.entryId == entry.entryId
                FilePreviewContent(
                    fileName = entry.fileName,
                    path = entry.path,
                    source = entry.source,
                    mimeType = entry.mimeType,
                    sizeBytes = if (matches && previewState.sizeBytes > 0L) previewState.sizeBytes else entry.sizeBytes,
                    encoding = if (matches) previewState.encoding else null,
                    textContent = if (matches) previewState.textContent?.let { txt ->
                        if (previewState.isTruncated) "$txt\n\n…（文件超过 512 KB，仅预览前 512 KB）" else txt
                    } else null,
                    binaryBytes = if (matches) previewState.binaryBytes else null,
                    isLoading = !matches || previewState.isLoading,
                    errorMessage = if (matches) previewState.errorMessage else null,
                )
            }

            val savedViewport = remember(entry.entryId) {
                container.filePreviewStore.viewportStateFor(entry.entryId)
            }

            FilePreviewPane(
                content = content,
                initialScrollOffsetPx = savedViewport.scrollOffsetPx,
                initialShowRawSource = savedViewport.showRawSource,
                onScrollOffsetChange = { container.filePreviewStore.updateViewportState(entry.entryId, scrollOffsetPx = it) },
                onShowRawSourceChange = { container.filePreviewStore.updateViewportState(entry.entryId, showRawSource = it) },
                initialImageScale = savedViewport.imageScale,
                initialImageOffsetXPx = savedViewport.imageOffsetXPx,
                initialImageOffsetYPx = savedViewport.imageOffsetYPx,
                onImageTransformChange = { s, x, y ->
                    container.filePreviewStore.updateViewportState(entry.entryId, imageScale = s, imageOffsetXPx = x, imageOffsetYPx = y)
                },
                initialPdfPageIndex = savedViewport.pdfPageIndex,
                onPdfPageChange = { container.filePreviewStore.updateViewportState(entry.entryId, pdfPageIndex = it) },
                initialPdfScale = savedViewport.pdfScale,
                initialPdfOffsetXPx = savedViewport.pdfOffsetXPx,
                initialPdfOffsetYPx = savedViewport.pdfOffsetYPx,
                initialPdfViewportWidthPx = savedViewport.viewportWidthPx,
                initialPdfViewportHeightPx = savedViewport.viewportHeightPx,
                onPdfTransformChange = { s, x, y, w, h ->
                    container.filePreviewStore.updateViewportState(
                        entry.entryId, pdfScale = s, pdfOffsetXPx = x, pdfOffsetYPx = y,
                        viewportWidthPx = w, viewportHeightPx = h,
                    )
                },
                onClose = onClose,
                isDocked = isDocked,
                onQuoteToChat = if (entry.source == FilePreviewSource.CLOUD_SPACE) {
                    { spaceRef ->
                        container.navigationState.clearWorkspaceOverlays()
                        container.quoteSpacePathsToChat(listOf(spaceRef))
                    }
                } else {
                    null
                },
                onShare = content.binaryBytes?.let { bytes ->
                    {
                        MediaShareSaver.shareFile(
                            context = context,
                            bytes = bytes,
                            displayName = entry.fileName,
                            mimeType = entry.mimeType.ifBlank { "application/octet-stream" },
                        )
                    }
                },
                onLinkClick = { url -> container.launchExternalUrl(context, url) },
                modifier = modifier,
            )
        }
    }
}

@Composable
private fun RootLightboxHost(
    launchState: LightboxLaunchState,
    container: AppContainer,
    onDismiss: () -> Unit,
) {
    var items by remember(launchState) {
        mutableStateOf(
            launchState.images.map { img ->
                LightboxImageItem(
                    id = img.id,
                    title = img.ref.substringAfterLast('/').ifBlank { img.id },
                    mimeType = img.mimeType,
                    isLoading = true,
                    canUseAsReference = launchState.allowUseAsReference,
                )
            },
        )
    }

    LaunchedEffect(launchState) {
        val loaded = launchState.images.map { img ->
            val pathOrUrl = img.url?.takeIf { it.isNotBlank() }
                ?: img.storageKey?.takeIf { it.isNotBlank() }
                ?: img.inlineDataUri?.takeIf { it.isNotBlank() }
                ?: img.ref
            val bytes = container.loadMediaBytes(pathOrUrl)
            // Pass raw bytes so LightboxZoomablePage decodes lazily with inSampleSize.
            LightboxImageItem(
                id = img.id,
                title = img.ref.substringAfterLast('/').ifBlank { img.id },
                mimeType = img.mimeType,
                bitmap = null,
                rawBytes = bytes,
                isLoading = false,
                errorMessage = if (bytes == null) "图片加载失败" else null,
                canUseAsReference = launchState.allowUseAsReference,
            )
        }
        items = loaded
    }

    ImageLightboxOverlay(
        images = items,
        initialIndex = launchState.initialIndex,
        onDismiss = onDismiss,
        onUseAsReference = if (launchState.allowUseAsReference) {
            { selectedItem ->
                val matched = launchState.images.firstOrNull { it.id == selectedItem.id }
                if (matched != null) {
                    val quotedRef = matched.sourceRef?.takeIf(::isAttachmentRefUri)
                        ?: matched.ref.takeIf(::isAttachmentRefUri)
                        ?: matched.quotedRef?.takeIf(::isAttachmentRefUri)
                    container.draftStore.addAttachment(
                        DraftAttachment(
                            id = "ref_${UUID.randomUUID()}",
                            name = selectedItem.title.ifBlank { "reference.png" },
                            mimeType = matched.mimeType,
                            sizeBytes = matched.sizeBytes ?: 0L,
                            remoteRef = matched.storageKey ?: matched.ref,
                            storageKey = matched.storageKey,
                            inlineDataUri = matched.inlineDataUri,
                            quotedRef = quotedRef,
                            sourceRef = matched.sourceRef ?: matched.ref,
                            width = matched.width,
                            height = matched.height,
                        ),
                    )
                }
                onDismiss()
            }
        } else {
            null
        },
    )
}

@Composable
private fun RootPairingSheetHost(
    container: AppContainer,
    onDismiss: () -> Unit,
) {
    val envState by container.environmentsStore.state.collectAsStateWithLifecycle()
    var rawCode by remember { mutableStateOf("") }
    var deviceName by remember { mutableStateOf("") }
    var forceEnterStep by remember { mutableStateOf(true) }
    var hasSubmittedVerify by remember { mutableStateOf(false) }

    val sheetState = remember(envState, rawCode, deviceName, forceEnterStep, hasSubmittedVerify) {
        buildRootPairingSheetState(envState, rawCode, deviceName, forceEnterStep, hasSubmittedVerify)
    }

    PairingSheet(
        visible = true,
        state = sheetState,
        onCodeChange = { nextCode ->
            rawCode = nextCode
            forceEnterStep = true
        },
        onVerifyCode = { formatted ->
            hasSubmittedVerify = true
            forceEnterStep = false
            container.environmentsStore.verifyPairingCode(formatted)
        },
        onDeviceNameChange = { deviceName = it },
        onConfirmPair = {
            hasSubmittedVerify = true
            forceEnterStep = false
            container.environmentsStore.confirmPairing(rawCode, deviceName)
        },
        onBackStep = { forceEnterStep = true },
        onDismiss = {
            if (hasSubmittedVerify && envState.pairingStatus is PairingStatusUiState.Paired) {
                container.environmentsStore.refreshCatalog()
            }
            forceEnterStep = true
            hasSubmittedVerify = false
            onDismiss()
        },
    )
}

private fun buildRootPairingSheetState(
    envState: EnvironmentsUiState,
    rawCode: String,
    deviceName: String,
    forceEnterStep: Boolean,
    hasSubmittedVerify: Boolean,
): PairingSheetState {
    val isActiveFlow = hasSubmittedVerify && !forceEnterStep
    val projection = PairingWizardProjection.from(envState, forceEnterStep = !isActiveFlow)
    val step = when (projection.step) {
        PairingWizardStep.ENTER_CODE -> PairingStep.ENTER_CODE
        PairingWizardStep.CONFIRM_HOST -> PairingStep.CONFIRM_HOST
        PairingWizardStep.POLLING_ONLINE -> PairingStep.POLLING_ONLINE
    }
    return PairingSheetState(
        step = step,
        rawCode = rawCode,
        installCommandUnix = envState.pairingCommand,
        installCommandWindows = envState.pairingCommand,
        hostPreview = if (isActiveFlow) envState.pairingPreview else null,
        deviceNameInput = deviceName,
        isSubmitting = isActiveFlow && projection.isSubmitting,
        isPolling = isActiveFlow && projection.isPolling,
        statusMessage = if (isActiveFlow) projection.statusMessage else null,
        errorMessage = if (hasSubmittedVerify) projection.errorMessage else null,
        isCompleted = isActiveFlow && projection.isCompleted,
    )
}
