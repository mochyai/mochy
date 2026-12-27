package com.mochy.android.features.environments

import android.content.ClipboardManager
import android.content.Context
import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.popoverGlass
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.navigation.keepFocusOnPress
import java.nio.charset.StandardCharsets

private val BRACKETED_PASTE_START = "\u001B[200~".toByteArray(StandardCharsets.UTF_8)
private val BRACKETED_PASTE_END = "\u001B[201~".toByteArray(StandardCharsets.UTF_8)

/**
 * Tactile hardware-key accessory bar docked above the soft keyboard for interactive terminals.
 * Keeps keyboard focus on the terminal input bridge via [keepFocusOnPress], highlights latched
 * `CTRL`/`ALT` modifiers in `tokens.accentFill2` / `tokens.accentInk`, and emits
 * [TactileBoundary.MODE_TOGGLE] on modifier latches.
 */
@Composable
fun TerminalAccessoryBar(
    ctrlLatched: Boolean,
    altLatched: Boolean,
    applicationCursorKeys: Boolean,
    bracketedPasteMode: Boolean,
    onToggleCtrl: () -> Unit,
    onToggleAlt: () -> Unit,
    onSendText: (String) -> Boolean,
    onSendRawBytes: (ByteArray) -> Boolean,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
) {
    val context = LocalContext.current
    val tactile = LocalTactileEngine.current
    val barShape = RoundedCornerShape(MochyRadius.Lg)

    Row(
        modifier = modifier
            .fillMaxWidth()
            .graphicsLayer { alpha = if (enabled) 1f else 0.45f }
            .popoverGlass(
                shape = barShape,
                highOcclusionModal = false,
                elevation = MochyElevation.Elev1,
            )
            .horizontalScroll(rememberScrollState())
            .padding(horizontal = 6.dp, vertical = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        AccessoryKeyButton(
            label = "ESC",
            enabled = enabled,
            onClick = { onSendRawBytes(byteArrayOf(27)) },
        )
        AccessoryKeyButton(
            label = "TAB",
            enabled = enabled,
            onClick = { onSendRawBytes(byteArrayOf(9)) },
        )
        AccessoryKeyButton(
            label = "CTRL",
            latched = ctrlLatched,
            enabled = enabled,
            onClick = {
                tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                onToggleCtrl()
            },
        )
        AccessoryKeyButton(
            label = "ALT",
            latched = altLatched,
            enabled = enabled,
            onClick = {
                tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                onToggleAlt()
            },
        )
        AccessoryKeyButton(
            label = "↑",
            enabled = enabled,
            onClick = { onSendRawBytes(arrowKeyBytes('A', applicationCursorKeys)) },
        )
        AccessoryKeyButton(
            label = "↓",
            enabled = enabled,
            onClick = { onSendRawBytes(arrowKeyBytes('B', applicationCursorKeys)) },
        )
        AccessoryKeyButton(
            label = "←",
            enabled = enabled,
            onClick = { onSendRawBytes(arrowKeyBytes('D', applicationCursorKeys)) },
        )
        AccessoryKeyButton(
            label = "→",
            enabled = enabled,
            onClick = { onSendRawBytes(arrowKeyBytes('C', applicationCursorKeys)) },
        )
        AccessoryKeyButton(
            label = "/",
            enabled = enabled,
            onClick = { onSendText("/") },
        )
        AccessoryKeyButton(
            label = "-",
            enabled = enabled,
            onClick = { onSendText("-") },
        )
        AccessoryKeyButton(
            label = "粘贴",
            enabled = enabled,
            onClick = {
                val clip = readClipboardPlainText(context)
                if (!clip.isNullOrEmpty()) {
                    val payload = clip.toByteArray(StandardCharsets.UTF_8)
                    val bytes = if (bracketedPasteMode) {
                        BRACKETED_PASTE_START + payload + BRACKETED_PASTE_END
                    } else {
                        payload
                    }
                    if (onSendRawBytes(bytes)) {
                        tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                    }
                }
            },
        )
    }
}

@Composable
private fun AccessoryKeyButton(
    label: String,
    onClick: () -> Unit,
    latched: Boolean = false,
    enabled: Boolean = true,
) {
    val tokens = MochyTheme.tokens
    val keyShape = RoundedCornerShape(MochyRadius.Md)
    val bg = if (latched) tokens.accentFill2 else tokens.fill1
    val fg = if (latched) tokens.accentInk else tokens.ink
    val feedback = if (latched) MochyPressFeedback.AccentFill else MochyPressFeedback.RaisedNeutralFill

    Box(
        modifier = Modifier
            .keepFocusOnPress()
            .defaultMinSize(minWidth = 40.dp)
            .height(34.dp)
            .clip(keyShape)
            .background(bg, keyShape)
            .mochyClickable(
                enabled = enabled,
                role = Role.Button,
                feedback = feedback,
                shape = keyShape,
                onClick = onClick,
            )
            .padding(horizontal = 10.dp),
        contentAlignment = Alignment.Center,
    ) {
        MochyText(
            text = label,
            style = MochyTheme.typography.metaMono,
            color = fg,
            maxLines = 1,
        )
    }
}

/**
 * Floating quick-copy action bar rendered over [AnsiTerminalCanvas] when the user long-presses
 * a scrollback or active terminal row to copy either the highlighted line or the visible viewport.
 */
@Composable
internal fun TerminalSelectionActionBar(
    onCopyLine: () -> Unit,
    onCopyVisible: () -> Unit,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val barShape = RoundedCornerShape(MochyRadius.Md)
    Row(
        modifier = modifier
            .popoverGlass(shape = barShape, highOcclusionModal = true, elevation = MochyElevation.Elev2)
            .padding(horizontal = 6.dp, vertical = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        AccessoryKeyButton(label = "复制本行", onClick = onCopyLine)
        AccessoryKeyButton(label = "复制当前屏", onClick = onCopyVisible)
        MochyIconButton(
            onClick = onDismiss,
            contentDescription = "取消选择",
            size = MochyIconButtonSize.Sm,
        ) {
            MochyHugeicon(name = MochyIconName.X, tint = tokens.ink2, size = 14.dp)
        }
    }
}

private fun readClipboardPlainText(context: Context): String? {
    val manager = context.getSystemService(ClipboardManager::class.java) ?: return null
    val clip = manager.primaryClip ?: return null
    if (clip.itemCount <= 0) return null
    return clip.getItemAt(0)?.coerceToText(context)?.toString()
}
