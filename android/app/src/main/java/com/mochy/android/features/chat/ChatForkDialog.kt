package com.mochy.android.features.chat

import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.clearText
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.foundation.text.input.setTextAndPlaceCursorAtEnd
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyModalActionButtons
import com.mochy.android.designsystem.components.MochyModalCardHost
import com.mochy.android.designsystem.components.MochySurfaceInput
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.stores.PendingForkDraft
import kotlinx.coroutines.flow.distinctUntilChanged

/**
 * Layer-3 modal dialog for message edit-and-fork and branch/node fork flows, preserving and
 * allowing removal of carried-over [PendingForkDraft.attachments] while freezing input during
 * in-flight submission.
 */
@Composable
internal fun ChatForkDialog(
    pendingFork: PendingForkDraft?,
    isSubmitting: Boolean,
    onTextChange: (String) -> Unit,
    onRemoveAttachment: (String) -> Unit,
    onConfirm: () -> Unit,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val visible = pendingFork != null
    val tokens = MochyTheme.tokens
    val focusManager = LocalFocusManager.current

    val forkText = pendingFork?.text.orEmpty()
    val attachments = pendingFork?.attachments.orEmpty()
    val forkTitle = pendingFork?.titleOverride ?: when {
        pendingFork?.parentNodeId != null || pendingFork?.parentNo != null -> "编辑并分叉"
        else -> "从分支分叉"
    }
    val canConfirm = !isSubmitting && pendingFork?.hasSendableContent == true
    val textFieldState = rememberTextFieldState(initialText = forkText, initialSelection = TextRange(forkText.length))
    val currentText by rememberUpdatedState(forkText)
    val currentOnTextChange by rememberUpdatedState(onTextChange)
    val currentIsSubmitting by rememberUpdatedState(isSubmitting)
    val lastDispatched = remember { arrayOf(forkText) }

    LaunchedEffect(visible, isSubmitting) {
        if (visible && isSubmitting) focusManager.clearFocus(force = true)
    }
    LaunchedEffect(visible, pendingFork?.draftInstanceId) {
        if (visible && textFieldState.text.toString() != currentText) {
            lastDispatched[0] = currentText
            if (currentText.isEmpty()) textFieldState.clearText()
            else textFieldState.setTextAndPlaceCursorAtEnd(currentText)
        }
    }
    LaunchedEffect(forkText) {
        if (forkText != lastDispatched[0] && textFieldState.composition == null && textFieldState.text.toString() != forkText) {
            lastDispatched[0] = forkText
            if (forkText.isEmpty()) textFieldState.clearText()
            else textFieldState.setTextAndPlaceCursorAtEnd(forkText)
        }
    }
    LaunchedEffect(textFieldState) {
        snapshotFlow { textFieldState.text.toString() }
            .distinctUntilChanged()
            .collect { editorText ->
                if (!currentIsSubmitting && editorText != currentText) {
                    lastDispatched[0] = editorText
                    currentOnTextChange(editorText)
                }
            }
    }

    val safeConfirm: () -> Unit = {
        if (canConfirm && textFieldState.composition == null) onConfirm()
    }
    val freezeModifier = if (isSubmitting) {
        Modifier
            .onPreviewKeyEvent { true }
            .pointerInput(Unit) {
                awaitPointerEventScope {
                    while (true) {
                        awaitPointerEvent(PointerEventPass.Initial).changes.forEach { it.consume() }
                    }
                }
            }
    } else {
        Modifier
    }

    MochyModalCardHost(
        visible = visible,
        title = forkTitle,
        onDismissRequest = onDismiss,
        dismissEnabled = !isSubmitting,
        isImeComposing = visible && textFieldState.composition != null,
        modifier = modifier.then(freezeModifier),
    ) {
        MochyText(text = forkTitle, style = MochyTheme.typography.heading, color = tokens.ink)
        MochyText(
            text = "将在新的分支上发送此消息，原分支记录保持不变。",
            style = MochyTheme.typography.body,
            color = tokens.ink2,
            modifier = Modifier.padding(top = 8.dp),
        )
        if (attachments.isNotEmpty()) {
            ForkAttachmentChipRow(
                attachments = attachments,
                enabled = !isSubmitting,
                onRemove = onRemoveAttachment,
                modifier = Modifier.padding(top = 12.dp),
            )
        }
        MochySurfaceInput(
            state = textFieldState,
            placeholder = "输入新分支消息内容",
            enabled = !isSubmitting,
            singleLine = false,
            keyboardOptions = KeyboardOptions(imeAction = ImeAction.Send),
            onKeyboardAction = { safeConfirm() },
            modifier = Modifier.padding(top = 14.dp),
        )
        MochyModalActionButtons(
            confirmLabel = if (isSubmitting) "分叉中…" else "分叉并发送",
            cancelLabel = "取消",
            isDanger = false,
            confirmEnabled = canConfirm,
            cancelEnabled = !isSubmitting,
            onConfirm = safeConfirm,
            onCancel = { if (!isSubmitting) onDismiss() },
            modifier = Modifier.padding(top = 20.dp),
        )
    }
}

@Composable
private fun ForkAttachmentChipRow(
    attachments: List<DraftAttachment>,
    enabled: Boolean,
    onRemove: (String) -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val chipShape = RoundedCornerShape(MochyRadius.Md)
    Row(
        modifier = modifier
            .fillMaxWidth()
            .horizontalScroll(rememberScrollState()),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        attachments.forEach { att ->
            Row(
                modifier = Modifier
                    .clip(chipShape)
                    .background(tokens.fill1, chipShape)
                    .padding(start = 8.dp, end = 4.dp, top = 4.dp, bottom = 4.dp),
                horizontalArrangement = Arrangement.spacedBy(4.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyHugeicon(
                    name = if (att.isImage) MochyIconName.Image else MochyIconName.File,
                    tint = tokens.ink2,
                    size = 13.dp,
                )
                MochyText(
                    text = att.name.ifBlank { if (att.isImage) "图片" else "文件" },
                    style = MochyTheme.typography.caption,
                    color = tokens.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.widthIn(max = 140.dp),
                )
                MochyIconButton(
                    onClick = { onRemove(att.id) },
                    contentDescription = "移除附件 ${att.name}",
                    enabled = enabled,
                    size = MochyIconButtonSize.Sm,
                ) {
                    MochyHugeicon(name = MochyIconName.X, tint = tokens.ink3, size = 12.dp)
                }
            }
        }
    }
}
