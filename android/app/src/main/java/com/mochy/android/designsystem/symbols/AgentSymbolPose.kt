package com.mochy.android.designsystem.symbols

/** Visual animation state of Mochy's pill-bot [AgentSymbol]. */
enum class AgentSymbolState {
    REST,
    WORKING,
    WAITING,
    DONE,
    FAILED,
    CANCELLED;

    val hasLoop: Boolean
        get() = this == WORKING || this == WAITING || this == DONE || this == FAILED

    companion object {
        val Rest: AgentSymbolState get() = REST
        val Working: AgentSymbolState get() = WORKING
        val Waiting: AgentSymbolState get() = WAITING
        val Done: AgentSymbolState get() = DONE
        val Failed: AgentSymbolState get() = FAILED
        val Cancelled: AgentSymbolState get() = CANCELLED
        val Idle: AgentSymbolState get() = REST
        val Active: AgentSymbolState get() = WORKING
        val Alert: AgentSymbolState get() = WAITING
    }
}

typealias AgentVisualState = AgentSymbolState

enum class AgentSlotGlyph {
    WRENCH,
    DOTS,
    CHECK,
    CROSS,
}

enum class AgentEyeSet {
    LIDS,
    JOY,
    SAD,
    WINCE,
}

data class AgentPose(
    val glyph: AgentSlotGlyph,
    val eyes: AgentEyeSet,
    val asks: Boolean,
) {
    companion object {
        /** Fraction of the head outline drawn while the `?` sits in its top-right opening. */
        const val ASK_OPENING: Float = 0.798f

        fun forState(state: AgentSymbolState): AgentPose = when (state) {
            AgentSymbolState.REST -> AgentPose(AgentSlotGlyph.WRENCH, AgentEyeSet.LIDS, asks = false)
            AgentSymbolState.WORKING -> AgentPose(AgentSlotGlyph.WRENCH, AgentEyeSet.LIDS, asks = false)
            AgentSymbolState.WAITING -> AgentPose(AgentSlotGlyph.DOTS, AgentEyeSet.LIDS, asks = true)
            AgentSymbolState.DONE -> AgentPose(AgentSlotGlyph.CHECK, AgentEyeSet.JOY, asks = false)
            AgentSymbolState.FAILED -> AgentPose(AgentSlotGlyph.CROSS, AgentEyeSet.SAD, asks = false)
            AgentSymbolState.CANCELLED -> AgentPose(AgentSlotGlyph.WRENCH, AgentEyeSet.SAD, asks = false)
        }
    }
}

data class AgentGlyphTransform(
    val opacity: Float = 0f,
    val scale: Float = 1f,
    val angleDeg: Float = 0f,
    val drawFraction: Float = 1f,
)

data class AgentEyeTrack(
    val scaleY: Float = 1f,
    val opacity: Float = 0f,
)

data class AgentSymbolFrame(
    val headOffsetX: Float = 0f,
    val headOffsetY: Float = 0f,
    val headAngleDeg: Float = 0f,
    val eyeOffsetX: Float = 0f,
    val eyeOffsetY: Float = 0f,
    val outlineTrim: Float = 1f,
    val lids: AgentEyeTrack = AgentEyeTrack(),
    val joy: AgentEyeTrack = AgentEyeTrack(),
    val sad: AgentEyeTrack = AgentEyeTrack(),
    val wince: AgentEyeTrack = AgentEyeTrack(),
    val wrench: AgentGlyphTransform = AgentGlyphTransform(),
    val dots: AgentGlyphTransform = AgentGlyphTransform(),
    val check: AgentGlyphTransform = AgentGlyphTransform(),
    val cross: AgentGlyphTransform = AgentGlyphTransform(),
    val question: AgentGlyphTransform = AgentGlyphTransform(),
    val dotLifts: List<Float> = listOf(0f, 0f, 0f),
) {
    fun withEye(eye: AgentEyeSet, track: AgentEyeTrack): AgentSymbolFrame = when (eye) {
        AgentEyeSet.LIDS -> copy(lids = track)
        AgentEyeSet.JOY -> copy(joy = track)
        AgentEyeSet.SAD -> copy(sad = track)
        AgentEyeSet.WINCE -> copy(wince = track)
    }

    fun withGlyph(glyph: AgentSlotGlyph, transform: AgentGlyphTransform): AgentSymbolFrame = when (glyph) {
        AgentSlotGlyph.WRENCH -> copy(wrench = transform)
        AgentSlotGlyph.DOTS -> copy(dots = transform)
        AgentSlotGlyph.CHECK -> copy(check = transform)
        AgentSlotGlyph.CROSS -> copy(cross = transform)
    }

    companion object {
        fun rest(state: AgentSymbolState): AgentSymbolFrame {
            val pose = AgentPose.forState(state)
            val shownGlyph = AgentGlyphTransform(opacity = 1f, scale = 1f, angleDeg = 0f, drawFraction = 1f)
            var frame = AgentSymbolFrame(
                outlineTrim = if (pose.asks) AgentPose.ASK_OPENING else 1f,
            )
            frame = frame.withEye(pose.eyes, AgentEyeTrack(scaleY = 1f, opacity = 1f))
            frame = frame.withGlyph(pose.glyph, shownGlyph)
            if (pose.asks) {
                frame = frame.copy(question = shownGlyph)
            }
            return frame
        }
    }
}
