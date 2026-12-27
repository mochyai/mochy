package com.mochy.android.shared.navigation

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.ProvidableCompositionLocal
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.mochyElevation
import com.mochy.android.designsystem.materials.plateGlass
import com.mochy.android.designsystem.materials.popoverGlass
import com.mochy.android.designsystem.tokens.LocalMochyEscapeRegistrar
import com.mochy.android.designsystem.tokens.LocalMochyIsCoveredByOverlayMaster
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.layout.AdaptiveLayoutMetrics
import com.mochy.android.domain.layout.HorizontalSpanDp

/** Horizontal inset margin total (`4.dp` start + `8.dp` end) added to the docked inspector slot. */
internal val DOCKED_INSPECTOR_HORIZONTAL_INSET_DP = 12.dp

/**
 * Slot descriptor for a docked side-by-side trailing inspector rendered inside
 * [MochyRegularSplitLayout]'s single hinge-cleared `plateGlass` detail container across
 * Messages, Cloud Space, and Environments.
 */
@Immutable
data class MochyTrailingInspectorSlot(
    val widthDp: Float,
    val content: @Composable () -> Unit,
)

/**
 * Provides the active tab's docked trailing inspector into [MochyRegularSplitLayout] so all
 * regular destinations render detail + inspector inside one shared hinge-cleared `plateGlass`.
 */
val LocalMochyRegularTrailingInspector: ProvidableCompositionLocal<MochyTrailingInspectorSlot?> =
    compositionLocalOf { null }

/**
 * Unified Regular-tier master-detail split container shared across all four destinations
 * (Messages, Cloud Space, Environments, and Settings):
 * - Renders `detailContent` at a single stable call-site across the `700dp` overlay-vs-docked
 *   master boundary and across trailing inspector open/close so child state is never destroyed.
 * - Renders any docked trailing inspector inside the SAME single `occlusionAvoidance`-padded
 *   `plateGlass` detail container as an elevated second-layer concentric inset card (`12.dp`
 *   radius = `20 - 8`, `tokens.inspectorSheet`, `MochyElevation.Elev0`, zero straight divider).
 * - Hosts [RegularMasterGlassNavBar] at the top of the master column when [LocalMochyRegularNavState]
 *   is provided (both when docked and inside the `<700dp` high-occlusion [popoverGlass] overlay).
 */
@Composable
fun MochyRegularSplitLayout(
    metrics: AdaptiveLayoutMetrics,
    isMasterVisible: Boolean,
    onDismissOverlayMaster: () -> Unit,
    masterPane: @Composable (Modifier) -> Unit,
    modifier: Modifier = Modifier,
    useOverlayMaster: Boolean = metrics.prefersOverlayMasterWhenExpanded,
    detailContent: @Composable BoxScope.() -> Unit,
) {
    val tokens = MochyTheme.tokens
    val density = LocalDensity.current
    val isRtl = LocalLayoutDirection.current == LayoutDirection.Rtl
    val plateShape = RoundedCornerShape(MochyRadius.Xxl)
    val isMasterDocked = isMasterVisible && !useOverlayMaster
    val isCoveredByOverlayMaster = useOverlayMaster && isMasterVisible
    val parentEscapeRegistrar = LocalMochyEscapeRegistrar.current
    val detailEscapeRegistrar = if (isCoveredByOverlayMaster) null else parentEscapeRegistrar
    val ambientInspector = LocalMochyRegularTrailingInspector.current
    val regularNavState = LocalMochyRegularNavState.current
    val effectiveInspectorWidthDp = ambientInspector?.widthDp ?: 0f
    val effectiveInspectorContent = ambientInspector?.takeIf { it.widthDp > 0f }?.content

    val fallbackDetailSpan = remember(metrics, isMasterDocked) {
        metrics.detailPanePhysicalBoundsDp(masterDocked = isMasterDocked)
    }
    var measuredDetailSpan by remember(metrics.widthDp, metrics.windowOriginXDp, isMasterDocked, isRtl) {
        mutableStateOf<HorizontalSpanDp?>(null)
    }

    val activeDetailSpan = measuredDetailSpan ?: fallbackDetailSpan
    val occlusionAvoidance = remember(metrics, activeDetailSpan, isRtl) {
        metrics.resolveVerticalHingeAvoidanceInsets(
            containerLeftInWindowDp = activeDetailSpan.leftDp,
            containerRightInWindowDp = activeDetailSpan.rightDp,
            isRtl = isRtl,
            includeSeparating = true,
        ).takeIf { it.startDp > 0f || it.endDp > 0f }
    }
    val overlayPlacement = remember(metrics, activeDetailSpan, isRtl) {
        metrics.overlayMasterPlacementDp(containerSpan = activeDetailSpan, isRtl = isRtl)
    }

    Box(modifier = modifier.fillMaxSize()) {
        Row(modifier = Modifier.fillMaxSize()) {
            if (isMasterDocked) {
                Column(modifier = Modifier.width(metrics.masterColumnWidthDp.dp).fillMaxHeight()) {
                    if (regularNavState != null) {
                        RegularMasterGlassNavBar(navState = regularNavState)
                    }
                    masterPane(Modifier.weight(1f).fillMaxWidth())
                }
                Spacer(modifier = Modifier.width((metrics.shellSeamDp + metrics.hingeExtraSeamDp).dp))
            }

            Box(
                modifier = Modifier
                    .weight(1f)
                    .fillMaxHeight()
                    .onGloballyPositioned { coords ->
                        val leftDp = with(density) { coords.positionInWindow().x.toDp().value } - metrics.windowOriginXDp
                        val widthDp = with(density) { coords.size.width.toDp().value }
                        val next = HorizontalSpanDp(leftDp = leftDp, rightDp = leftDp + widthDp)
                        if (measuredDetailSpan != next) {
                            measuredDetailSpan = next
                        }
                    },
            ) {
                val plateModifier = if (occlusionAvoidance != null) {
                    Modifier
                        .fillMaxSize()
                        .padding(start = occlusionAvoidance.startDp.dp, end = occlusionAvoidance.endDp.dp)
                } else {
                    Modifier.fillMaxSize()
                }
                Row(modifier = plateModifier.plateGlass(shape = plateShape)) {
                    Box(modifier = Modifier.weight(1f).fillMaxHeight()) {
                        CompositionLocalProvider(
                            LocalMochyIsCoveredByOverlayMaster provides isCoveredByOverlayMaster,
                            LocalMochyEscapeRegistrar provides detailEscapeRegistrar,
                        ) {
                            detailContent()
                        }
                    }
                    if (effectiveInspectorContent != null && effectiveInspectorWidthDp > 0f) {
                        val inspectorShape = RoundedCornerShape(MochyRadius.Lg)
                        val inspectorFill = if (MochyTheme.reducedTransparency) {
                            tokens.raisedSolid
                        } else {
                            tokens.inspectorSheet
                        }
                        Box(
                            modifier = Modifier
                                .width(effectiveInspectorWidthDp.dp + DOCKED_INSPECTOR_HORIZONTAL_INSET_DP)
                                .fillMaxHeight()
                                .padding(start = 4.dp, top = 8.dp, end = 8.dp, bottom = 8.dp)
                                .mochyElevation(MochyElevation.Elev0, inspectorShape)
                                .clip(inspectorShape)
                                .background(inspectorFill, inspectorShape),
                        ) {
                            CompositionLocalProvider(
                                LocalMochyIsCoveredByOverlayMaster provides isCoveredByOverlayMaster,
                                LocalMochyEscapeRegistrar provides detailEscapeRegistrar,
                            ) {
                                effectiveInspectorContent()
                            }
                        }
                    }
                }
            }
        }

        if (useOverlayMaster && isMasterVisible) {
            val scrimInteraction = remember { MutableInteractionSource() }
            val drawerTouchGuard = remember { MutableInteractionSource() }
            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .background(tokens.dialogBackdrop)
                    .clickable(
                        interactionSource = scrimInteraction,
                        indication = null,
                        onClick = onDismissOverlayMaster,
                    ),
            )
            Column(
                modifier = Modifier
                    .padding(start = overlayPlacement.startOffsetDp.dp)
                    .width(overlayPlacement.widthDp.dp)
                    .fillMaxHeight()
                    .popoverGlass(
                        shape = plateShape,
                        highOcclusionModal = true,
                        elevation = MochyElevation.Elev2,
                    )
                    .clickable(
                        interactionSource = drawerTouchGuard,
                        indication = null,
                        onClick = {},
                    ),
            ) {
                if (regularNavState != null) {
                    RegularMasterGlassNavBar(navState = regularNavState)
                }
                masterPane(Modifier.weight(1f).fillMaxWidth())
            }
        }
    }
}
