package com.mochy.android.features.environments

import androidx.compose.foundation.layout.size
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.tokens.LocalMochyImeComposingReporter

private const val INPUT_SENTINEL: String = " "

/**
 * Hidden `BasicTextField` input bridge translating Android soft keyboards (including uncommitted
 * CJK IME composition) and hardware keys into raw VT100/UTF-8 terminal byte streams.
 */
@Composable
internal fun HiddenTerminalKeyboardBridge(
    enabled: Boolean,
    focusRequester: FocusRequester,
    applicationCursorKeys: Boolean,
    onFocusChanged: (Boolean) -> Unit,
    onComposingPreviewChange: (String) -> Unit,
    onSendText: (String) -> Boolean,
    onSendRawBytes: (ByteArray) -> Boolean,
) {
    val imeReporter = LocalMochyImeComposingReporter.current
    val imeSourceKey = remember { Any() }
    val sentinelValue = remember {
        TextFieldValue(text = INPUT_SENTINEL, selection = TextRange(INPUT_SENTINEL.length))
    }
    var fieldValue by remember { mutableStateOf(sentinelValue) }
    val isComposing = enabled && fieldValue.composition != null

    SideEffect {
        imeReporter?.reportComposing(imeSourceKey, isComposing)
        onComposingPreviewChange(if (isComposing) stripSentinel(fieldValue.text) else "")
    }
    DisposableEffect(imeReporter) {
        onDispose {
            imeReporter?.reportComposing(imeSourceKey, false)
            onComposingPreviewChange("")
        }
    }
    LaunchedEffect(enabled) {
        if (!enabled) fieldValue = sentinelValue
    }

    BasicTextField(
        value = fieldValue,
        onValueChange = { incoming ->
            if (!enabled) {
                fieldValue = sentinelValue
                return@BasicTextField
            }
            // Hold uncommitted IME pre-edit text until composition commits; never send pinyin/candidates.
            if (incoming.composition != null) {
                fieldValue = incoming
                return@BasicTextField
            }
            val raw = incoming.text
            when {
                raw.isEmpty() -> onSendRawBytes(byteArrayOf(127))
                raw != INPUT_SENTINEL -> {
                    val inserted = stripSentinel(raw)
                    if (inserted.isNotEmpty()) {
                        onSendText(inserted.replace("\r\n", "\r").replace('\n', '\r'))
                    }
                }
            }
            fieldValue = sentinelValue
        },
        enabled = enabled,
        readOnly = !enabled,
        modifier = Modifier
            .size(1.dp)
            .alpha(0f)
            .focusRequester(focusRequester)
            .onFocusChanged { state ->
                if (!state.isFocused) fieldValue = sentinelValue
                onFocusChanged(state.isFocused)
            }
            .onPreviewKeyEvent { event ->
                if (!enabled || fieldValue.composition != null) false
                else handleHardwareKeyEvent(event, applicationCursorKeys, onSendRawBytes)
            },
        singleLine = true,
        cursorBrush = SolidColor(Color.Transparent),
        keyboardOptions = KeyboardOptions(
            autoCorrectEnabled = false,
            keyboardType = KeyboardType.Text,
            imeAction = ImeAction.Send,
        ),
        keyboardActions = KeyboardActions(
            onSend = {
                if (enabled && fieldValue.composition == null) {
                    onSendRawBytes(byteArrayOf(13))
                }
            },
        ),
    )
}

private fun stripSentinel(raw: String): String = when {
    raw.startsWith(INPUT_SENTINEL) -> raw.substring(INPUT_SENTINEL.length)
    raw.endsWith(INPUT_SENTINEL) -> raw.dropLast(INPUT_SENTINEL.length)
    else -> raw
}
