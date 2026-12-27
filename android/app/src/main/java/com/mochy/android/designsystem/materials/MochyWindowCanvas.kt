package com.mochy.android.designsystem.materials

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import com.mochy.android.designsystem.tokens.MochyTheme

/**
 * Layer-0 edge-to-edge uniform distant-light window canvas (`docs/mobile-design-system.md` §1.1).
 *
 * Paints flat `tokens.canvas` directly without legacy radial skylight beams; directional lighting
 * is carried exclusively by 135° specular rims, recessed selector grooves, and hueless shadows.
 */
@Composable
fun MochyWindowCanvas(
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens

    Canvas(modifier = modifier.fillMaxSize()) {
        if (size.width <= 0f || size.height <= 0f) return@Canvas
        drawRect(color = tokens.canvas)
    }
}

/**
 * Layer-0 edge-to-edge uniform window canvas container wrapping Layer 1..3 children.
 */
@Composable
fun MochyWindowCanvas(
    modifier: Modifier = Modifier,
    contentAlignment: Alignment = Alignment.TopStart,
    content: @Composable BoxScope.() -> Unit,
) {
    Box(
        modifier = modifier.fillMaxSize(),
        contentAlignment = contentAlignment,
    ) {
        MochyWindowCanvas(modifier = Modifier.matchParentSize())
        content()
    }
}
