package com.mochy.android.designsystem.materials

import android.os.Handler
import android.os.Looper
import android.util.Log
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Stable
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Outline
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.drawscope.ContentDrawScope
import androidx.compose.ui.graphics.drawscope.clipPath
import androidx.compose.ui.graphics.drawscope.scale
import androidx.compose.ui.graphics.drawscope.translate
import androidx.compose.ui.graphics.layer.GraphicsLayer
import androidx.compose.ui.graphics.layer.drawLayer
import androidx.compose.ui.graphics.rememberGraphicsLayer
import androidx.compose.ui.layout.LayoutCoordinates
import androidx.compose.ui.layout.findRootCoordinates
import androidx.compose.ui.layout.positionInRoot
import androidx.compose.ui.node.DrawModifierNode
import androidx.compose.ui.node.GlobalPositionAwareModifierNode
import androidx.compose.ui.node.ModifierNodeElement
import androidx.compose.ui.node.invalidateDraw
import androidx.compose.ui.platform.InspectorInfo
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.LayoutDirection
import com.mochy.android.designsystem.tokens.MochyTheme
import kotlin.math.abs
import kotlin.math.ceil
import kotlin.math.roundToInt

private const val BACKDROP_TAG = "MochyBackdrop"
private const val MIN_VALID_SCALE = 0.001f

/** Connects a [MochyBackdropHost] recording Layer 0+1 to sibling glass chrome outside the host. */
@Stable
class MochyBackdropState(val layer: GraphicsLayer) {
    @Volatile var hostOriginInRoot: Offset = Offset.Unspecified
        internal set
    @Volatile var hostCoordinates: LayoutCoordinates? = null
        internal set
    @Volatile var isRecorded: Boolean = false
        internal set

    private val invalidators = ArrayList<() -> Unit>()
    private val mainHandler = Handler(Looper.getMainLooper())
    private var notifyPosted = false
    private val notifyRunnable = Runnable {
        notifyPosted = false
        if (invalidators.isEmpty()) return@Runnable
        for (callback in invalidators.toTypedArray()) callback()
    }

    internal fun registerInvalidator(callback: () -> Unit) {
        if (!invalidators.contains(callback)) invalidators.add(callback)
    }

    internal fun unregisterInvalidator(callback: () -> Unit) {
        invalidators.remove(callback)
        if (invalidators.isEmpty()) cancelPendingNotify()
    }

    internal fun scheduleNotifyRedrawn() {
        if (notifyPosted || invalidators.isEmpty()) return
        notifyPosted = true
        mainHandler.post(notifyRunnable)
    }

    internal fun cancelPendingNotify() {
        if (notifyPosted) {
            mainHandler.removeCallbacks(notifyRunnable)
            notifyPosted = false
        }
    }

    internal fun resetHostState() {
        hostCoordinates = null
        hostOriginInRoot = Offset.Unspecified
        isRecorded = false
        cancelPendingNotify()
    }
}

val LocalMochyBackdropLayer = compositionLocalOf<MochyBackdropState?> { null }
internal val LocalInsideBackdropHost = compositionLocalOf { false }

@Composable
fun MochyBackdropScope(modifier: Modifier = Modifier, content: @Composable BoxScope.() -> Unit) {
    val sharedLayer = rememberGraphicsLayer()
    val state = remember(sharedLayer) { MochyBackdropState(sharedLayer) }
    CompositionLocalProvider(LocalMochyBackdropLayer provides state, LocalInsideBackdropHost provides false) {
        Box(modifier = modifier, content = content)
    }
}

@Composable
fun MochyBackdropHost(modifier: Modifier = Modifier, content: @Composable BoxScope.() -> Unit) {
    val backdropState = LocalMochyBackdropLayer.current ?: return Box(modifier = modifier, content = content)
    val enabled = !MochyTheme.reducedTransparency
    CompositionLocalProvider(LocalInsideBackdropHost provides true) {
        Box(modifier = modifier.then(BackdropHostElement(backdropState, enabled)), content = content)
    }
}

private data class BackdropHostElement(
    val state: MochyBackdropState,
    val enabled: Boolean,
) : ModifierNodeElement<BackdropHostNode>() {
    override fun create(): BackdropHostNode = BackdropHostNode(state, enabled)
    override fun update(node: BackdropHostNode) = node.updateState(state, enabled)
    override fun InspectorInfo.inspectableProperties() {
        name = "mochyBackdropHost"
        properties["enabled"] = enabled
    }
}

private class BackdropHostNode(
    private var state: MochyBackdropState,
    private var enabled: Boolean,
) : Modifier.Node(), DrawModifierNode, GlobalPositionAwareModifierNode {
    private var ownCoordinates: LayoutCoordinates? = null

    override fun onDetach() {
        if (state.hostCoordinates === ownCoordinates) state.resetHostState()
        ownCoordinates = null
    }

    fun updateState(nextState: MochyBackdropState, nextEnabled: Boolean) {
        val stateChanged = nextState !== state
        val enabledChanged = nextEnabled != enabled
        if (!stateChanged && !enabledChanged) return
        if (stateChanged && state.hostCoordinates === ownCoordinates) state.resetHostState()
        state = nextState
        enabled = nextEnabled
        if (!enabled) {
            state.isRecorded = false
            state.cancelPendingNotify()
        }
        if (isAttached) invalidateDraw()
    }

    override fun onGloballyPositioned(coordinates: LayoutCoordinates) {
        ownCoordinates = coordinates
        state.hostCoordinates = coordinates
        val origin = coordinates.positionInRoot()
        if (origin != state.hostOriginInRoot) {
            state.hostOriginInRoot = origin
            if (enabled) state.scheduleNotifyRedrawn()
        }
    }

    override fun ContentDrawScope.draw() {
        if (!enabled || state.layer.isReleased) {
            if (!enabled) {
                state.isRecorded = false
                state.cancelPendingNotify()
            }
            drawContent()
            return
        }
        state.layer.record { this@draw.drawContent() }
        state.isRecorded = true
        drawLayer(state.layer)
        state.scheduleNotifyRedrawn()
    }
}

/**
 * Samples the sibling [MochyBackdropHost] layer with inverse ancestor-scale compensation, pads the
 * blur kernel region before `CLAMP` blur, clips to a cached [Path], and caches the render effect.
 */
@Composable
internal fun Modifier.mochySampledBackdrop(shape: Shape, tier: MochyGlassBlurTier): Modifier {
    val backdrop = LocalMochyBackdropLayer.current
    if (MochyTheme.reducedTransparency || LocalInsideBackdropHost.current || backdrop == null) return this
    val isDark = MochyTheme.tokens.isDark
    val radiusPx = with(LocalDensity.current) { tier.blurRadius.toPx() }
    if (!radiusPx.isFinite() || radiusPx <= 0f) return this

    val saturation = if (isDark) tier.darkSaturation else tier.lightSaturation
    val sampleLayer = rememberGraphicsLayer()
    val composeEffect = remember(radiusPx, saturation) {
        buildMochyBlurRenderEffect(radiusPx, saturation)
    }
    return this.then(SampledBackdropElement(backdrop, sampleLayer, shape, composeEffect, radiusPx))
}

private data class SampledBackdropElement(
    val backdrop: MochyBackdropState,
    val sampleLayer: GraphicsLayer,
    val shape: Shape,
    val composeEffect: androidx.compose.ui.graphics.RenderEffect,
    val radiusPx: Float,
) : ModifierNodeElement<SampledBackdropNode>() {
    override fun create(): SampledBackdropNode =
        SampledBackdropNode(backdrop, sampleLayer, shape, composeEffect, radiusPx)
    override fun update(node: SampledBackdropNode) =
        node.updateState(backdrop, sampleLayer, shape, composeEffect, radiusPx)
    override fun InspectorInfo.inspectableProperties() { name = "mochySampledBackdrop" }
}

private class SampledBackdropNode(
    private var backdrop: MochyBackdropState,
    private var sampleLayer: GraphicsLayer,
    private var shape: Shape,
    private var composeEffect: androidx.compose.ui.graphics.RenderEffect,
    private var radiusPx: Float,
) : Modifier.Node(), DrawModifierNode, GlobalPositionAwareModifierNode {
    private var selfCoordinates: LayoutCoordinates? = null
    private var selfOriginInRoot: Offset = Offset.Unspecified
    private var resolvedOrigin: Offset = Offset.Unspecified
    private var resolvedScaleX: Float = 1f
    private var resolvedScaleY: Float = 1f
    private var appliedEffectLayer: GraphicsLayer? = null
    private var appliedEffect: androidx.compose.ui.graphics.RenderEffect? = null
    private var cachedPath: Path? = null
    private var cachedWidth: Float = -1f
    private var cachedHeight: Float = -1f
    private var cachedShape: Shape? = null
    private var cachedLayoutDir: LayoutDirection? = null
    private val invalidator: () -> Unit = { if (isAttached) invalidateDraw() }

    override fun onAttach() = backdrop.registerInvalidator(invalidator)

    override fun onDetach() {
        backdrop.unregisterInvalidator(invalidator)
        selfCoordinates = null
        selfOriginInRoot = Offset.Unspecified
        appliedEffectLayer = null
        appliedEffect = null
    }

    fun updateState(
        nextBackdrop: MochyBackdropState,
        nextSampleLayer: GraphicsLayer,
        nextShape: Shape,
        nextEffect: androidx.compose.ui.graphics.RenderEffect,
        nextRadiusPx: Float,
    ) {
        if (nextBackdrop !== backdrop) {
            if (isAttached) {
                backdrop.unregisterInvalidator(invalidator)
                nextBackdrop.registerInvalidator(invalidator)
            }
            backdrop = nextBackdrop
        }
        val needsRedraw = nextSampleLayer !== sampleLayer || nextShape != shape ||
            nextEffect != composeEffect || nextRadiusPx != radiusPx
        sampleLayer = nextSampleLayer
        shape = nextShape
        composeEffect = nextEffect
        radiusPx = nextRadiusPx
        if (needsRedraw && isAttached) invalidateDraw()
    }

    override fun onGloballyPositioned(coordinates: LayoutCoordinates) {
        selfCoordinates = coordinates
        val origin = coordinates.positionInRoot()
        val prevScaleX = resolvedScaleX
        val prevScaleY = resolvedScaleY
        val w = coordinates.size.width.toFloat()
        val h = coordinates.size.height.toFloat()
        val scaleChanged = w > 0f && h > 0f && resolveRelativeTransform(w, h) &&
            (abs(resolvedScaleX - prevScaleX) > MIN_VALID_SCALE || abs(resolvedScaleY - prevScaleY) > MIN_VALID_SCALE)
        if (origin != selfOriginInRoot || scaleChanged) {
            selfOriginInRoot = origin
            if (isAttached) invalidateDraw()
        }
    }

    private fun resolveRelativeTransform(localWidth: Float, localHeight: Float): Boolean {
        val hostCoords = backdrop.hostCoordinates
        val selfCoords = selfCoordinates
        if (hostCoords != null && selfCoords != null && hostCoords.isAttached && selfCoords.isAttached) {
            if (hostCoords.findRootCoordinates() !== selfCoords.findRootCoordinates()) return false
            return try {
                val p0 = hostCoords.localPositionOf(selfCoords, Offset.Zero)
                val pX = hostCoords.localPositionOf(selfCoords, Offset(localWidth, 0f))
                val pY = hostCoords.localPositionOf(selfCoords, Offset(0f, localHeight))
                val sx = (pX.x - p0.x) / localWidth
                val sy = (pY.y - p0.y) / localHeight
                val valid = p0.x.isFinite() && p0.y.isFinite() && sx.isFinite() && sy.isFinite() &&
                    abs(sx) >= MIN_VALID_SCALE && abs(sy) >= MIN_VALID_SCALE
                if (valid) {
                    resolvedOrigin = p0
                    resolvedScaleX = sx
                    resolvedScaleY = sy
                }
                valid
            } catch (e: IllegalArgumentException) {
                Log.w(BACKDROP_TAG, "Skipping backdrop sample across detached or disjoint roots", e)
                false
            }
        }
        val hostOrigin = backdrop.hostOriginInRoot
        val fallback = if (hostOrigin != Offset.Unspecified && selfOriginInRoot != Offset.Unspecified) {
            selfOriginInRoot - hostOrigin
        } else {
            return false
        }
        if (!fallback.x.isFinite() || !fallback.y.isFinite()) return false
        resolvedOrigin = fallback
        resolvedScaleX = 1f
        resolvedScaleY = 1f
        return true
    }

    private fun resolveClipPath(scope: ContentDrawScope): Path {
        val existing = cachedPath
        if (existing != null && cachedWidth == scope.size.width && cachedHeight == scope.size.height &&
            cachedShape == shape && cachedLayoutDir == scope.layoutDirection
        ) return existing
        return Path().apply {
            when (val outline = shape.createOutline(scope.size, scope.layoutDirection, scope)) {
                is Outline.Rectangle -> addRect(outline.rect)
                is Outline.Rounded -> addRoundRect(outline.roundRect)
                is Outline.Generic -> addPath(outline.path)
            }
        }.also {
            cachedPath = it
            cachedWidth = scope.size.width
            cachedHeight = scope.size.height
            cachedShape = shape
            cachedLayoutDir = scope.layoutDirection
        }
    }

    override fun ContentDrawScope.draw() {
        val canSample = backdrop.isRecorded && !backdrop.layer.isReleased && !sampleLayer.isReleased &&
            radiusPx.isFinite() && radiusPx > 0f && size.width.isFinite() && size.height.isFinite() &&
            size.width > 0f && size.height > 0f
        if (canSample && resolveRelativeTransform(size.width, size.height)) {
            val origin = resolvedOrigin
            val sx = resolvedScaleX
            val sy = resolvedScaleY
            val padPx = ceil(radiusPx).toInt().coerceAtLeast(1)
            val w = size.width.roundToInt() + padPx * 2
            val h = size.height.roundToInt() + padPx * 2
            if (w > 0 && h > 0) {
                if (appliedEffectLayer !== sampleLayer || appliedEffect != composeEffect) {
                    sampleLayer.renderEffect = composeEffect
                    appliedEffectLayer = sampleLayer
                    appliedEffect = composeEffect
                }
                sampleLayer.record(size = IntSize(w, h)) {
                    if (abs(sx - 1f) > MIN_VALID_SCALE || abs(sy - 1f) > MIN_VALID_SCALE) {
                        translate(left = padPx.toFloat(), top = padPx.toFloat()) {
                            scale(scaleX = 1f / sx, scaleY = 1f / sy, pivot = Offset.Zero) {
                                translate(left = -origin.x, top = -origin.y) { drawLayer(backdrop.layer) }
                            }
                        }
                    } else {
                        translate(left = -origin.x + padPx, top = -origin.y + padPx) { drawLayer(backdrop.layer) }
                    }
                }
                clipPath(resolveClipPath(this)) {
                    translate(left = -padPx.toFloat(), top = -padPx.toFloat()) { drawLayer(sampleLayer) }
                }
            }
        }
        drawContent()
    }
}
