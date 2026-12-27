package com.mochy.android.features.settings

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyPillOption
import com.mochy.android.designsystem.components.MochyPillToggle
import com.mochy.android.designsystem.components.MochyPillToggleStyle
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySwitch
import com.mochy.android.designsystem.components.MochySwitchSize
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.popoverGlass
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

/**
 * Floating Tier-3 frosted-glass save/discard bar anchored above the bottom safe area whenever a
 * settings section has uncommitted draft edits.
 */
@Composable
fun MochySaveBar(
    visible: Boolean,
    isSaving: Boolean,
    onSave: () -> Unit,
    onDiscard: () -> Unit,
    modifier: Modifier = Modifier,
    validationError: String? = null,
    saveLabel: String = "保存",
    discardLabel: String = "放弃",
    saveEnabled: Boolean = true,
    allowRetryOnError: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val barShape = RoundedCornerShape(MochyRadius.Xl)

    AnimatedVisibility(
        visible = visible,
        modifier = modifier,
        enter = fadeIn(MochyMotion.fadeSpec(reducedMotion)) +
            slideInVertically(MochyMotion.popSpec(reducedMotion)) { it },
        exit = fadeOut(MochyMotion.fadeSpec(reducedMotion)) +
            slideOutVertically(MochyMotion.fadeSpec(reducedMotion)) { it },
    ) {
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .windowInsetsPadding(WindowInsets.navigationBars.union(WindowInsets.ime))
                .padding(horizontal = 16.dp, vertical = 12.dp),
            contentAlignment = Alignment.Center,
        ) {
            Row(
                modifier = Modifier
                    .widthIn(max = 480.dp)
                    .fillMaxWidth()
                    .popoverGlass(shape = barShape, elevation = MochyElevation.Elev2)
                    .padding(horizontal = 14.dp, vertical = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyText(
                    text = validationError?.takeIf { it.isNotBlank() } ?: "有未保存的修改",
                    style = typography.captionMedium,
                    color = if (!validationError.isNullOrBlank()) tokens.dangerInk else tokens.ink2,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                MochyButton(
                    text = discardLabel,
                    onClick = onDiscard,
                    variant = MochyButtonVariant.Ghost,
                    size = MochyButtonSize.Sm,
                    enabled = !isSaving,
                )
                MochyButton(
                    text = if (isSaving) "保存中…" else saveLabel,
                    onClick = onSave,
                    variant = MochyButtonVariant.Primary,
                    size = MochyButtonSize.Sm,
                    enabled = saveEnabled && !isSaving && (validationError.isNullOrBlank() || allowRetryOnError),
                )
            }
        }
    }
}

/** Frameless flat settings group on `MochyWindowCanvas` with `2.dp` row rhythm. */
@Composable
internal fun MochySettingsGroup(
    title: String,
    modifier: Modifier = Modifier,
    trailing: (@Composable () -> Unit)? = null,
    enabled: Boolean = true,
    content: @Composable ColumnScope.() -> Unit,
) {
    val tokens = MochyTheme.tokens
    Column(
        modifier = modifier
            .fillMaxWidth()
            .graphicsLayer { alpha = if (enabled) 1f else 0.50f },
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth().padding(horizontal = 4.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyText(
                text = title,
                style = MochyTheme.typography.caption,
                color = tokens.ink3,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            trailing?.invoke()
        }
        Column(
            modifier = Modifier.fillMaxWidth(),
            verticalArrangement = Arrangement.spacedBy(2.dp),
            content = content,
        )
    }
}

/** Full-row flat toggle switch keeping the entire row tappable with `Role.Switch`. */
@Composable
internal fun MochySettingsSwitchRow(
    title: String,
    checked: Boolean,
    onCheckedChange: (Boolean) -> Unit,
    modifier: Modifier = Modifier,
    subtitle: String? = null,
    enabled: Boolean = true,
) {
    val tactile = LocalTactileEngine.current
    val shape = RoundedCornerShape(MochyRadius.Md)
    Row(
        modifier = modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 48.dp)
            .clip(shape)
            .toggleable(
                value = checked,
                enabled = enabled,
                role = Role.Switch,
                onValueChange = { next ->
                    tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                    onCheckedChange(next)
                },
            )
            .padding(horizontal = 8.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        SettingsRowLabel(
            title = title,
            subtitle = subtitle,
            modifier = Modifier.weight(1f).graphicsLayer { alpha = if (enabled) 1f else 0.50f },
        )
        MochySwitch(
            checked = checked,
            onCheckedChange = null,
            size = MochySwitchSize.Regular,
            enabled = enabled,
        )
    }
}

/** Responsive segmented control row stacking vertically below `420.dp`. */
@Composable
internal fun <T> MochySettingsPillRow(
    title: String,
    options: List<MochyPillOption<T>>,
    selectedValue: T,
    onSelect: (T) -> Unit,
    modifier: Modifier = Modifier,
    subtitle: String? = null,
    enabled: Boolean = true,
) {
    val tactile = LocalTactileEngine.current
    val pill: @Composable () -> Unit = {
        MochyPillToggle(
            options = options,
            selectedValue = selectedValue,
            onSelect = { next ->
                tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                onSelect(next)
            },
            style = MochyPillToggleStyle.Standard,
            enabled = enabled,
        )
    }

    BoxWithConstraints(
        modifier = modifier
            .fillMaxWidth()
            .padding(horizontal = 8.dp, vertical = 8.dp)
            .graphicsLayer { alpha = if (enabled) 1f else 0.50f },
    ) {
        if (maxWidth < 420.dp) {
            Column(modifier = Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                SettingsRowLabel(title = title, subtitle = subtitle)
                pill()
            }
        } else {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(12.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                SettingsRowLabel(title = title, subtitle = subtitle, modifier = Modifier.weight(1f))
                pill()
            }
        }
    }
}

@Composable
private fun SettingsRowLabel(title: String, subtitle: String?, modifier: Modifier = Modifier) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    Column(modifier = modifier, verticalArrangement = Arrangement.spacedBy(2.dp)) {
        MochyText(text = title, style = typography.body, color = tokens.ink)
        if (!subtitle.isNullOrBlank()) {
            MochyText(text = subtitle, style = typography.caption, color = tokens.ink2)
        }
    }
}

/** Shared selectable filter/override chip with compact visuals inside a `48.dp` touch target. */
@Composable
internal fun MochySelectableChip(
    label: String,
    selected: Boolean,
    enabled: Boolean = true,
    showCheckmark: Boolean = true,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Md)
    Box(
        modifier = Modifier
            .defaultMinSize(minHeight = 48.dp)
            .mochyClickable(
                enabled = enabled,
                feedback = MochyPressFeedback.NeutralFill,
                shape = shape,
                onClick = onClick,
            ),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            modifier = Modifier
                .clip(shape)
                .background(if (selected) tokens.accentFill1 else tokens.fill1, shape)
                .padding(horizontal = 10.dp, vertical = 6.dp),
            horizontalArrangement = Arrangement.spacedBy(4.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            if (selected && showCheckmark) {
                MochyHugeicon(name = MochyIconName.Check, tint = tokens.accentInk, size = 12.dp)
            }
            MochyText(
                text = label,
                style = MochyTheme.typography.captionMedium,
                color = if (selected) tokens.accentInk else tokens.ink2,
            )
        }
    }
}

/** Compact semantic status or error banner shared across settings pages. */
@Composable
internal fun SettingsStatusBanner(
    message: String,
    isError: Boolean,
    modifier: Modifier = Modifier,
    onDismiss: (() -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Lg)
    val bg = if (isError) tokens.dangerSoft else tokens.okSoft
    val fg = if (isError) tokens.dangerInk else tokens.okInk
    val icon = if (isError) MochyIconName.AlertCircle else MochyIconName.Check

    Row(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(bg, shape)
            .let { mod ->
                if (onDismiss != null) {
                    mod.mochyClickable(feedback = MochyPressFeedback.None, shape = shape, onClick = onDismiss)
                } else {
                    mod
                }
            }
            .padding(horizontal = 12.dp, vertical = 10.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(name = icon, tint = fg, size = 15.dp)
        MochyText(
            text = message,
            style = MochyTheme.typography.caption,
            color = fg,
            modifier = Modifier.weight(1f),
        )
    }
}
