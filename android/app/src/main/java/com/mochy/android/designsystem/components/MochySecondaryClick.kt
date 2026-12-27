package com.mochy.android.designsystem.components

import androidx.compose.foundation.hoverable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.pointer.PointerEventType
import androidx.compose.ui.input.pointer.PointerIcon
import androidx.compose.ui.input.pointer.isSecondaryPressed
import androidx.compose.ui.input.pointer.pointerHoverIcon
import androidx.compose.ui.input.pointer.pointerInput

/**
 * Shared desktop/tablet mouse secondary-click modifier attaching hover tracking, hand cursor
 * affordance, and a stable secondary-button press listener without capturing stale lambdas.
 */
@Composable
fun Modifier.mochySecondaryClick(
    enabled: Boolean = true,
    interactionSource: MutableInteractionSource? = null,
    showHandCursor: Boolean = true,
    onSecondaryClick: () -> Unit,
): Modifier {
    val currentOnSecondaryClick by rememberUpdatedState(onSecondaryClick)
    val hoverSource = interactionSource ?: remember { MutableInteractionSource() }
    val withHover = this
        .hoverable(interactionSource = hoverSource, enabled = enabled)
        .let { mod ->
            if (enabled && showHandCursor) mod.pointerHoverIcon(PointerIcon.Hand) else mod
        }
    if (!enabled) return withHover
    return withHover.pointerInput(Unit) {
        awaitPointerEventScope {
            while (true) {
                val event = awaitPointerEvent()
                if (event.type == PointerEventType.Press && event.buttons.isSecondaryPressed) {
                    event.changes.forEach { it.consume() }
                    currentOnSecondaryClick()
                }
            }
        }
    }
}
