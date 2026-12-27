package com.mochy.android.features.chat.composer

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySheetScaffold
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

/**
 * Layer-3 `MochySheetScaffold` attachment source picker launching Android Photo Picker, Camera
 * capture, SAF Documents, and Cloud Space `@space` file references (`ANDROID-NATIVE-R2-05`).
 */
@Composable
internal fun ComposerAttachMenuSheet(
    visible: Boolean,
    canPickImages: Boolean,
    remainingImageSlots: Int,
    canPickDocuments: Boolean,
    canPickCloudSpace: Boolean,
    onPickPhotos: () -> Unit,
    onCaptureCamera: () -> Unit,
    onPickDocuments: () -> Unit,
    onPickCloudSpace: () -> Unit,
    onDismiss: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val tactile = LocalTactileEngine.current

    MochySheetScaffold(
        visible = visible,
        onDismissRequest = onDismiss,
        sheetTitle = "添加附件",
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 16.dp, end = 16.dp, top = 6.dp, bottom = 20.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            MochyText(
                text = "添加附件",
                style = MochyTheme.typography.heading,
                color = tokens.ink,
                modifier = Modifier.padding(bottom = 4.dp),
            )

            AttachSourceRow(
                icon = MochyIconName.Image,
                title = "从相册选择图片",
                subtitle = if (canPickImages && remainingImageSlots > 0) {
                    "还可添加 $remainingImageSlots 张图片"
                } else {
                    "当前模型不支持或已达图片数量上限"
                },
                enabled = canPickImages && remainingImageSlots > 0,
                onClick = {
                    tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                    onDismiss()
                    onPickPhotos()
                },
            )

            AttachSourceRow(
                icon = MochyIconName.Camera,
                title = "拍照上传",
                subtitle = "使用系统相机拍摄并附加到消息",
                enabled = canPickImages && remainingImageSlots > 0,
                onClick = {
                    tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                    onDismiss()
                    onCaptureCamera()
                },
            )

            AttachSourceRow(
                icon = MochyIconName.FileText,
                title = "选择本地文档",
                subtitle = "通过系统文件选择器附加代码、PDF 或文本",
                enabled = canPickDocuments,
                onClick = {
                    tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                    onDismiss()
                    onPickDocuments()
                },
            )

            if (canPickCloudSpace) {
                AttachSourceRow(
                    icon = MochyIconName.Cloud,
                    title = "引用文件空间 (@space)",
                    subtitle = "将云端文件空间中的路径作为上下文引用",
                    enabled = true,
                    onClick = {
                        tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                        onDismiss()
                        onPickCloudSpace()
                    },
                )
            }
        }
    }
}

@Composable
private fun AttachSourceRow(
    icon: MochyIconName,
    title: String,
    subtitle: String,
    enabled: Boolean,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Lg)

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 52.dp)
            .graphicsLayer { alpha = if (enabled) 1f else 0.42f }
            .clip(shape)
            .background(tokens.fill1, shape)
            .mochyClickable(
                enabled = enabled,
                role = Role.Button,
                feedback = MochyPressFeedback.RaisedNeutralFill,
                shape = shape,
                onClickLabel = title,
                onClick = onClick,
            )
            .padding(horizontal = 12.dp, vertical = 10.dp),
        horizontalArrangement = Arrangement.spacedBy(12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(name = icon, tint = tokens.ink2, size = 18.dp)
        Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            MochyText(
                text = title,
                style = MochyTheme.typography.bodyMedium,
                color = tokens.ink,
            )
            MochyText(
                text = subtitle,
                style = MochyTheme.typography.caption,
                color = tokens.ink3,
            )
        }
    }
}
