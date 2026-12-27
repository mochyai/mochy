package com.mochy.android.features.settings

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySheetScaffold
import com.mochy.android.designsystem.components.MochySlider
import com.mochy.android.designsystem.components.MochySurfaceInput
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.ToolStatusTick
import com.mochy.android.designsystem.components.ToolTickState
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.mochyElevation
import com.mochy.android.designsystem.tokens.AccentSelection
import com.mochy.android.designsystem.tokens.MochyPalette
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.designsystem.tokens.ProvidePromotedQuietInk
import com.mochy.android.domain.session.LightStyle
import kotlin.math.roundToInt

/** Live chat bubble preview card reacting in real time to theme, accent, and shadow changes. */
@Composable
internal fun LiveBubblePreviewCard() {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val containerShape = RoundedCornerShape(MochyRadius.Xl)
    val userBubbleShape = RoundedCornerShape(
        topStart = MochyRadius.Lg,
        topEnd = MochyRadius.Lg,
        bottomEnd = MochyRadius.Sm,
        bottomStart = MochyRadius.Lg,
    )
    val assistantBubbleShape = RoundedCornerShape(
        topStart = MochyRadius.Sm,
        topEnd = MochyRadius.Lg,
        bottomEnd = MochyRadius.Lg,
        bottomStart = MochyRadius.Lg,
    )

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(containerShape)
            .background(tokens.plate, containerShape)
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        MochyText(text = "实时预览", style = typography.meta, color = tokens.ink3)

        Box(modifier = Modifier.fillMaxWidth(), contentAlignment = Alignment.CenterEnd) {
            ProvidePromotedQuietInk {
                Box(
                    modifier = Modifier
                        .mochyElevation(MochyElevation.Bubble, userBubbleShape)
                        .clip(userBubbleShape)
                        .background(tokens.bubbleUser, userBubbleShape)
                        .padding(horizontal = 12.dp, vertical = 8.dp),
                ) {
                    MochyText(
                        text = "这套配色和阴影看起来如何？",
                        style = typography.body,
                        color = tokens.ink,
                    )
                }
            }
        }

        ProvidePromotedQuietInk {
            Column(
                modifier = Modifier
                    .mochyElevation(MochyElevation.Bubble, assistantBubbleShape)
                    .clip(assistantBubbleShape)
                    .background(tokens.bubbleAssistant, assistantBubbleShape)
                    .padding(horizontal = 12.dp, vertical = 9.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Row(
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    ToolStatusTick(state = ToolTickState.Done)
                    MochyText(
                        text = "检查对比度与窗光通透感",
                        style = typography.captionMedium,
                        color = tokens.inkSoft,
                    )
                }
                MochyText(
                    text = "所有强调墨色与中性文字均通过 OKLCH 对比度拟合。",
                    style = typography.body,
                    color = tokens.ink,
                )
            }
        }
    }
}

@Composable
internal fun AccentSwatchButton(
    label: String,
    swatchColor: Color,
    selected: Boolean,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    Box(
        modifier = Modifier
            .size(36.dp)
            .semantics { contentDescription = label }
            .mochyClickable(
                role = Role.RadioButton,
                feedback = MochyPressFeedback.SpringScale,
                shape = CircleShape,
                onClick = onClick,
            )
            .let { if (selected) it.border(2.dp, tokens.ink, CircleShape) else it },
        contentAlignment = Alignment.Center,
    ) {
        Box(
            modifier = Modifier
                .size(22.dp)
                .clip(CircleShape)
                .background(swatchColor, CircleShape)
                .border(1.dp, tokens.line, CircleShape),
        )
    }
}

@Composable
internal fun CustomAccentSwatchButton(
    selected: Boolean,
    previewColor: Color,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    Box(
        modifier = Modifier
            .size(36.dp)
            .semantics { contentDescription = AccentSelection.Custom.CUSTOM_LABEL_ZH }
            .mochyClickable(
                role = Role.RadioButton,
                feedback = MochyPressFeedback.SpringScale,
                shape = CircleShape,
                onClick = onClick,
            )
            .let { if (selected) it.border(2.dp, tokens.ink, CircleShape) else it },
        contentAlignment = Alignment.Center,
    ) {
        Box(
            modifier = Modifier
                .size(22.dp)
                .clip(CircleShape)
                .background(previewColor, CircleShape)
                .border(1.dp, tokens.lineStrong, CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            MochyHugeicon(
                name = MochyIconName.Palette,
                tint = if (selected) tokens.onAccent else tokens.ink2,
                size = 12.dp,
            )
        }
    }
}

/** Custom OKLCH hue slider + hex picker sheet routed through `MochyPalette.derive`. */
@Composable
internal fun CustomAccentPickerSheet(
    visible: Boolean,
    initialSelection: AccentSelection,
    isDark: Boolean,
    lightStyle: LightStyle,
    onDismiss: () -> Unit,
    onApply: (String) -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    var hueDeg by remember(visible, initialSelection) {
        mutableFloatStateOf(initialSelection.toAccentSpec().hue.toFloat().coerceIn(0f, 360f))
    }
    var hexInput by remember(visible, initialSelection) {
        mutableStateOf(
            (initialSelection as? AccentSelection.Custom)?.hexOrHue
                ?.takeIf { it.startsWith("#") }
                .orEmpty(),
        )
    }
    val parsedHex = remember(hexInput) {
        if (hexInput.isBlank()) null else AccentSelection.Custom.fromHex(hexInput)
    }
    val previewSelection = parsedHex ?: AccentSelection.Custom.fromHue(hueDeg.toDouble())
    val previewTokens = remember(previewSelection, isDark, lightStyle) {
        MochyPalette.derive(selection = previewSelection, isDark = isDark, lightStyle = lightStyle)
    }

    MochySheetScaffold(visible = visible, onDismissRequest = onDismiss, sheetTitle = "自定义主题色") {
        Column(
            modifier = Modifier.fillMaxWidth().padding(horizontal = 20.dp, vertical = 12.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyText(text = "自定义主题色", style = typography.heading, color = tokens.ink)
                Box(
                    modifier = Modifier
                        .size(26.dp)
                        .clip(CircleShape)
                        .background(previewTokens.accent, CircleShape)
                        .border(1.dp, tokens.line, CircleShape),
                )
            }

            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    MochyText(text = "OKLCH 色相", style = typography.captionMedium, color = tokens.inkSoft)
                    MochyText(text = "${hueDeg.roundToInt()}°", style = typography.metaMono, color = tokens.ink2)
                }
                MochySlider(
                    value = hueDeg,
                    onValueChange = {
                        hueDeg = it
                        hexInput = ""
                    },
                    valueRange = 0f..360f,
                    fillColor = previewTokens.accent,
                )
            }

            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                MochyText(text = "或输入 Hex 色值", style = typography.captionMedium, color = tokens.inkSoft)
                MochySurfaceInput(
                    value = hexInput,
                    onValueChange = { hexInput = it },
                    placeholder = "#6E56CF",
                    isError = hexInput.isNotBlank() && parsedHex == null,
                )
                if (hexInput.isNotBlank() && parsedHex == null) {
                    MochyText(
                        text = "请输入 3 位或 6 位十六进制颜色，例如 #6E56CF",
                        style = typography.caption,
                        color = tokens.dangerInk,
                    )
                }
            }

            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End),
            ) {
                MochyButton(text = "取消", onClick = onDismiss, variant = MochyButtonVariant.Quiet, size = MochyButtonSize.Md)
                MochyButton(
                    text = "应用配色",
                    onClick = { onApply(parsedHex?.hexOrHue ?: "${hueDeg.roundToInt()}") },
                    variant = MochyButtonVariant.Primary,
                    size = MochyButtonSize.Md,
                    enabled = hexInput.isBlank() || parsedHex != null,
                )
            }
        }
    }
}
