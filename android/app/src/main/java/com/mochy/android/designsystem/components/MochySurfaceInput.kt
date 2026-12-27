package com.mochy.android.designsystem.components

import androidx.compose.animation.animateColorAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsFocusedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.KeyboardActionHandler
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.materials.MochyRimStyle
import com.mochy.android.designsystem.materials.mochyOuterFocusHalo
import com.mochy.android.designsystem.materials.mochySpecularRim
import com.mochy.android.designsystem.tokens.LocalMochyContentColor
import com.mochy.android.designsystem.tokens.LocalMochyImeComposingReporter
import com.mochy.android.designsystem.tokens.MochyFontFeatureSettings
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme

/**
 * Unfocused resting appearance of [MochySurfaceInput]:
 * - [GlassField]: `tokens.field` with 135° `1.dp` specular rim unfocused -> `1.dp tokens.mark` + `3.dp tokens.fill1` focus ring.
 * - [QuietFill]: Web `surface-input` utility — borderless `tokens.fill1` unfocused -> lifts to `tokens.field` + focus ring.
 */
enum class MochyInputSurfaceStyle {
    GlassField,
    QuietFill,
}

/**
 * Pure Compose Foundation `BasicTextField` input primitive (`SolidColor(tokens.accent)` cursor,
 * `tokens.ink3` placeholder, `NO_LIGATURES`, 135° specular rim / quiet fill -> `mark` + `fill1` focus ring).
 */
@Composable
fun MochySurfaceInput(
    value: String,
    onValueChange: (String) -> Unit,
    modifier: Modifier = Modifier,
    placeholder: String = "",
    enabled: Boolean = true,
    readOnly: Boolean = false,
    isError: Boolean = false,
    singleLine: Boolean = true,
    minLines: Int = 1,
    maxLines: Int = if (singleLine) 1 else Int.MAX_VALUE,
    minHeight: Dp = 40.dp,
    surfaceStyle: MochyInputSurfaceStyle = MochyInputSurfaceStyle.GlassField,
    shape: Shape = RoundedCornerShape(MochyRadius.Md),
    contentPadding: PaddingValues = PaddingValues(horizontal = 12.dp, vertical = 9.dp),
    textStyle: TextStyle = MochyTheme.typography.body,
    keyboardOptions: KeyboardOptions = KeyboardOptions.Default,
    keyboardActions: KeyboardActions = KeyboardActions.Default,
    visualTransformation: VisualTransformation = VisualTransformation.None,
    interactionSource: MutableInteractionSource? = null,
    leadingIcon: (@Composable () -> Unit)? = null,
    trailingIcon: (@Composable () -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val source = interactionSource ?: remember { MutableInteractionSource() }
    val isFocused by source.collectIsFocusedAsState()
    val imeReporter = LocalMochyImeComposingReporter.current
    val imeSourceKey = remember { Any() }

    var textFieldValueState by remember {
        mutableStateOf(TextFieldValue(text = value, selection = TextRange(value.length)))
    }
    val textFieldValue = if (textFieldValueState.text == value) {
        textFieldValueState
    } else {
        textFieldValueState.copy(
            text = value,
            selection = TextRange(
                textFieldValueState.selection.start.coerceIn(0, value.length),
                textFieldValueState.selection.end.coerceIn(0, value.length),
            ),
            composition = null,
        )
    }
    var lastTextValue by remember(value) { mutableStateOf(value) }
    val isComposing = enabled && !readOnly && textFieldValue.composition != null

    SideEffect {
        if (textFieldValue != textFieldValueState) {
            textFieldValueState = textFieldValue
        }
        imeReporter?.reportComposing(imeSourceKey, isComposing)
    }
    DisposableEffect(imeReporter, imeSourceKey) {
        onDispose { imeReporter?.reportComposing(imeSourceKey, false) }
    }

    val targetBackground = when {
        isFocused -> tokens.field
        surfaceStyle == MochyInputSurfaceStyle.GlassField -> tokens.field
        else -> tokens.fill1
    }
    val background by animateColorAsState(
        targetValue = targetBackground,
        animationSpec = MochyMotion.fadeSpec(reducedMotion),
        label = "mochy_input_bg",
    )

    val resolvedTextStyle = MochyFontFeatureSettings.enforce(
        textStyle.copy(color = tokens.ink),
    )

    BasicTextField(
        value = textFieldValue,
        onValueChange = { nextFieldValue ->
            textFieldValueState = nextFieldValue
            imeReporter?.reportComposing(imeSourceKey, enabled && !readOnly && nextFieldValue.composition != null)
            val textChanged = lastTextValue != nextFieldValue.text
            lastTextValue = nextFieldValue.text
            if (textChanged) onValueChange(nextFieldValue.text)
        },
        modifier = modifier
            .mochySurfaceInputChrome(
                enabled = enabled,
                isFocused = isFocused,
                isError = isError,
                minHeight = minHeight,
                surfaceStyle = surfaceStyle,
                shape = shape,
                background = background,
            ),
        enabled = enabled,
        readOnly = readOnly,
        textStyle = resolvedTextStyle,
        keyboardOptions = keyboardOptions,
        keyboardActions = keyboardActions,
        singleLine = singleLine,
        maxLines = maxLines,
        minLines = minLines,
        visualTransformation = visualTransformation,
        interactionSource = source,
        cursorBrush = SolidColor(tokens.accent),
        decorationBox = { innerTextField ->
            MochySurfaceInputDecorator(
                isEmpty = value.isEmpty(),
                placeholder = placeholder,
                singleLine = singleLine,
                maxLines = maxLines,
                minHeight = minHeight,
                contentPadding = contentPadding,
                resolvedTextStyle = resolvedTextStyle,
                leadingIcon = leadingIcon,
                trailingIcon = trailingIcon,
                innerTextField = innerTextField,
            )
        },
    )
}

/**
 * Compose Foundation `TextFieldState` overload of [MochySurfaceInput] exposing live IME
 * `state.composition` ranges so dialogs can guard hardware `Esc` / submit actions while CJK
 * composition is active.
 */
@Composable
fun MochySurfaceInput(
    state: TextFieldState,
    modifier: Modifier = Modifier,
    placeholder: String = "",
    enabled: Boolean = true,
    readOnly: Boolean = false,
    isError: Boolean = false,
    singleLine: Boolean = true,
    minLines: Int = 1,
    maxLines: Int = if (singleLine) 1 else Int.MAX_VALUE,
    minHeight: Dp = 40.dp,
    surfaceStyle: MochyInputSurfaceStyle = MochyInputSurfaceStyle.GlassField,
    shape: Shape = RoundedCornerShape(MochyRadius.Md),
    contentPadding: PaddingValues = PaddingValues(horizontal = 12.dp, vertical = 9.dp),
    textStyle: TextStyle = MochyTheme.typography.body,
    keyboardOptions: KeyboardOptions = KeyboardOptions.Default,
    onKeyboardAction: KeyboardActionHandler? = null,
    interactionSource: MutableInteractionSource? = null,
    leadingIcon: (@Composable () -> Unit)? = null,
    trailingIcon: (@Composable () -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val source = interactionSource ?: remember { MutableInteractionSource() }
    val isFocused by source.collectIsFocusedAsState()
    val imeReporter = LocalMochyImeComposingReporter.current
    val imeSourceKey = remember { Any() }
    val isComposing = enabled && !readOnly && state.composition != null
    SideEffect { imeReporter?.reportComposing(imeSourceKey, isComposing) }
    DisposableEffect(imeReporter, imeSourceKey) {
        onDispose { imeReporter?.reportComposing(imeSourceKey, false) }
    }
    val targetBackground = when {
        isFocused -> tokens.field
        surfaceStyle == MochyInputSurfaceStyle.GlassField -> tokens.field
        else -> tokens.fill1
    }
    val background by animateColorAsState(
        targetValue = targetBackground,
        animationSpec = MochyMotion.fadeSpec(reducedMotion),
        label = "mochy_input_state_bg",
    )
    val resolvedTextStyle = MochyFontFeatureSettings.enforce(textStyle.copy(color = tokens.ink))
    val lineLimits = if (singleLine) {
        TextFieldLineLimits.SingleLine
    } else {
        TextFieldLineLimits.MultiLine(minHeightInLines = minLines, maxHeightInLines = maxLines)
    }

    BasicTextField(
        state = state,
        modifier = modifier.mochySurfaceInputChrome(
            enabled = enabled,
            isFocused = isFocused,
            isError = isError,
            minHeight = minHeight,
            surfaceStyle = surfaceStyle,
            shape = shape,
            background = background,
        ),
        enabled = enabled,
        readOnly = readOnly,
        textStyle = resolvedTextStyle,
        keyboardOptions = keyboardOptions,
        onKeyboardAction = onKeyboardAction,
        lineLimits = lineLimits,
        interactionSource = source,
        cursorBrush = SolidColor(tokens.accent),
        decorator = { innerTextField ->
            MochySurfaceInputDecorator(
                isEmpty = state.text.isEmpty(),
                placeholder = placeholder,
                singleLine = singleLine,
                maxLines = maxLines,
                minHeight = minHeight,
                contentPadding = contentPadding,
                resolvedTextStyle = resolvedTextStyle,
                leadingIcon = leadingIcon,
                trailingIcon = trailingIcon,
                innerTextField = innerTextField,
            )
        },
    )
}

@Composable
private fun Modifier.mochySurfaceInputChrome(
    enabled: Boolean,
    isFocused: Boolean,
    isError: Boolean,
    minHeight: Dp,
    surfaceStyle: MochyInputSurfaceStyle,
    shape: Shape,
    background: androidx.compose.ui.graphics.Color,
): Modifier {
    val tokens = MochyTheme.tokens
    val borderModifier = when {
        isFocused -> Modifier.border(width = 1.dp, color = tokens.mark, shape = shape)
        isError -> Modifier.border(width = 1.dp, color = tokens.danger, shape = shape)
        surfaceStyle == MochyInputSurfaceStyle.GlassField ->
            Modifier.mochySpecularRim(shape = shape, style = MochyRimStyle.Standard)
        else -> Modifier
    }
    return this
        .fillMaxWidth()
        .defaultMinSize(minHeight = minHeight)
        .let { mod ->
            if (isFocused && enabled) {
                mod.mochyOuterFocusHalo(shape = shape, haloColor = tokens.fill1, haloWidth = 3.dp)
            } else {
                mod
            }
        }
        .graphicsLayer { alpha = if (enabled) 1f else 0.45f }
        .clip(shape)
        .background(background, shape)
        .then(borderModifier)
}

@Composable
private fun MochySurfaceInputDecorator(
    isEmpty: Boolean,
    placeholder: String,
    singleLine: Boolean,
    maxLines: Int,
    minHeight: Dp,
    contentPadding: PaddingValues,
    resolvedTextStyle: TextStyle,
    leadingIcon: (@Composable () -> Unit)?,
    trailingIcon: (@Composable () -> Unit)?,
    innerTextField: @Composable () -> Unit,
) {
    val tokens = MochyTheme.tokens
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = minHeight)
            .padding(contentPadding),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = if (singleLine) Alignment.CenterVertically else Alignment.Top,
    ) {
        if (leadingIcon != null) {
            CompositionLocalProvider(LocalMochyContentColor provides tokens.ink3) {
                leadingIcon()
            }
        }
        Box(
            modifier = Modifier.weight(1f),
            contentAlignment = if (singleLine) Alignment.CenterStart else Alignment.TopStart,
        ) {
            if (isEmpty && placeholder.isNotEmpty()) {
                MochyText(
                    text = placeholder,
                    style = resolvedTextStyle,
                    color = tokens.ink3,
                    maxLines = if (singleLine) 1 else maxLines,
                )
            }
            innerTextField()
        }
        if (trailingIcon != null) {
            CompositionLocalProvider(LocalMochyContentColor provides tokens.ink2) {
                trailingIcon()
            }
        }
    }
}
