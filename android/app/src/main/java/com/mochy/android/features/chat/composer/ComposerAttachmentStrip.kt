package com.mochy.android.features.chat.composer

import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.ImageGenParams
import com.mochy.android.domain.session.ModelImageCapabilities

/**
 * Horizontal preview strip for composer draft attachments, `@space` quoted path chips, active
 * reply quote preview bar, and [ImageGenParams] aspect/size/quality sheet trigger.
 */
@Composable
fun ComposerAttachmentStrip(
    attachments: List<DraftAttachment>,
    quotedSpaceRefs: List<String>,
    quotedMessagePreview: String?,
    onRemoveAttachment: (String) -> Unit,
    onRemoveSpaceRef: (String) -> Unit,
    onClearQuote: () -> Unit,
    modifier: Modifier = Modifier,
    imageCapabilities: ModelImageCapabilities? = null,
    imageGenParams: ImageGenParams = ImageGenParams(),
    onOpenImageParamsSheet: (() -> Unit)? = null,
    onRetryAttachmentUpload: ((DraftAttachment) -> Unit)? = null,
) {
    val hasQuote = !quotedMessagePreview.isNullOrBlank()
    val hasAttachments = attachments.isNotEmpty()
    val hasSpaceRefs = quotedSpaceRefs.isNotEmpty()
    val hasImageParamsTrigger = imageCapabilities != null && onOpenImageParamsSheet != null
    if (!hasQuote && !hasAttachments && !hasSpaceRefs && !hasImageParamsTrigger) return

    Column(
        modifier = modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        if (!quotedMessagePreview.isNullOrBlank()) {
            ActiveQuotePreviewBar(preview = quotedMessagePreview, onClear = onClearQuote)
        }

        if (hasAttachments) {
            Row(
                modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                var imageOrder = 0
                val totalImages = attachments.count { it.isImage }
                attachments.forEach { attachment ->
                    if (attachment.isImage) {
                        imageOrder++
                        DraftImageThumbnailCard(
                            attachment = attachment,
                            orderNumber = if (totalImages >= 2) imageOrder else null,
                            onRemove = { onRemoveAttachment(attachment.id) },
                            onRetry = onRetryAttachmentUpload?.let { retry -> { retry(attachment) } },
                        )
                    } else {
                        DraftFileAttachmentCard(
                            attachment = attachment,
                            onRemove = { onRemoveAttachment(attachment.id) },
                            onRetry = onRetryAttachmentUpload?.let { retry -> { retry(attachment) } },
                        )
                    }
                }
            }
        }

        if (hasSpaceRefs || (imageCapabilities != null && onOpenImageParamsSheet != null)) {
            Row(
                modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (imageCapabilities != null && onOpenImageParamsSheet != null) {
                    ImageParamsTriggerChip(params = imageGenParams, onClick = onOpenImageParamsSheet)
                }
                quotedSpaceRefs.forEach { path ->
                    SpaceReferenceChip(path = path, onRemove = { onRemoveSpaceRef(path) })
                }
            }
        }
    }
}

@Composable
private fun ActiveQuotePreviewBar(
    preview: String,
    onClear: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Md)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(tokens.fill1, shape)
            .padding(start = 8.dp, top = 6.dp, end = 6.dp, bottom = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(
            modifier = Modifier
                .width(2.dp)
                .height(18.dp)
                .clip(CircleShape)
                .background(tokens.accent, CircleShape),
        )
        MochyHugeicon(name = MochyIconName.Quote, tint = tokens.ink3, size = 13.dp)
        MochyText(
            text = preview,
            style = MochyTheme.typography.caption,
            color = tokens.ink2,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f),
        )
        CompactDismissButton(contentDescription = "清除引用", onClick = onClear)
    }
}

@Composable
private fun SpaceReferenceChip(
    path: String,
    onRemove: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Md)
    val displayLabel = path.trim().removePrefix("space:/").removePrefix("/")

    Row(
        modifier = Modifier
            .defaultMinSize(minHeight = 28.dp)
            .clip(shape)
            .background(tokens.accentFill1, shape)
            .padding(start = 8.dp, end = 4.dp, top = 3.dp, bottom = 3.dp),
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(name = MochyIconName.Cloud, tint = tokens.accentInk, size = 12.dp)
        MochyText(
            text = "@space/$displayLabel",
            style = MochyTheme.typography.metaMedium,
            color = tokens.accentInk,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.widthIn(max = 180.dp),
        )
        CompactDismissButton(contentDescription = "移除文件空间引用", onClick = onRemove)
    }
}

@Composable
private fun ImageParamsTriggerChip(
    params: ImageGenParams,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Md)
    val hasCustom = params.nonAutoOptionCount > 0
    val bg = if (hasCustom) tokens.accentFill1 else tokens.fill1
    val fg = if (hasCustom) tokens.accentInk else tokens.ink2

    Row(
        modifier = Modifier
            .defaultMinSize(minHeight = 28.dp)
            .clip(shape)
            .background(bg, shape)
            .mochyClickable(
                role = Role.Button,
                feedback = if (hasCustom) MochyPressFeedback.AccentFill else MochyPressFeedback.RaisedNeutralFill,
                shape = shape,
                onClickLabel = "设置画图参数",
                onClick = onClick,
            )
            .padding(horizontal = 8.dp, vertical = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(name = MochyIconName.SlidersHorizontal, tint = fg, size = 13.dp)
        MochyText(
            text = formatImageParamsSummary(params),
            style = MochyTheme.typography.metaMedium,
            color = fg,
            maxLines = 1,
        )
    }
}
