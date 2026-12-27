package com.mochy.android.designsystem.components

import androidx.activity.compose.BackHandler
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.captionBar
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.systemBars
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.clearText
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.foundation.text.input.setTextAndPlaceCursorAtEnd
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.paneTitle
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.flow.distinctUntilChanged
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.popoverGlass
import com.mochy.android.designsystem.tokens.EscapePriority
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.LocalMochyEscapeRegistrar
import com.mochy.android.designsystem.tokens.LocalMochyIsImeComposing
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme

/**
 * Layer-3 centered high-occlusion (`tokens.raisedSolid` `1.0f`, zero blur) confirm modal
 * matching `web/src/components/settings/ui/ConfirmDialog.vue` and `docs/android-ui-spec.md` §3.2.
 *
 * On mobile portrait (`< 600.dp`), action buttons stack vertically with Confirm on top
 * (`DangerSolid` for destructive confirmations, `Primary` otherwise) and `Quiet` Cancel below.
 */
@Composable
fun MochyConfirmDialog(
    visible: Boolean,
    title: String,
    confirmLabel: String,
    onConfirm: () -> Unit,
    onDismissRequest: () -> Unit,
    modifier: Modifier = Modifier,
    body: String? = null,
    cancelLabel: String = "取消",
    isDanger: Boolean = false,
    confirmEnabled: Boolean = true,
    escapePriority: Int = EscapePriority.MODAL_DIALOG,
) {
    MochyModalCardHost(
        visible = visible,
        title = title,
        onDismissRequest = onDismissRequest,
        escapePriority = escapePriority,
        modifier = modifier,
    ) {
        MochyText(
            text = title,
            style = MochyTheme.typography.heading,
            color = MochyTheme.tokens.ink,
        )
        if (!body.isNullOrEmpty()) {
            MochyText(
                text = body,
                style = MochyTheme.typography.body,
                color = MochyTheme.tokens.ink2,
                modifier = Modifier.padding(top = 8.dp),
            )
        }
        MochyModalActionButtons(
            confirmLabel = confirmLabel,
            cancelLabel = cancelLabel,
            isDanger = isDanger,
            confirmEnabled = confirmEnabled,
            onConfirm = onConfirm,
            onCancel = onDismissRequest,
            modifier = Modifier.padding(top = 20.dp),
        )
    }
}

/**
 * Layer-3 centered high-occlusion (`tokens.raisedSolid` `1.0f`, zero blur) text input modal
 * for rename, folder creation, and single-field prompts.
 */
@Composable
fun MochyInputDialog(
    visible: Boolean,
    title: String,
    value: String,
    onValueChange: (String) -> Unit,
    confirmLabel: String,
    onConfirm: () -> Unit,
    onDismissRequest: () -> Unit,
    modifier: Modifier = Modifier,
    body: String? = null,
    placeholder: String = "",
    errorMessage: String? = null,
    cancelLabel: String = "取消",
    confirmEnabled: Boolean = value.isNotBlank(),
    singleLine: Boolean = true,
    imeAction: ImeAction = ImeAction.Done,
    escapePriority: Int = EscapePriority.MODAL_DIALOG,
) {
    val tokens = MochyTheme.tokens
    val textFieldState = rememberTextFieldState(initialText = value, initialSelection = TextRange(value.length))
    val currentValue by rememberUpdatedState(value)
    val currentOnValueChange by rememberUpdatedState(onValueChange)
    val lastDispatched = remember { arrayOf(value) }
    val isComposing = visible && textFieldState.composition != null

    LaunchedEffect(visible) {
        if (visible && textFieldState.text.toString() != currentValue) {
            lastDispatched[0] = currentValue
            if (currentValue.isEmpty()) textFieldState.clearText()
            else textFieldState.setTextAndPlaceCursorAtEnd(currentValue)
        }
    }
    LaunchedEffect(value) {
        if (value != lastDispatched[0] && textFieldState.composition == null && textFieldState.text.toString() != value) {
            lastDispatched[0] = value
            if (value.isEmpty()) textFieldState.clearText()
            else textFieldState.setTextAndPlaceCursorAtEnd(value)
        }
    }
    LaunchedEffect(textFieldState) {
        snapshotFlow { textFieldState.text.toString() }
            .distinctUntilChanged()
            .collect { editorText ->
                if (editorText != currentValue) {
                    lastDispatched[0] = editorText
                    currentOnValueChange(editorText)
                }
            }
    }

    val safeOnConfirm: () -> Unit = {
        if (confirmEnabled && textFieldState.composition == null) onConfirm()
    }

    MochyModalCardHost(
        visible = visible,
        title = title,
        onDismissRequest = onDismissRequest,
        isImeComposing = isComposing,
        escapePriority = escapePriority,
        modifier = modifier,
    ) {
        MochyText(
            text = title,
            style = MochyTheme.typography.heading,
            color = tokens.ink,
        )
        if (!body.isNullOrEmpty()) {
            MochyText(
                text = body,
                style = MochyTheme.typography.body,
                color = tokens.ink2,
                modifier = Modifier.padding(top = 8.dp),
            )
        }
        MochySurfaceInput(
            state = textFieldState,
            placeholder = placeholder,
            isError = !errorMessage.isNullOrEmpty(),
            singleLine = singleLine,
            keyboardOptions = KeyboardOptions(imeAction = imeAction),
            onKeyboardAction = { safeOnConfirm() },
            modifier = Modifier.padding(top = 14.dp),
        )
        if (!errorMessage.isNullOrEmpty()) {
            MochyText(
                text = errorMessage,
                style = MochyTheme.typography.caption,
                color = tokens.dangerInk,
                modifier = Modifier.padding(top = 6.dp),
            )
        }
        MochyModalActionButtons(
            confirmLabel = confirmLabel,
            cancelLabel = cancelLabel,
            isDanger = false,
            confirmEnabled = confirmEnabled,
            onConfirm = safeOnConfirm,
            onCancel = onDismissRequest,
            modifier = Modifier.padding(top = 20.dp),
        )
    }
}

@Composable
fun MochyModalCardHost(
    visible: Boolean,
    title: String,
    onDismissRequest: () -> Unit,
    modifier: Modifier = Modifier,
    dismissEnabled: Boolean = true,
    maxCardWidthDp: Dp? = null,
    isImeComposing: Boolean = false,
    escapePriority: Int = EscapePriority.MODAL_DIALOG,
    cardContentSpacing: Dp = 0.dp,
    content: @Composable ColumnScope.() -> Unit,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val adaptiveMetrics = LocalMochyAdaptiveMetrics.current
    val escapeRegistrar = LocalMochyEscapeRegistrar.current
    val currentOnDismiss by rememberUpdatedState(onDismissRequest)
    val currentDismissEnabled by rememberUpdatedState(dismissEnabled)
    val currentIsImeComposing by rememberUpdatedState(isImeComposing || LocalMochyIsImeComposing.current)
    val density = LocalDensity.current
    val modalShape = RoundedCornerShape(MochyRadius.Xl)
    val modalMaxWidth = maxCardWidthDp ?: if (adaptiveMetrics.isRegularShell) 420.dp else 384.dp
    var originWindowYdp by remember { mutableFloatStateOf(0f) }

    BackHandler(enabled = visible) { if (currentDismissEnabled) currentOnDismiss() }
    DisposableEffect(visible, escapeRegistrar, escapePriority) {
        if (!visible || escapeRegistrar == null) {
            onDispose {}
        } else {
            val unregister = escapeRegistrar.register(escapePriority) {
                if (currentIsImeComposing) {
                    false
                } else {
                    if (currentDismissEnabled) currentOnDismiss()
                    true
                }
            }
            onDispose { unregister() }
        }
    }

    BoxWithConstraints(
        modifier = modifier
            .fillMaxSize()
            .onGloballyPositioned { coords ->
                val yDp = with(density) { coords.positionInWindow().y.toDp().value }
                if (yDp != originWindowYdp) originWindowYdp = yDp
            },
    ) {
        val placement = rememberTabletopPanePlacement(
            metrics = adaptiveMetrics,
            containerHeightDp = maxHeight.value,
            originWindowYdp = originWindowYdp,
            minLowerPaneDp = 220f,
            panePaddingReserveDp = 32f,
        )
        val safeInsets = when (placement.target) {
            TabletopPaneTarget.LOWER -> WindowInsets.systemBars.union(WindowInsets.ime).union(WindowInsets.displayCutout)
                .only(WindowInsetsSides.Bottom + WindowInsetsSides.Horizontal)
            TabletopPaneTarget.UPPER -> WindowInsets.systemBars.union(WindowInsets.captionBar).union(WindowInsets.displayCutout)
                .only(WindowInsetsSides.Top + WindowInsetsSides.Horizontal)
            TabletopPaneTarget.FULL -> WindowInsets.systemBars.union(WindowInsets.captionBar)
                .union(WindowInsets.ime).union(WindowInsets.displayCutout)
                .only(WindowInsetsSides.Horizontal + WindowInsetsSides.Vertical)
        }

        // Sibling Node 1: Dimming scrim
        AnimatedVisibility(
            visible = visible,
            enter = fadeIn(animationSpec = MochyMotion.fadeSpec(reducedMotion)),
            exit = fadeOut(animationSpec = MochyMotion.fadeSpec(reducedMotion)),
        ) {
            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .background(tokens.dialogBackdrop)
                    .clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                        onClick = { if (currentDismissEnabled) currentOnDismiss() },
                    ),
            )
        }

        // Sibling Node 2: Centered `tokens.raisedSolid` (1.0f opaque, zero blur) modal card clear of fold & IME
        Box(
            modifier = Modifier
                .fillMaxSize()
                .padding(top = placement.containerTopPadDp.dp, bottom = placement.containerBottomPadDp.dp),
            contentAlignment = Alignment.Center,
        ) {
            AnimatedVisibility(
                visible = visible,
                enter = fadeIn(MochyMotion.fadeSpec(reducedMotion)) +
                    scaleIn(animationSpec = MochyMotion.popSpec(reducedMotion), initialScale = if (reducedMotion) 1f else 0.96f),
                exit = fadeOut(MochyMotion.fadeSpec(reducedMotion)) +
                    scaleOut(animationSpec = MochyMotion.fadeSpec(reducedMotion), targetScale = if (reducedMotion) 1f else 0.98f),
            ) {
                Column(
                    modifier = Modifier
                        .windowInsetsPadding(safeInsets)
                        .padding(16.dp)
                        .widthIn(max = modalMaxWidth)
                        .fillMaxWidth()
                        .semantics { paneTitle = title }
                        .popoverGlass(shape = modalShape, highOcclusionModal = true, elevation = MochyElevation.Elev2)
                        .clickable(interactionSource = remember { MutableInteractionSource() }, indication = null, onClick = {})
                        .verticalScroll(rememberScrollState())
                        .padding(start = 20.dp, end = 20.dp, top = 16.dp, bottom = 20.dp),
                    verticalArrangement = Arrangement.spacedBy(cardContentSpacing),
                    content = content,
                )
            }
        }
    }
}

@Composable
fun MochyModalActionButtons(
    confirmLabel: String,
    cancelLabel: String,
    isDanger: Boolean,
    confirmEnabled: Boolean,
    onConfirm: () -> Unit,
    onCancel: () -> Unit,
    modifier: Modifier = Modifier,
    cancelEnabled: Boolean = true,
) {
    val confirmVariant = if (isDanger) MochyButtonVariant.DangerSolid else MochyButtonVariant.Primary
    val isRegularShell = LocalMochyAdaptiveMetrics.current.isRegularShell
    if (!isRegularShell) {
        Column(modifier = modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            MochyButton(text = confirmLabel, onClick = onConfirm, variant = confirmVariant, enabled = confirmEnabled, fullWidth = true)
            MochyButton(text = cancelLabel, onClick = onCancel, variant = MochyButtonVariant.Quiet, enabled = cancelEnabled, fullWidth = true)
        }
    } else {
        Row(modifier = modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End)) {
            MochyButton(text = cancelLabel, onClick = onCancel, variant = MochyButtonVariant.Quiet, enabled = cancelEnabled)
            MochyButton(text = confirmLabel, onClick = onConfirm, variant = confirmVariant, enabled = confirmEnabled)
        }
    }
}
