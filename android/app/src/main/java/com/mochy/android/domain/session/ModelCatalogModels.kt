package com.mochy.android.domain.session

import kotlin.math.abs
import kotlin.math.roundToInt
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable
enum class CompactionThresholdMode {
    @SerialName("sweet_spot")
    SWEET_SPOT,

    @SerialName("full_window")
    FULL_WINDOW,

    @SerialName("custom")
    CUSTOM,
}

/**
 * Image generation parameter capabilities declared on an image-capable catalog model.
 */
@Serializable
data class ModelImageCapabilities(
    @SerialName("aspect_ratios")
    val aspectRatios: List<String> = emptyList(),
    val resolutions: List<String> = emptyList(),
    @SerialName("max_count")
    val maxCount: Int = 1,
    val qualities: List<String> = emptyList(),
    val backgrounds: List<String> = emptyList(),
)

/**
 * Model entry in the user's or deployment's catalog (`/api/catalog`).
 */
@Serializable
data class ModelCatalogEntry(
    val id: String,
    val version: Long = 1L,
    val name: String,
    val description: String = "",
    val enabled: Boolean = true,
    @SerialName("context_window")
    val contextWindow: Int = 128_000,
    @SerialName("sweet_spot_tokens")
    val sweetSpotTokens: Int? = null,
    @SerialName("compaction_threshold_tokens")
    val compactionThresholdTokens: Int? = null,
    @SerialName("compaction_mode")
    val compactionMode: CompactionThresholdMode = CompactionThresholdMode.SWEET_SPOT,
    @SerialName("thinking_ladder")
    val thinkingLadder: List<String> = listOf("off", "low", "medium", "high"),
    @SerialName("supports_agent_tools")
    val supportsAgentTools: Boolean = true,
    @SerialName("outputs_image")
    val outputsImage: Boolean = false,
    @SerialName("max_images")
    val maxImages: Int = 4,
    @SerialName("developer_instructions")
    val developerInstructions: String = "",
    @SerialName("custom_route_order")
    val customRouteOrder: Boolean = false,
    @SerialName("send_problem")
    val sendProblem: String? = null,
    @SerialName("image_capabilities")
    val imageCapabilities: ModelImageCapabilities? = null,
) {
    val supportsThinking: Boolean
        get() = thinkingLadder.count { it != "off" } > 0

    val formattedContextWindowLabel: String
        get() = when {
            outputsImage && contextWindow <= 0 -> "画图"
            contextWindow >= 1_000_000 && contextWindow % 1_000_000 == 0 -> "${contextWindow / 1_000_000}M"
            contextWindow >= 1_000 -> "${contextWindow / 1_000}K"
            else -> contextWindow.toString()
        }
}

/**
 * Reference model preset returned by `GET /api/models/presets`.
 */
@Serializable
data class ModelPresetSpec(
    val id: String,
    val name: String,
    @SerialName("context_window")
    val contextWindow: Int,
    @SerialName("sweet_spot_tokens")
    val sweetSpotTokens: Int? = null,
    @SerialName("thinking_ladder")
    val thinkingLadder: List<String> = emptyList(),
)

/**
 * Pure validation and snapping rules for model thinking ladders and `±3%` sweet-spot compaction thresholds.
 */
object ThinkingLadderRules {
    const val MIN_RUNGS: Int = 2
    const val MAX_RUNGS: Int = 10
    const val SWEET_SPOT_MAGNET_TOLERANCE: Float = 0.03f
    private val validRungRegex = Regex("""^[a-z0-9][a-z0-9_-]{0,23}$""")

    fun isValidLadder(rungs: List<String>): Boolean {
        if (rungs.size !in MIN_RUNGS..MAX_RUNGS) return false
        if (rungs.firstOrNull() != "off") return false
        if (rungs.distinct().size != rungs.size) return false
        return rungs.drop(1).all { rung ->
            rung != "auto" && rung != "off" && validRungRegex.matches(rung)
        }
    }

    /**
     * Resolves [requestedTier] against [ladder], preserving `"auto"` and snapping missing legacy tiers
     * to `"high"` or the strongest available rung without throwing errors.
     */
    fun snapTierToLadder(requestedTier: String, ladder: List<String>): String {
        if (ladder.isEmpty()) return "off"
        val normalized = requestedTier.trim().lowercase()
        if (normalized == "auto") return "auto"
        if (normalized in ladder) return normalized
        return when {
            "high" in ladder -> "high"
            else -> ladder.last()
        }
    }

    /**
     * Normalized slider position in `0f..1f` for [tier] along [ladder] (used by `ThinkingSparks`).
     */
    fun normalizedPosition(tier: String, ladder: List<String>): Float {
        if (ladder.size <= 1) return 0f
        val idx = ladder.indexOf(tier).takeIf { it >= 0 } ?: (ladder.size - 1)
        return (idx.toFloat() / (ladder.size - 1).toFloat()).coerceIn(0f, 1f)
    }

    /**
     * Snaps [candidateTokens] to [sweetSpotTokens] when within `±3%` of [contextWindow].
     */
    fun snapToSweetSpotIfClose(
        candidateTokens: Int,
        contextWindow: Int,
        sweetSpotTokens: Int?,
    ): Pair<Int, Boolean> {
        if (sweetSpotTokens == null || contextWindow <= 0) {
            return candidateTokens.coerceIn(1, contextWindow.coerceAtLeast(1)) to false
        }
        val clamped = candidateTokens.coerceIn(1, contextWindow)
        val deltaRatio = abs(clamped - sweetSpotTokens).toFloat() / contextWindow.toFloat()
        return if (deltaRatio <= SWEET_SPOT_MAGNET_TOLERANCE) {
            sweetSpotTokens to true
        } else {
            ((clamped / 1000.0).roundToInt() * 1000).coerceIn(1000, contextWindow) to false
        }
    }
}
