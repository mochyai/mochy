package com.mochy.android.features.chat.map

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.absolutePadding
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.TabletopPaneTarget
import com.mochy.android.designsystem.components.rememberTabletopPanePlacement
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyBackdropHost
import com.mochy.android.designsystem.materials.MochyBackdropScope
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.MochyWindowCanvas
import com.mochy.android.designsystem.materials.popoverGlass
import com.mochy.android.designsystem.tokens.EscapePriority
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.LocalMochyEscapeRegistrar
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.ConversationTreeNode
import com.mochy.android.shared.navigation.MochyPredictiveBackHandler
import com.mochy.android.shared.navigation.PredictiveBackVisualState
import com.mochy.android.shared.navigation.mochyPredictiveBackTransform
import com.mochy.android.stores.ConversationMapCameraSnapshot
import com.mochy.android.stores.ConversationMapUiState
import kotlinx.coroutines.flow.distinctUntilChanged

/**
 * Layer-3 full-screen 2D conversation tree map overlay (`MAP-06`..`MAP-08`, `ANDROID-NATIVE-R1-04`).
 *
 * Hosts [ConversationMapCanvas] over Layer-0 [MochyWindowCanvas], floating glass zoom/recenter/close
 * controls, interactive minimap, `EntryView` focused-node detail sheet ("切换到此分支" / "从此分叉"),
 * and `MochyPredictiveBackHandler` implementing the `detail -> overview -> close` back chain.
 */
@Composable
fun ConversationMapOverlay(
    visible: Boolean,
    mapState: ConversationMapUiState,
    onSelectNode: (String?) -> Unit,
    onSwitchToBranch: (branchId: String, nodeId: String) -> Unit,
    onForkFromNode: (ConversationTreeNode) -> Unit,
    onClose: () -> Unit,
    modifier: Modifier = Modifier,
    initialCamera: ConversationMapCameraSnapshot? = null,
    onCameraChange: ((cameraX: Float, cameraY: Float, zoom: Float) -> Unit)? = null,
    onCloseAnimationFinished: (() -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val adaptiveMetrics = LocalMochyAdaptiveMetrics.current
    val escapeRegistrar = LocalMochyEscapeRegistrar.current
    val density = LocalDensity.current
    var originWindowXdp by remember { mutableFloatStateOf(0f) }
    var originWindowYdp by remember { mutableFloatStateOf(0f) }

    var mapBackVisual by remember { mutableStateOf(PredictiveBackVisualState()) }
    var detailBackVisual by remember { mutableStateOf(PredictiveBackVisualState()) }
    val cameraState = remember(mapState.treeId) {
        val seed = initialCamera?.takeIf { it.treeId == null || it.treeId == mapState.treeId }
        if (seed != null) {
            ConversationMapCameraState(initialX = seed.cameraX, initialY = seed.cameraY, initialZoom = seed.zoom)
        } else {
            ConversationMapCameraState()
        }
    }

    val focusedNode = remember(mapState.nodes, mapState.focusedNodeId) {
        mapState.focusedNodeId?.let { id -> mapState.nodes.firstOrNull { it.id == id } }
    }
    val hasFocusedNode = focusedNode != null
    val currentVisible by rememberUpdatedState(visible)
    val currentOnSelectNode by rememberUpdatedState(onSelectNode)
    val currentOnClose by rememberUpdatedState(onClose)
    val currentOnCameraChange by rememberUpdatedState(onCameraChange)
    val currentOnCloseAnimationFinished by rememberUpdatedState(onCloseAnimationFinished)

    // Self-register Escape at true visual Z-order: focused node detail (420) above map overview (400).
    DisposableEffect(visible, hasFocusedNode, escapeRegistrar) {
        if (!visible || !hasFocusedNode || escapeRegistrar == null) {
            onDispose {}
        } else {
            val unregister = escapeRegistrar.register(EscapePriority.MAP_DETAIL) {
                currentOnSelectNode(null)
                true
            }
            onDispose { unregister() }
        }
    }
    DisposableEffect(visible, escapeRegistrar) {
        if (!visible || escapeRegistrar == null) {
            onDispose {}
        } else {
            val unregister = escapeRegistrar.register(EscapePriority.MAP_OVERVIEW) {
                currentOnClose()
                true
            }
            onDispose { unregister() }
        }
    }

    // Scope predictive back: closing the map shrinks the canvas; dismissing a node detail sheet
    // transforms ONLY the sheet so the 2D canvas stays anchored.
    MochyPredictiveBackHandler(
        enabled = visible && focusedNode == null,
        onBackCompleted = onClose,
        onProgressChanged = { mapBackVisual = it },
    )
    MochyPredictiveBackHandler(
        enabled = visible && focusedNode != null,
        onBackCompleted = { onSelectNode(null) },
        onProgressChanged = { detailBackVisual = it },
    )

    AnimatedVisibility(
        visible = visible,
        modifier = modifier.fillMaxSize(),
        enter = fadeIn(MochyMotion.fadeSpec(reducedMotion)),
        exit = fadeOut(MochyMotion.fadeSpec(reducedMotion)),
    ) {
        BoxWithConstraints(
            modifier = Modifier
                .fillMaxSize()
                .onGloballyPositioned { coords ->
                    val pos = coords.positionInWindow()
                    with(density) {
                        val xDp = pos.x.toDp().value
                        val yDp = pos.y.toDp().value
                        if (xDp != originWindowXdp) originWindowXdp = xDp
                        if (yDp != originWindowYdp) originWindowYdp = yDp
                    }
                }
                .mochyPredictiveBackTransform(mapBackVisual, reducedMotion),
        ) {
            val viewportWidthDp = maxWidth.value
            val viewportHeightDp = maxHeight.value
            val isWide = adaptiveMetrics.isRegularShell
            val isCompactChrome = adaptiveMetrics.isShortLandscapeCompact || adaptiveMetrics.isUltraNarrowCompact
            val showMinimap = !isCompactChrome && viewportHeightDp >= 480f && viewportWidthDp >= 360f
            val chromeEdgePad = if (isCompactChrome) 10.dp else 16.dp
            val topEdgePad = if (isCompactChrome) 4.dp else 8.dp
            val topSidePad = if (isCompactChrome) 8.dp else 12.dp
            val containerLeftInRootDp = originWindowXdp - adaptiveMetrics.windowOriginXDp
            val (detailLeftPadDp, detailRightPadDp) = adaptiveMetrics.resolveVerticalHingeAvoidancePadding(
                containerLeftInWindowDp = containerLeftInRootDp,
                containerRightInWindowDp = containerLeftInRootDp + viewportWidthDp,
                includeSeparating = true,
                basePadDp = 12f,
            )
            val tabletopPlacement = rememberTabletopPanePlacement(
                metrics = adaptiveMetrics,
                containerHeightDp = viewportHeightDp,
                originWindowYdp = originWindowYdp,
                minLowerPaneDp = 160f,
                panePaddingReserveDp = 24f,
            )
            val detailTabletop = resolveMapDetailTabletopLayout(
                placement = tabletopPlacement,
                topChromeClearanceDp = topEdgePad.value + 52f,
            )
            val detailMaxHeightDp = detailTabletop.maxHeightDp
            val layout = mapState.layout

            val activeNodeId = remember(mapState.nodes, mapState.activeBranchId) {
                mapState.activeBranchId?.let { bid ->
                    mapState.nodes.lastOrNull { it.branchId == bid }?.id
                } ?: mapState.nodes.lastOrNull()?.id.orEmpty()
            }

            val hasSeededCamera = remember(mapState.treeId) {
                initialCamera != null && (initialCamera.treeId == null || initialCamera.treeId == mapState.treeId)
            }
            var hasCentered by remember(mapState.treeId, viewportWidthDp, viewportHeightDp) {
                mutableStateOf(hasSeededCamera)
            }
            val hasLayoutNodes = layout != null && layout.nodes.isNotEmpty()

            LaunchedEffect(mapState.treeId, viewportWidthDp, viewportHeightDp, hasLayoutNodes) {
                if (!hasCentered && layout != null && layout.nodes.isNotEmpty()) {
                    cameraState.recenter(layout, activeNodeId, viewportWidthDp, viewportHeightDp)
                    hasCentered = true
                }
            }
            LaunchedEffect(cameraState, mapState.treeId) {
                snapshotFlow { Triple(cameraState.cameraX, cameraState.cameraY, cameraState.zoom) }
                    .distinctUntilChanged()
                    .collect { (x, y, z) ->
                        if (currentVisible && hasLayoutNodes) currentOnCameraChange?.invoke(x, y, z)
                    }
            }
            DisposableEffect(Unit) {
                onDispose {
                    if (currentVisible) {
                        currentOnCameraChange?.invoke(cameraState.cameraX, cameraState.cameraY, cameraState.zoom)
                    } else {
                        currentOnCloseAnimationFinished?.invoke()
                    }
                }
            }

            MochyBackdropScope(modifier = Modifier.fillMaxSize()) {
                MochyBackdropHost(modifier = Modifier.fillMaxSize()) {
                    MochyWindowCanvas(modifier = Modifier.fillMaxSize())

                    if (layout != null && layout.nodes.isNotEmpty()) {
                        ConversationMapCanvas(
                            layout = layout,
                            cameraState = cameraState,
                            selectedNodeId = mapState.focusedNodeId,
                            activeBranchId = mapState.activeBranchId,
                            onNodeTap = { tapped ->
                                if (tapped.id == mapState.focusedNodeId) {
                                    val branch = tapped.branchId ?: mapState.activeBranchId.orEmpty()
                                    if (branch.isNotBlank()) {
                                        onSwitchToBranch(branch, tapped.id)
                                    }
                                } else {
                                    onSelectNode(tapped.id)
                                }
                            },
                            onBackgroundTap = {
                                if (mapState.focusedNodeId != null) onSelectNode(null)
                            },
                            modifier = Modifier.fillMaxSize(),
                        )
                    } else {
                        Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                            MochyText(
                                text = mapState.errorMessage ?: if (mapState.isLoading) "正在加载会话地图…" else "暂无会话节点",
                                style = typography.body,
                                color = if (mapState.errorMessage != null) tokens.dangerInk else tokens.ink2,
                            )
                        }
                    }
                }

                Row(
                modifier = Modifier
                    .align(Alignment.TopCenter)
                    .fillMaxWidth()
                    .windowInsetsPadding(WindowInsets.statusBars)
                    .padding(top = topEdgePad, start = topSidePad, end = topSidePad),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MapBreadcrumbPill(
                    nodeCount = mapState.nodes.size,
                    focusedNode = focusedNode,
                    onClearFocus = { onSelectNode(null) },
                )
                MochyIconButton(
                    onClick = onClose,
                    contentDescription = "关闭会话地图",
                    size = if (isCompactChrome) MochyIconButtonSize.Md else MochyIconButtonSize.Lg,
                    isIsland = true,
                ) {
                    MochyHugeicon(name = MochyIconName.X, tint = tokens.ink2, size = 18.dp)
                }
            }

            if (focusedNode == null) {
                MapZoomControlsBar(
                    isCompactChrome = isCompactChrome,
                    onZoomOut = { cameraState.zoomByFactor(0.85f, viewportWidthDp, viewportHeightDp) },
                    onRecenter = {
                        if (layout != null) {
                            cameraState.recenter(layout, activeNodeId, viewportWidthDp, viewportHeightDp)
                        }
                    },
                    onZoomIn = { cameraState.zoomByFactor(1.18f, viewportWidthDp, viewportHeightDp) },
                    modifier = Modifier
                        .align(Alignment.BottomStart)
                        .windowInsetsPadding(WindowInsets.navigationBars)
                        .padding(start = chromeEdgePad, bottom = chromeEdgePad),
                )
            }

            if (showMinimap && layout != null && layout.nodes.isNotEmpty() && focusedNode == null) {
                ConversationMinimapCard(
                    layout = layout,
                    cameraState = cameraState,
                    viewportWidthDp = viewportWidthDp,
                    viewportHeightDp = viewportHeightDp,
                    isWide = isWide,
                    modifier = Modifier
                        .align(Alignment.BottomEnd)
                        .windowInsetsPadding(WindowInsets.navigationBars)
                        .padding(end = chromeEdgePad, bottom = chromeEdgePad),
                )
            }

            AnimatedVisibility(
                visible = focusedNode != null,
                modifier = Modifier
                    .align(Alignment.BottomCenter)
                    .padding(top = detailTabletop.topPadDp.dp, bottom = detailTabletop.bottomPadDp.dp)
                    .let { mod ->
                        if (detailTabletop.target == TabletopPaneTarget.UPPER) {
                            mod.windowInsetsPadding(WindowInsets.statusBars)
                        } else {
                            mod.windowInsetsPadding(WindowInsets.navigationBars)
                        }
                    }
                    .absolutePadding(left = detailLeftPadDp.dp, right = detailRightPadDp.dp)
                    .padding(vertical = 12.dp)
                    .let { mod ->
                        if (detailMaxHeightDp != null) {
                            mod.heightIn(max = detailMaxHeightDp.dp)
                        } else {
                            mod
                        }
                    }
                    .mochyPredictiveBackTransform(detailBackVisual, reducedMotion),
                enter = fadeIn(MochyMotion.fadeSpec(reducedMotion)) +
                    slideInVertically(MochyMotion.layoutSpec(reducedMotion)) { it / 2 },
                exit = fadeOut(MochyMotion.fadeSpec(reducedMotion)) +
                    slideOutVertically(MochyMotion.layoutSpec(reducedMotion)) { it / 2 },
            ) {
                val node = focusedNode ?: return@AnimatedVisibility
                val siblingIndex = layout?.siblingSwitchers?.get(node.id)
                val sheetContent: @Composable () -> Unit = {
                    FocusedNodeDetailSheet(
                        node = node,
                        siblingIndex = siblingIndex,
                        onSelectSibling = { onSelectNode(it) },
                        onSwitchBranch = {
                            val targetBranch = node.branchId ?: mapState.activeBranchId.orEmpty()
                            if (targetBranch.isNotBlank()) onSwitchToBranch(targetBranch, node.id)
                        },
                        onForkNode = { onForkFromNode(node) },
                        onDismissDetail = { onSelectNode(null) },
                    )
                }
                if (detailMaxHeightDp != null) {
                    Box(modifier = Modifier.verticalScroll(rememberScrollState())) {
                        sheetContent()
                    }
                } else {
                    sheetContent()
                }
            }
            }
        }
    }
}
