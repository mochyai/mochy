package com.mochy.android.features.cloudspace

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyChip
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.CloudSpaceSessionReference
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

/**
 * Collapsible cross-conversation references strip listing every branch referencing the
 * currently inspected Cloud Space file or folder, allowing direct jump back to each conversation.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun CloudSpaceReferencesBar(
    sessionReferences: List<CloudSpaceSessionReference>,
    onOpenBranch: (String) -> Unit,
    modifier: Modifier = Modifier,
    inspectedEntryName: String? = null,
    isLoading: Boolean = false,
    initiallyExpanded: Boolean = true,
) {
    if (!isLoading && sessionReferences.isEmpty()) return

    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current
    var expanded by remember(inspectedEntryName) { mutableStateOf(initiallyExpanded) }
    val chevronRotation by animateFloatAsState(
        targetValue = if (expanded) 0f else -90f,
        animationSpec = MochyMotion.layoutSpec(reducedMotion),
        label = "references_chevron_rotation",
    )

    val containerShape = RoundedCornerShape(MochyRadius.Lg)
    val headerShape = RoundedCornerShape(MochyRadius.Md)

    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(containerShape)
            .background(tokens.fill1, containerShape)
            .padding(horizontal = 10.dp, vertical = 6.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .defaultMinSize(minHeight = 36.dp)
                .mochyClickable(
                    role = Role.Button,
                    feedback = MochyPressFeedback.NeutralFill,
                    shape = headerShape,
                    onClick = {
                        tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                        expanded = !expanded
                    },
                )
                .padding(horizontal = 4.dp, vertical = 4.dp),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyHugeicon(
                name = MochyIconName.MessageSquare,
                tint = tokens.ink3,
                size = 14.dp,
            )
            MochyText(
                text = if (isLoading && sessionReferences.isEmpty()) {
                    "正在查询会话引用…"
                } else {
                    "被 ${sessionReferences.size} 处会话引用"
                },
                style = typography.metaMedium,
                color = tokens.ink2,
                modifier = Modifier.weight(1f),
                tabularNums = true,
            )
            if (!inspectedEntryName.isNullOrBlank()) {
                MochyChip(text = inspectedEntryName)
            }
            MochyHugeicon(
                name = MochyIconName.ChevronDown,
                tint = tokens.ink3,
                size = 14.dp,
                modifier = Modifier.graphicsLayer { rotationZ = chevronRotation },
            )
        }

        AnimatedVisibility(
            visible = expanded && sessionReferences.isNotEmpty(),
            enter = fadeIn(MochyMotion.fadeSpec(reducedMotion)) +
                expandVertically(MochyMotion.layoutSpec(reducedMotion)),
            exit = fadeOut(MochyMotion.fadeSpec(reducedMotion)) +
                shrinkVertically(MochyMotion.layoutSpec(reducedMotion)),
        ) {
            FlowRow(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 4.dp, vertical = 2.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                sessionReferences.forEach { reference ->
                    SessionReferenceChip(
                        reference = reference,
                        onClick = {
                            tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                            onOpenBranch(reference.branchId)
                        },
                    )
                }
            }
        }
    }
}

@Composable
private fun SessionReferenceChip(
    reference: CloudSpaceSessionReference,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val chipShape = RoundedCornerShape(MochyRadius.Sm)

    Row(
        modifier = Modifier
            .widthIn(max = 208.dp)
            .clip(chipShape)
            .background(tokens.raisedSolid, chipShape)
            .mochyClickable(
                role = Role.Button,
                feedback = MochyPressFeedback.NeutralFill,
                shape = chipShape,
                onClick = onClick,
            )
            .padding(horizontal = 8.dp, vertical = 5.dp),
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyText(
            text = reference.displayTitle,
            style = typography.caption,
            color = tokens.ink,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f, fill = false),
        )
        MochyHugeicon(
            name = MochyIconName.ArrowUpRight,
            tint = tokens.accentInk,
            size = 12.dp,
        )
    }
}
