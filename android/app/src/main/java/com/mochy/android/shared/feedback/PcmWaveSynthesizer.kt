package com.mochy.android.shared.feedback

import kotlin.math.PI
import kotlin.math.abs
import kotlin.math.cos
import kotlin.math.exp
import kotlin.math.ln
import kotlin.math.pow
import kotlin.math.roundToInt
import kotlin.math.sin

/**
 * Pure Kotlin 16-bit signed mono PCM (`44100 Hz`) synthesizer for Mochy ambient UI sounds.
 * Generates click-free waveforms in memory so the repository carries zero binary audio assets
 * (`ANDROID-NATIVE-R2-02`).
 */
object PcmWaveSynthesizer {
    const val SAMPLE_RATE_HZ: Int = 44100
    const val SEND_POP_DURATION_MS: Int = 42
    const val COMPLETION_CHIME_DURATION_MS: Int = 220

    private const val SEND_POP_START_HZ: Double = 480.0
    private const val SEND_POP_END_HZ: Double = 760.0
    private const val SEND_POP_PEAK_GAIN: Double = 0.22

    private const val CHIME_PRIMARY_HZ: Double = 880.0
    private const val CHIME_FIFTH_HZ: Double = 1318.5
    private const val CHIME_STAGGER_SECONDS: Double = 0.055
    private const val CHIME_ATTACK_SECONDS: Double = 0.006
    private const val CHIME_RELEASE_SECONDS: Double = 0.025
    private const val CHIME_PRIMARY_DECAY_SECONDS: Double = 0.078
    private const val CHIME_FIFTH_DECAY_SECONDS: Double = 0.072
    private const val CHIME_PEAK_GAIN: Double = 0.26

    /**
     * Synthesizes a `42 ms` smooth Hann-windowed exponential frequency chirp (`480 Hz -> 760 Hz`)
     * at peak gain `0.22` for message send confirmation.
     */
    fun synthesizeSendPop(): ShortArray {
        val sampleCount = sampleCountForDurationMs(SEND_POP_DURATION_MS)
        val output = ShortArray(sampleCount)
        if (sampleCount <= 1) return output

        val durationSeconds = (sampleCount - 1).toDouble() / SAMPLE_RATE_HZ.toDouble()
        val freqRatio = SEND_POP_END_HZ / SEND_POP_START_HZ
        val lnRatio = ln(freqRatio)
        val phaseFactor = (2.0 * PI * SEND_POP_START_HZ * durationSeconds) / lnRatio
        val maxAmplitude = SEND_POP_PEAK_GAIN * Short.MAX_VALUE.toDouble()

        for (i in 0 until sampleCount) {
            val normalizedTime = i.toDouble() / (sampleCount - 1).toDouble()
            val window = 0.5 * (1.0 - cos(2.0 * PI * normalizedTime))
            val phase = phaseFactor * (freqRatio.pow(normalizedTime) - 1.0)
            val sample = sin(phase) * window * maxAmplitude
            output[i] = clampToPcm16(sample)
        }
        return output
    }

    /**
     * Synthesizes a `220 ms` soft decaying pure-fifth dual-tone (`880 Hz` A5 + `55 ms`-staggered
     * `1318.5 Hz` E6) at peak gain `0.26` with smooth Hann attack and release edges.
     */
    fun synthesizeCompletionChime(): ShortArray {
        val sampleCount = sampleCountForDurationMs(COMPLETION_CHIME_DURATION_MS)
        val output = ShortArray(sampleCount)
        if (sampleCount <= 1) return output

        val durationSeconds = (sampleCount - 1).toDouble() / SAMPLE_RATE_HZ.toDouble()
        val releaseStartSeconds = (durationSeconds - CHIME_RELEASE_SECONDS).coerceAtLeast(0.0)
        val raw = DoubleArray(sampleCount)
        var peakAbs = 0.0

        for (i in 0 until sampleCount) {
            val t = i.toDouble() / SAMPLE_RATE_HZ.toDouble()
            val tailWindow = if (t >= releaseStartSeconds && CHIME_RELEASE_SECONDS > 0.0) {
                val u = ((t - releaseStartSeconds) / CHIME_RELEASE_SECONDS).coerceIn(0.0, 1.0)
                0.5 * (1.0 + cos(PI * u))
            } else {
                1.0
            }

            val primaryEnv = halfHannAttack(t, CHIME_ATTACK_SECONDS) *
                exp(-t / CHIME_PRIMARY_DECAY_SECONDS) * tailWindow
            val primaryTone = sin(2.0 * PI * CHIME_PRIMARY_HZ * t) * primaryEnv

            val fifthTime = t - CHIME_STAGGER_SECONDS
            val fifthTone = if (fifthTime > 0.0) {
                val fifthEnv = halfHannAttack(fifthTime, CHIME_ATTACK_SECONDS) *
                    exp(-fifthTime / CHIME_FIFTH_DECAY_SECONDS) * tailWindow
                sin(2.0 * PI * CHIME_FIFTH_HZ * fifthTime) * fifthEnv
            } else {
                0.0
            }

            val mixed = 0.56 * primaryTone + 0.44 * fifthTone
            raw[i] = mixed
            val absVal = abs(mixed)
            if (absVal > peakAbs) {
                peakAbs = absVal
            }
        }

        if (peakAbs <= 0.0) return output
        val scale = (CHIME_PEAK_GAIN * Short.MAX_VALUE.toDouble()) / peakAbs
        for (i in 0 until sampleCount) {
            output[i] = clampToPcm16(raw[i] * scale)
        }
        output[0] = 0
        output[sampleCount - 1] = 0
        return output
    }

    internal fun sampleCountForDurationMs(durationMs: Int): Int =
        (SAMPLE_RATE_HZ * durationMs) / 1000

    private fun halfHannAttack(elapsedSeconds: Double, attackSeconds: Double): Double {
        if (elapsedSeconds <= 0.0) return 0.0
        if (elapsedSeconds >= attackSeconds || attackSeconds <= 0.0) return 1.0
        return 0.5 * (1.0 - cos(PI * elapsedSeconds / attackSeconds))
    }

    private fun clampToPcm16(value: Double): Short =
        value.roundToInt()
            .coerceIn(Short.MIN_VALUE.toInt(), Short.MAX_VALUE.toInt())
            .toShort()
}
