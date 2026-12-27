package com.mochy.android.features.cloudspace

import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyChip
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochySheetScaffold
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.CloudSpacePathRules
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.media.PickedLocalAttachment
import com.mochy.android.shared.media.readAttachmentBytes
import com.mochy.android.shared.media.rememberDocumentPicker
import com.mochy.android.shared.media.rememberVisualMediaPicker
import com.mochy.android.stores.state.CloudSpaceModalDraft
import com.mochy.android.stores.state.CloudSpaceUploadDraftItem
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

private const val MAX_PHOTO_PICK_ITEMS = 20

/**
 * Layer-3 bottom sheet integrating SAF document picking and Android Photo Picker, backed by
 * [CloudSpaceModalDraft.Upload] in `CloudSpaceStore` so queued files and errors survive tab and
 * Compact <-> Regular shell transitions and clear on cancel or completion.
 */
@Composable
fun CloudSpaceUploadSheet(
    draft: CloudSpaceModalDraft.Upload?,
    currentPath: String,
    isUploading: Boolean,
    isReadingLocalBytes: Boolean,
    uploadProgressText: String?,
    onUpdateDraft: (CloudSpaceModalDraft.Upload) -> Unit,
    onSubmitUploadDraft: (byteReader: suspend (String) -> Result<ByteArray>) -> Unit,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val appContext = LocalContext.current.applicationContext
    val tactile = LocalTactileEngine.current

    val visible = draft != null
    val queuedFiles = draft?.files.orEmpty()
    val targetDirectory = draft?.targetDirectory ?: currentPath
    var wasUploadingWhileOpen by remember { mutableStateOf(false) }

    val appendPicked: (List<PickedLocalAttachment>) -> Unit = { picked ->
        val active = draft ?: CloudSpaceModalDraft.Upload(targetDirectory = currentPath)
        val existingUris = active.files.map { it.uriString }.toSet()
        val deduped = picked
            .filterNot { it.uriString in existingUris }
            .map {
                CloudSpaceUploadDraftItem(
                    uriString = it.uriString,
                    displayName = it.displayName,
                    mimeType = it.mimeType,
                    sizeBytes = it.sizeBytes,
                )
            }
        onUpdateDraft(active.copy(files = active.files + deduped, errorMessage = null))
    }

    val documentPicker = rememberDocumentPicker(
        onPicked = appendPicked,
        onError = { message ->
            draft?.let { onUpdateDraft(it.copy(errorMessage = message)) }
        },
    )
    val mediaPicker = rememberVisualMediaPicker(
        maxItems = MAX_PHOTO_PICK_ITEMS,
        mediaType = ActivityResultContracts.PickVisualMedia.ImageAndVideo,
        onPicked = appendPicked,
        onError = { message ->
            draft?.let { onUpdateDraft(it.copy(errorMessage = message)) }
        },
    )

    LaunchedEffect(visible, isUploading) {
        if (visible && isUploading) {
            wasUploadingWhileOpen = true
        } else if (!visible && wasUploadingWhileOpen && !isUploading) {
            wasUploadingWhileOpen = false
            tactile?.trigger(TactileBoundary.RUN_ENDED)
        } else if (!visible) {
            wasUploadingWhileOpen = false
        }
    }

    val targetLabel = remember(targetDirectory) {
        CloudSpacePathRules.toSpaceColonReference(targetDirectory)
            ?: CloudSpacePathRules.SPACE_COLON_PREFIX
    }
    val busy = isReadingLocalBytes || isUploading || draft?.isSubmitting == true

    MochySheetScaffold(
        visible = visible,
        onDismissRequest = { if (!busy) onDismiss() },
        dismissOnScrimClick = !busy,
        sheetTitle = "上传文件",
        modifier = modifier,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 16.dp, end = 16.dp, top = 4.dp, bottom = 16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(
                    modifier = Modifier.weight(1f),
                    verticalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    MochyText(text = "上传文件", style = typography.heading, color = tokens.ink)
                    MochyChip(text = "目标：$targetLabel")
                }
                MochyIconButton(
                    onClick = onDismiss,
                    contentDescription = "关闭上传面板",
                    enabled = !busy,
                    size = MochyIconButtonSize.Sm,
                ) {
                    MochyHugeicon(name = MochyIconName.X, tint = tokens.ink2, size = 16.dp)
                }
            }

            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                MochyButton(
                    text = "选择文档",
                    onClick = { documentPicker.launch(arrayOf("*/*")) },
                    variant = MochyButtonVariant.Quiet,
                    size = MochyButtonSize.Md,
                    enabled = !busy,
                    leadingIcon = {
                        MochyHugeicon(name = MochyIconName.FilePlus2, tint = tokens.ink, size = 16.dp)
                    },
                    modifier = Modifier.weight(1f),
                )
                MochyButton(
                    text = "选择相册",
                    onClick = { mediaPicker.launch() },
                    variant = MochyButtonVariant.Quiet,
                    size = MochyButtonSize.Md,
                    enabled = !busy,
                    leadingIcon = {
                        MochyHugeicon(name = MochyIconName.ImagePlus, tint = tokens.ink, size = 16.dp)
                    },
                    modifier = Modifier.weight(1f),
                )
            }

            if (busy) {
                UploadProgressCard(
                    isReadingLocalBytes = isReadingLocalBytes,
                    uploadProgressText = uploadProgressText,
                )
            }

            val activeError = draft?.errorMessage
            if (!activeError.isNullOrBlank()) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(MochyRadius.Md))
                        .background(tokens.dangerSoft, RoundedCornerShape(MochyRadius.Md))
                        .padding(horizontal = 10.dp, vertical = 8.dp),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    MochyHugeicon(name = MochyIconName.AlertCircle, tint = tokens.dangerInk, size = 16.dp)
                    MochyText(
                        text = activeError,
                        style = typography.caption,
                        color = tokens.dangerInk,
                        modifier = Modifier.weight(1f),
                    )
                }
            }

            if (queuedFiles.isEmpty()) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(MochyRadius.Lg))
                        .background(tokens.fill1, RoundedCornerShape(MochyRadius.Lg))
                        .padding(horizontal = 16.dp, vertical = 20.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    MochyText(
                        text = "暂未选择文件，请从系统文档或相册添加后上传",
                        style = typography.caption,
                        color = tokens.ink3,
                    )
                }
            } else {
                LazyColumn(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(max = 220.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    items(items = queuedFiles, key = { it.uriString }) { attachment ->
                        QueuedUploadFileRow(
                            attachment = attachment,
                            enabled = !busy,
                            onRemove = {
                                draft?.let { cur ->
                                    onUpdateDraft(
                                        cur.copy(files = cur.files.filterNot { it.uriString == attachment.uriString }),
                                    )
                                }
                            },
                        )
                    }
                }
            }

            MochyButton(
                text = if (busy) "正在上传…" else "开始上传 (${queuedFiles.size})",
                onClick = {
                    val activeDraft = draft ?: return@MochyButton
                    if (activeDraft.files.isEmpty() || busy) return@MochyButton
                    onSubmitUploadDraft { uriString ->
                        withContext(Dispatchers.IO) {
                            readAttachmentBytes(context = appContext, uriString = uriString)
                        }
                    }
                },
                variant = MochyButtonVariant.Primary,
                size = MochyButtonSize.Lg,
                enabled = queuedFiles.isNotEmpty() && !busy,
                fullWidth = true,
                leadingIcon = {
                    MochyHugeicon(name = MochyIconName.Upload, tint = tokens.btnPrimaryFg, size = 16.dp)
                },
            )
        }
    }
}
