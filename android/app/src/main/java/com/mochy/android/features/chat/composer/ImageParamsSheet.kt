package com.mochy.android.features.chat.composer

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySheetScaffold
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.ImageGenParams
import com.mochy.android.domain.session.ModelImageCapabilities
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

/**
 * Layer-3 `MochySheetScaffold` for configuring model-supported [ImageGenParams] (aspect ratio,
 * resolution, image count, quality, and background) with one-tap reset to automatic defaults.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun ImageGenParamsSheet(
    visible: Boolean,
    params: ImageGenParams,
    capabilities: ModelImageCapabilities,
    onUpdateParams: (ImageGenParams) -> Unit,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val tactile = LocalTactileEngine.current

    MochySheetScaffold(
        visible = visible,
        onDismissRequest = onDismiss,
        modifier = modifier,
        sheetTitle = "画图参数",
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 8.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Row(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyHugeicon(name = MochyIconName.SlidersHorizontal, tint = tokens.ink2, size = 16.dp)
                MochyText(
                    text = "画图参数",
                    style = MochyTheme.typography.heading,
                    color = tokens.ink,
                )
            }

            MochyButton(
                text = "重置",
                onClick = {
                    tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                    onUpdateParams(ImageGenParams())
                },
                variant = MochyButtonVariant.Ghost,
                size = MochyButtonSize.Sm,
                enabled = params.nonAutoOptionCount > 0,
            )
        }

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(start = 16.dp, end = 16.dp, bottom = 20.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            if (capabilities.aspectRatios.isNotEmpty()) {
                OptionGroupSection(
                    title = "画幅比例",
                    options = listOf<String?>(null) + capabilities.aspectRatios,
                    selected = params.aspectRatio,
                    labelFor = { it ?: "自动" },
                    onSelect = { ratio ->
                        tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                        onUpdateParams(params.copy(aspectRatio = ratio))
                    },
                )
            }

            if (capabilities.resolutions.isNotEmpty()) {
                OptionGroupSection(
                    title = "分辨率",
                    options = listOf<String?>(null) + capabilities.resolutions,
                    selected = params.resolution,
                    labelFor = { it ?: "自动" },
                    onSelect = { resolution ->
                        tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                        onUpdateParams(params.copy(resolution = resolution))
                    },
                )
            }

            if (capabilities.maxCount > 1) {
                val counts = listOf<Int?>(null) + (1..capabilities.maxCount.coerceAtMost(4)).toList()
                OptionGroupSection(
                    title = "生成数量",
                    options = counts,
                    selected = params.count,
                    labelFor = { c -> if (c == null) "自动" else "$c 张" },
                    onSelect = { count ->
                        tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                        onUpdateParams(params.copy(count = count))
                    },
                )
            }

            if (capabilities.qualities.isNotEmpty()) {
                OptionGroupSection(
                    title = "画质",
                    options = listOf<String?>(null) + capabilities.qualities,
                    selected = params.quality,
                    labelFor = { it ?: "自动" },
                    onSelect = { quality ->
                        tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                        onUpdateParams(params.copy(quality = quality))
                    },
                )
            }

            if (capabilities.backgrounds.isNotEmpty()) {
                OptionGroupSection(
                    title = "背景",
                    options = listOf<String?>(null) + capabilities.backgrounds,
                    selected = params.background,
                    labelFor = { it ?: "自动" },
                    onSelect = { bg ->
                        tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                        onUpdateParams(params.copy(background = bg))
                    },
                )
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun <T> OptionGroupSection(
    title: String,
    options: List<T>,
    selected: T,
    labelFor: (T) -> String,
    onSelect: (T) -> Unit,
) {
    val tokens = MochyTheme.tokens
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        MochyText(
            text = title,
            style = MochyTheme.typography.captionMedium,
            color = tokens.ink2,
        )
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            options.forEach { option ->
                val isSelected = option == selected
                val shape = RoundedCornerShape(MochyRadius.Md)
                val bg = if (isSelected) tokens.selectedSurface else tokens.fill1
                val fg = if (isSelected) tokens.accentInk else tokens.ink2

                Row(
                    modifier = Modifier
                        .defaultMinSize(minHeight = 34.dp)
                        .clip(shape)
                        .background(bg, shape)
                        .mochyClickable(
                            role = Role.RadioButton,
                            feedback = MochyPressFeedback.RaisedNeutralFill,
                            shape = shape,
                            onClick = { onSelect(option) },
                        )
                        .padding(horizontal = 12.dp, vertical = 6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    MochyText(
                        text = labelFor(option),
                        style = MochyTheme.typography.captionMedium,
                        color = fg,
                    )
                }
            }
        }
    }
}

internal fun formatImageParamsSummary(params: ImageGenParams): String {
    val active = listOfNotNull(
        params.aspectRatio,
        params.resolution,
        params.count?.let { "${it}张" },
        params.quality,
        params.background,
    )
    return when {
        active.isEmpty() -> "画图参数"
        active.size == 1 -> active.first()
        else -> "画图 · ${active.size} 项"
    }
}
