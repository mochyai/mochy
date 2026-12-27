package com.mochy.android.shared.feedback

import kotlin.math.abs
import kotlin.math.sqrt
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class PcmWaveSynthesizerTest {

    @Test
    fun sendPopMatches42msLengthAndSafeAmplitudeEnvelope() {
        val samples = PcmWaveSynthesizer.synthesizeSendPop()
        val expectedLength = (PcmWaveSynthesizer.SAMPLE_RATE_HZ * 42) / 1000
        assertEquals(expectedLength, samples.size)

        val maxAllowed = (0.30 * Short.MAX_VALUE).toInt()
        val maxAbs = samples.maxOf { abs(it.toInt()) }
        assertTrue("Expected non-zero peak, got $maxAbs", maxAbs > 1000)
        assertTrue("Peak amplitude $maxAbs exceeded 0.30 ceiling ($maxAllowed)", maxAbs <= maxAllowed)

        val rms = computeRms(samples)
        assertTrue("Expected positive RMS energy, got $rms", rms > 500.0)

        // Smooth Hann fade-in and fade-out at boundaries
        assertEquals(0.toShort(), samples.first())
        assertEquals(0.toShort(), samples.last())
        val leadingWindowMax = samples.take(32).maxOf { abs(it.toInt()) }
        val trailingWindowMax = samples.takeLast(32).maxOf { abs(it.toInt()) }
        assertTrue("Leading edge should fade in smoothly ($leadingWindowMax vs $maxAbs)", leadingWindowMax < maxAbs / 4)
        assertTrue("Trailing edge should fade out smoothly ($trailingWindowMax vs $maxAbs)", trailingWindowMax < maxAbs / 4)
    }

    @Test
    fun completionChimeMatches220msLengthDualToneAndFadeBoundaries() {
        val samples = PcmWaveSynthesizer.synthesizeCompletionChime()
        val expectedLength = (PcmWaveSynthesizer.SAMPLE_RATE_HZ * 220) / 1000
        assertEquals(expectedLength, samples.size)

        val maxAllowed = (0.30 * Short.MAX_VALUE).toInt()
        val maxAbs = samples.maxOf { abs(it.toInt()) }
        assertTrue("Expected non-zero peak, got $maxAbs", maxAbs > 2000)
        assertTrue("Peak amplitude $maxAbs exceeded 0.30 ceiling ($maxAllowed)", maxAbs <= maxAllowed)

        val rms = computeRms(samples)
        assertTrue("Expected positive RMS energy, got $rms", rms > 500.0)

        // Both the initial A5 segment (< 55ms) and the staggered E6 segment (> 55ms) carry energy
        val staggerIndex = (PcmWaveSynthesizer.SAMPLE_RATE_HZ * 55) / 1000
        val firstSegmentRms = computeRms(samples.copyOfRange(0, staggerIndex))
        val secondSegmentRms = computeRms(samples.copyOfRange(staggerIndex, samples.size))
        assertTrue("First tone segment must have non-zero energy", firstSegmentRms > 400.0)
        assertTrue("Staggered fifth segment must have non-zero energy", secondSegmentRms > 400.0)

        // Click-free start and end boundaries
        assertEquals(0.toShort(), samples.first())
        assertEquals(0.toShort(), samples.last())
        val leadingWindowMax = samples.take(24).maxOf { abs(it.toInt()) }
        val trailingWindowMax = samples.takeLast(24).maxOf { abs(it.toInt()) }
        assertTrue("Leading edge should fade in smoothly ($leadingWindowMax vs $maxAbs)", leadingWindowMax < maxAbs / 4)
        assertTrue("Trailing edge should fade out smoothly ($trailingWindowMax vs $maxAbs)", trailingWindowMax < maxAbs / 4)
    }

    private fun computeRms(samples: ShortArray): Double {
        if (samples.isEmpty()) return 0.0
        var sumSq = 0.0
        for (s in samples) {
            val v = s.toDouble()
            sumSq += v * v
        }
        return sqrt(sumSq / samples.size.toDouble())
    }
}
