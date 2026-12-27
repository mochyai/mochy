package com.mochy.android.designsystem.symbols

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt
import kotlin.random.Random

/** One streaming particle inside [SparkFieldEngine] (`web/src/components/chat/agent/sparkField.ts`). */
data class SparkParticle(
    var live: Boolean = false,
    var age: Float = 0f,
    var x: Float = 0f,
    var y: Float = 0f,
    var pace: Float = 0f,
    var size: Float = 0f,
    var alpha: Float = 0f,
)

/**
 * Pure Kotlin 24-particle thinking-spark field engine ported 1:1 from
 * `web/src/components/chat/agent/sparkField.ts`. Coordinates are in dp from the fill's left edge.
 */
object SparkFieldEngine {
    const val MAX_SPARKS: Int = 24
    const val FADE_IN_SEC: Float = 0.15f

    fun sparksAt(place: Float): Int = (6f + clampUnit(place) * (MAX_SPARKS - 6)).roundToInt()

    fun speedAt(place: Float): Float = 60f + clampUnit(place) * 120f

    fun newSparks(): MutableList<SparkParticle> = MutableList(MAX_SPARKS) { SparkParticle() }

    fun launch(
        spark: SparkParticle,
        originDp: Float,
        heightDp: Float,
        rand: () -> Float,
        joining: Boolean = false,
    ) {
        spark.live = true
        spark.age = 0f
        spark.x = if (joining) rand() * originDp else originDp
        spark.y = 5f + rand() * max(0f, heightDp - 10f)
        spark.pace = 0.6f + rand() * 0.8f
        spark.size = 1.4f + rand() * 1.6f
        spark.alpha = 0.55f + rand() * 0.45f
    }

    fun step(
        sparks: List<SparkParticle>,
        dtSec: Float,
        originDp: Float,
        heightDp: Float,
        place: Float?,
        rand: () -> Float = { Random.nextFloat() },
    ) {
        val count = if (place == null) 0 else sparksAt(place)
        val baseSpeed = if (place == null) speedAt(0f) else speedAt(place)
        sparks.forEachIndexed { index, spark ->
            val flying = spark.live
            if (flying) {
                spark.age += dtSec
                spark.x -= baseSpeed * spark.pace * dtSec
                if (spark.x + spark.size * 0.5f < 0f) {
                    spark.live = false
                }
            }
            if (!spark.live && index < count) {
                launch(spark, originDp, heightDp, rand, joining = !flying)
            }
        }
    }

    fun shine(spark: SparkParticle): Float =
        if (!spark.live) 0f else spark.alpha * min(1f, spark.age / FADE_IN_SEC)

    private fun clampUnit(value: Float): Float = value.coerceIn(0f, 1f)
}

/**
 * 24-particle radial-glow spark trail for active thinking sliders and reasoning headers
 * (`web/src/components/chat/agent/ThinkingSparks.vue`). When [active] turns false, in-flight
 * particles finish drifting off-screen and the frame loop stops (`0%` idle CPU).
 */
@Composable
fun ThinkingSparks(
    active: Boolean = true,
    modifier: Modifier = Modifier,
    at: Float = 0.65f,
    tint: Color = Color.White,
    reducedMotion: Boolean = false,
) {
    if (reducedMotion) return

    val sparks = remember { SparkFieldEngine.newSparks() }
    var canvasSizePx by remember { mutableStateOf(IntSize.Zero) }
    var frameTick by remember { mutableIntStateOf(0) }
    val currentAt by rememberUpdatedState(at.coerceIn(0f, 1f))
    val currentActive by rememberUpdatedState(active)
    val density = LocalDensity.current.density.coerceAtLeast(0.01f)

    LaunchedEffect(active, canvasSizePx) {
        if (canvasSizePx.width <= 0 || canvasSizePx.height <= 0) return@LaunchedEffect
        if (!active && sparks.none { it.live }) return@LaunchedEffect
        var lastNanos = -1L
        while (currentActive || sparks.any { it.live }) {
            withFrameNanos { now ->
                val dt = if (lastNanos < 0L) {
                    0.016f
                } else {
                    ((now - lastNanos) / 1_000_000_000f).coerceIn(0f, 0.05f)
                }
                lastNanos = now
                val widthDp = canvasSizePx.width / density
                val heightDp = canvasSizePx.height / density
                val place = currentAt
                val originDp = 14f + place * max(0f, widthDp - 28f)
                SparkFieldEngine.step(
                    sparks = sparks,
                    dtSec = dt,
                    originDp = originDp,
                    heightDp = heightDp,
                    place = if (currentActive) place else null,
                )
                frameTick++
            }
        }
    }

    Canvas(
        modifier = modifier
            .fillMaxSize()
            .onSizeChanged { canvasSizePx = it }
            .clearAndSetSemantics {},
    ) {
        // Read frameTick so Compose invalidates this DrawScope on every stepped frame.
        if (frameTick < 0) return@Canvas
        val pxPerDp = this.density
        for (spark in sparks) {
            val alpha = SparkFieldEngine.shine(spark)
            if (alpha <= 0.001f) continue
            val center = Offset(spark.x * pxPerDp, spark.y * pxPerDp)
            val radius = (spark.size * 1.5f * pxPerDp).coerceAtLeast(1f)
            val glow = Brush.radialGradient(
                colorStops = arrayOf(
                    0.00f to tint.copy(alpha = tint.alpha * alpha),
                    0.30f to tint.copy(alpha = tint.alpha * alpha * 0.90f),
                    0.45f to tint.copy(alpha = tint.alpha * alpha * 0.25f),
                    1.00f to tint.copy(alpha = 0f),
                ),
                center = center,
                radius = radius,
            )
            drawCircle(brush = glow, radius = radius, center = center)
        }
    }
}

/** Three-mode thinking lightbulb state (`Lightbulb` / `LightbulbAuto` / `LightbulbOff`). */
enum class ThinkingBulbMode {
    NORMAL,
    AUTO,
    OFF,
}

@Composable
fun MochyThinkingBulbIcon(
    tint: Color,
    modifier: Modifier = Modifier,
    mode: ThinkingBulbMode = ThinkingBulbMode.NORMAL,
    size: Dp = 16.dp,
    strokeWidth: Dp = 1.5.dp,
    contentDescription: String? = null,
) {
    val iconName = when (mode) {
        ThinkingBulbMode.NORMAL -> MochyIconName.Lightbulb
        ThinkingBulbMode.AUTO -> MochyIconName.LightbulbAuto
        ThinkingBulbMode.OFF -> MochyIconName.LightbulbOff
    }
    MochyHugeicon(
        name = iconName,
        tint = tint,
        modifier = modifier,
        size = size,
        strokeWidth = strokeWidth,
        contentDescription = contentDescription,
    )
}
