package com.mochy.android.features.chat.share

import android.graphics.Bitmap
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyPillOption
import com.mochy.android.designsystem.components.MochyPillToggle
import com.mochy.android.designsystem.components.MochyPillToggleStyle
import com.mochy.android.designsystem.components.MochySheetScaffold
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.MessageRole
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.stores.ShareExportState
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

/**
 * Layer-3 [MochySheetScaffold] previewing the generated share long image with an independent
 * Light/Dark theme toggle (`白天` / `夜间`) and native export actions:
 * - `"保存到相册"` -> [MediaShareSaver.saveImageToGallery]
 * - `"复制图片"` -> [MediaShareSaver.copyImageToClipboard]
 * - `"系统分享"` -> [MediaShareSaver.shareImage]
 */
@Composable
fun ChatShareExportSheet(
    visible: Boolean,
    conversationTitle: String,
    selectedMessages: List<ChatMessage>,
    onRequestRender: (renderKey: String, request: ShareImageRenderRequest) -> Unit,
    onSaveToGallery: (renderKey: String, jpegBytes: ByteArray, fileName: String) -> Unit,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
    exportDarkTheme: Boolean? = null,
    onExportDarkThemeChange: ((Boolean) -> Unit)? = null,
    shareExportState: ShareExportState = ShareExportState(),
    onCopyImage: (renderKey: String, jpegBytes: ByteArray, fileName: String) -> Unit = { _, _, _ -> },
    onSystemShareImage: (renderKey: String, jpegBytes: ByteArray, fileName: String) -> Unit = { _, _, _ -> },
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val density = LocalDensity.current.density
    val tactile = LocalTactileEngine.current

    var localDarkTheme by remember(visible) { mutableStateOf(tokens.isDark) }
    val resolvedDarkTheme = exportDarkTheme ?: if (onExportDarkThemeChange != null) tokens.isDark else localDarkTheme
    var previewBitmap by remember { mutableStateOf<Bitmap?>(null) }
    val renderDensity = density.coerceIn(2.0f, 3.0f)
    val renderKey = remember(conversationTitle, resolvedDarkTheme, selectedMessages, tokens.accentSelection, tokens.lightStyle, tokens.showShadow, renderDensity) {
        buildShareExportRenderKey(conversationTitle, selectedMessages, resolvedDarkTheme, tokens.accentSelection.toString(), tokens.lightStyle.name, tokens.showShadow, renderDensity)
    }

    LaunchedEffect(visible, renderKey) {
        if (!visible || selectedMessages.isEmpty()) {
            previewBitmap = null
            return@LaunchedEffect
        }
        val req = ShareImageRenderRequest(
            title = conversationTitle, messages = selectedMessages, isDark = resolvedDarkTheme,
            accentSelection = tokens.accentSelection, lightStyle = tokens.lightStyle, showShadow = tokens.showShadow, density = renderDensity,
        )
        onRequestRender(renderKey, req)
    }

    val matchesCurrentRender = shareExportState.renderKey == renderKey
    val activeArtifact = shareExportState.exportedJpegBytes?.takeIf { matchesCurrentRender }?.let { bytes ->
        ShareImageRenderResult(bytes, shareExportState.widthPx, shareExportState.heightPx, shareExportState.suggestedFileName ?: "mochy-share.jpg")
    }
    LaunchedEffect(activeArtifact?.jpegBytes) {
        val bytes = activeArtifact?.jpegBytes
        previewBitmap = if (bytes != null) withContext(Dispatchers.Default) { ChatShareLongImageRenderer.decodePreviewBitmap(bytes) } else null
    }
    val isRendering = shareExportState.isRendering
    val isSavingToGallery = shareExportState.isSavingToGallery
    val isExportActionRunning = shareExportState.isExportActionRunning && matchesCurrentRender
    val visibleStoreError = shareExportState.errorMessage?.takeIf { matchesCurrentRender && it.isNotBlank() }
    val visibleSaveResult = shareExportState.saveResultMessage?.takeIf { matchesCurrentRender && it.isNotBlank() }
    val statusMessage = when {
        isRendering -> "正在生成 JPG..."
        visibleStoreError != null -> visibleStoreError
        isSavingToGallery && matchesCurrentRender -> "正在保存到相册..."
        visibleSaveResult != null -> visibleSaveResult
        activeArtifact != null -> "已选择 ${selectedMessages.size} 条消息 · ${activeArtifact.widthPx}×${activeArtifact.heightPx}"
        else -> null
    }
    val isErrorStatus = visibleStoreError != null
    val actionsEnabled = activeArtifact != null && !isRendering && !isSavingToGallery && !isExportActionRunning

    MochySheetScaffold(
        visible = visible,
        onDismissRequest = onDismiss,
        modifier = modifier,
        sheetTitle = "分享对话长图",
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 14.dp, vertical = 8.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyText(text = "分享对话长图", style = typography.heading, color = tokens.ink)
                Row(
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    MochyPillToggle(
                        options = listOf(
                            MochyPillOption(
                                value = false,
                                label = "白天",
                                leadingIcon = { MochyHugeicon(MochyIconName.Sun, tokens.ink2, size = 13.dp) },
                            ),
                            MochyPillOption(
                                value = true,
                                label = "夜间",
                                leadingIcon = { MochyHugeicon(MochyIconName.Moon, tokens.ink2, size = 13.dp) },
                            ),
                        ),
                        selectedValue = resolvedDarkTheme,
                        onSelect = { dark ->
                            tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                            if (onExportDarkThemeChange != null) {
                                onExportDarkThemeChange(dark)
                            } else {
                                localDarkTheme = dark
                            }
                        },
                        style = MochyPillToggleStyle.Standard,
                    )
                    MochyIconButton(
                        onClick = onDismiss,
                        contentDescription = "关闭分享预览",
                        size = MochyIconButtonSize.Sm,
                    ) {
                        MochyHugeicon(name = MochyIconName.X, tint = tokens.ink2, size = 16.dp)
                    }
                }
            }

            val previewShape = RoundedCornerShape(MochyRadius.Lg)
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = 180.dp, max = 360.dp)
                    .clip(previewShape)
                    .background(tokens.muted, previewShape),
                contentAlignment = Alignment.Center,
            ) {
                val bmp = previewBitmap
                when {
                    isRendering -> MochyText("正在生成 JPG...", style = typography.caption, color = tokens.ink2)
                    bmp != null -> Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .verticalScroll(rememberScrollState())
                            .padding(8.dp),
                        horizontalAlignment = Alignment.CenterHorizontally,
                    ) {
                        Image(
                            bitmap = bmp.asImageBitmap(),
                            contentDescription = "分享长图预览",
                            contentScale = ContentScale.FillWidth,
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(MochyRadius.Md)),
                        )
                    }
                    else -> MochyText(
                        text = statusMessage ?: "暂无可预览内容",
                        style = typography.caption,
                        color = if (isErrorStatus) tokens.dangerInk else tokens.ink3,
                    )
                }
            }

            val currentStatus = statusMessage
            if (!currentStatus.isNullOrBlank()) {
                MochyText(
                    text = currentStatus,
                    style = typography.caption,
                    color = if (isErrorStatus) tokens.dangerInk else tokens.ink2,
                    tabularNums = true,
                )
            }

            Row(
                modifier = Modifier.fillMaxWidth().padding(bottom = 4.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                MochyButton(
                    text = "复制图片",
                    onClick = {
                        val artifact = activeArtifact ?: return@MochyButton
                        onCopyImage(renderKey, artifact.jpegBytes, artifact.suggestedFileName)
                    },
                    variant = MochyButtonVariant.Quiet,
                    size = MochyButtonSize.Md,
                    enabled = actionsEnabled,
                    modifier = Modifier.weight(1f),
                )
                MochyButton(
                    text = "保存到相册",
                    onClick = {
                        val artifact = activeArtifact ?: return@MochyButton
                        onSaveToGallery(renderKey, artifact.jpegBytes, artifact.suggestedFileName)
                    },
                    variant = MochyButtonVariant.Quiet,
                    size = MochyButtonSize.Md,
                    enabled = actionsEnabled,
                    modifier = Modifier.weight(1f),
                )
                MochyButton(
                    text = "系统分享",
                    onClick = {
                        val artifact = activeArtifact ?: return@MochyButton
                        onSystemShareImage(renderKey, artifact.jpegBytes, artifact.suggestedFileName)
                    },
                    variant = MochyButtonVariant.Primary,
                    size = MochyButtonSize.Md,
                    enabled = actionsEnabled,
                    modifier = Modifier.weight(1f),
                )
            }
        }
    }
}

internal fun buildShareExportRenderKey(
    title: String,
    messages: List<ChatMessage>,
    isDark: Boolean,
    accentKey: String,
    lightStyle: String,
    showShadow: Boolean,
    density: Float,
): String = buildString {
    append(title).append('|').append(isDark).append('|').append(accentKey).append('|')
    append(lightStyle).append('|').append(showShadow).append('|').append((density * 10f).toInt())
    for (m in messages) {
        val senderLabel = resolveShareExportSenderLabel(m)
        val toolCalls = m.toolCalls
        val imageCount = m.parts.count { it is MessagePart.ImageAttachment }
        val fileCount = m.parts.count { it is MessagePart.FileReference }
        append('|').append(m.id).append(':').append(m.role.name).append(':').append(senderLabel)
            .append(':').append(m.plainText.hashCode())
            .append(":tc=").append(toolCalls.size)
        for (tc in toolCalls) {
            append(',').append(tc.toolCallId).append('/').append(tc.toolName)
        }
        append(":img=").append(imageCount).append(":file=").append(fileCount)
    }
}

internal fun resolveShareExportSenderLabel(message: ChatMessage): String =
    if (message.role == MessageRole.USER) {
        "我"
    } else {
        message.agentName?.takeIf { it.isNotBlank() }
            ?: message.modelName?.takeIf { it.isNotBlank() }
            ?: message.modelId?.takeIf { it.isNotBlank() }
            ?: "助手"
    }
