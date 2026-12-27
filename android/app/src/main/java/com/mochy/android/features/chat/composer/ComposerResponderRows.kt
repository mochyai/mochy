package com.mochy.android.features.chat.composer

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.BrandMark
import com.mochy.android.designsystem.brands.ModelAvatar
import com.mochy.android.designsystem.brands.ModelIconResolver
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.ModelCatalogEntry

@Composable
internal fun ResponderSectionCaption(title: String) {
    MochyText(
        text = title,
        style = MochyTheme.typography.metaMedium,
        color = MochyTheme.tokens.ink3,
        modifier = Modifier.padding(start = 8.dp, top = 8.dp, bottom = 4.dp),
    )
}

@Composable
internal fun AgentResponderRow(
    preset: AgentPreset,
    selected: Boolean,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Md)
    val rowBg = if (selected) tokens.selectedSurface else tokens.surfaceTool

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 48.dp)
            .clip(shape)
            .background(rowBg, shape)
            .mochyClickable(
                role = Role.RadioButton,
                feedback = MochyPressFeedback.NeutralFill,
                shape = shape,
                onClick = onClick,
            )
            .padding(horizontal = 10.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        ModelAvatar(
            modelId = preset.spec.modelId,
            displayName = preset.spec.name,
            isDark = tokens.isDark,
            size = 28.dp,
            isAgent = true,
            reducedMotion = MochyTheme.reducedMotion,
            accentColor = tokens.accent,
            accentFillColor = tokens.accentFill1,
            plateColor = tokens.plateSolid,
            lampRunColor = tokens.lampRun,
        )

        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            MochyText(
                text = preset.spec.name,
                style = MochyTheme.typography.bodyMedium,
                color = if (selected) tokens.accentInk else tokens.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            MochyText(
                text = preset.spec.description.ifBlank { preset.spec.modelId },
                style = MochyTheme.typography.caption,
                color = tokens.ink3,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }

        if (selected) {
            MochyHugeicon(name = MochyIconName.Check, tint = tokens.accentInk, size = 15.dp)
        }
    }
}

@Composable
internal fun ModelResponderRow(
    model: ModelCatalogEntry,
    selected: Boolean,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Md)
    val rowBg = if (selected) tokens.selectedSurface else tokens.surfaceTool
    val vendor = remember(model.id, model.name) {
        ModelIconResolver.resolveModel(model.id) ?: ModelIconResolver.resolveModel(model.name)
    }

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 52.dp)
            .clip(shape)
            .background(rowBg, shape)
            .mochyClickable(
                role = Role.RadioButton,
                feedback = MochyPressFeedback.NeutralFill,
                shape = shape,
                onClick = onClick,
            )
            .padding(horizontal = 10.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (vendor != null) {
            BrandMark(vendor = vendor, isDark = tokens.isDark, size = 28.dp, isTile = false)
        } else {
            ModelAvatar(
                modelId = model.id,
                displayName = model.name,
                isDark = tokens.isDark,
                size = 28.dp,
                reducedMotion = MochyTheme.reducedMotion,
                accentColor = tokens.accent,
                accentFillColor = tokens.accentFill1,
                plateColor = tokens.plateSolid,
                lampRunColor = tokens.lampRun,
            )
        }

        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Row(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyText(
                    text = model.name,
                    style = MochyTheme.typography.bodyMedium,
                    color = if (selected) tokens.accentInk else tokens.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                MochyText(
                    text = model.formattedContextWindowLabel,
                    style = MochyTheme.typography.metaMono,
                    color = tokens.ink3,
                    tabularNums = true,
                )
            }

            Row(
                horizontalArrangement = Arrangement.spacedBy(4.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (model.maxImages > 0) MochyBadge(text = "视觉", variant = MochyBadgeVariant.Neutral)
                if (model.supportsThinking) MochyBadge(text = "思考", variant = MochyBadgeVariant.Run)
                if (model.outputsImage) MochyBadge(text = "生图", variant = MochyBadgeVariant.Brand)
                val problem = model.sendProblem?.takeIf { it.isNotBlank() }
                if (problem != null) {
                    MochyBadge(
                        text = problem,
                        variant = MochyBadgeVariant.Warn,
                        leadingIcon = {
                            MochyHugeicon(name = MochyIconName.AlertCircle, tint = tokens.warnInk, size = 11.dp)
                        },
                    )
                }
            }
        }

        if (selected) {
            MochyHugeicon(name = MochyIconName.Check, tint = tokens.accentInk, size = 15.dp)
        }
    }
}
