package com.mochy.android.designsystem.symbols

import com.mochy.android.designsystem.svg.SvgPathParser
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class SymbolMotionTest {
    @Test
    fun agentAndCompactVectorPathsParseCleanly() {
        val paths = listOf(
            OUTLINE_D,
            JOY_EYES_D,
            SAD_EYES_D,
            WINCE_EYES_D,
            QUESTION_HOOK_D,
            WRENCH_D,
            CHECK_D,
            COMPACT_BRACKETS_D,
            COMPACT_ARROW_D,
        )
        for (d in paths) {
            val segments = SvgPathParser.parseSegments(d)
            assertTrue("Expected non-empty segments for '$d'", segments.isNotEmpty())
            assertTrue("Expected non-null bounds for '$d'", SvgPathParser.computeBounds(segments) != null)
        }
    }

    @Test
    fun agentSymbolWorkingLoopPeriodicityAndKeyframesAt0_2800_5600_11200Ms() {
        val f0 = AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.Active, 0.0)
        val f150 = AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.WORKING, 150.0)
        val f2800 = AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.WORKING, 2800.0)
        val f4770 = AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.WORKING, 4770.0)
        val f5600 = AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.WORKING, 5600.0)
        val f11200 = AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.WORKING, 11200.0)
        val f14000 = AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.WORKING, 11200.0 + 2800.0)

        assertEquals(0f, f0.wrench.angleDeg, 1e-4f)
        assertEquals(22f, f150.wrench.angleDeg, 1e-3f)
        // At 2800ms: slow ratchet stroke loaded pull (< 0 deg) with 0.8 squint on lids.
        assertTrue("Expected negative loaded ratchet angle at 2800ms, got ${f2800.wrench.angleDeg}", f2800.wrench.angleDeg < -10f)
        assertEquals(0.8f, f2800.lids.scaleY, 1e-3f)
        // At 4770ms: blink hold (0.1f scaleY).
        assertEquals(0.1f, f4770.lids.scaleY, 1e-3f)
        // At 5600ms: second fast pair peak.
        assertTrue("Expected positive fast-pair angle near 5600ms, got ${f5600.wrench.angleDeg}", f5600.wrench.angleDeg > 15f)
        // Exact 11200ms periodicity.
        assertFrameApproxEquals(f0, f11200)
        assertFrameApproxEquals(f2800, f14000)

        // 3600ms gentle breathing periodicity.
        assertEquals(0f, AgentSymbolMotionEngine.evaluateBreathing(0.0), 1e-4f)
        assertEquals(1f, AgentSymbolMotionEngine.evaluateBreathing(1800.0), 1e-4f)
        assertEquals(0f, AgentSymbolMotionEngine.evaluateBreathing(3600.0), 1e-4f)
        assertEquals(0f, AgentSymbolMotionEngine.evaluateBreathing(1800.0, reducedMotion = true), 1e-4f)
    }

    @Test
    fun agentSymbolWaitingDoneFailedLoopsAndReducedMotion() {
        // WAITING (Alert): 4800ms loop, 0.798f outline opening, hopping dots, bobbing question mark.
        val w0 = AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.Alert, 0.0)
        val w610 = AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.WAITING, 610.0)
        val w1630 = AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.WAITING, 1630.0)
        val w4800 = AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.WAITING, 4800.0)
        assertEquals(AgentPose.ASK_OPENING, w0.outlineTrim, 1e-4f)
        assertEquals(1f, w0.dots.opacity, 1e-4f)
        assertEquals(1f, w0.question.opacity, 1e-4f)
        assertEquals(-0.7f, w610.dotLifts[0], 1e-2f)
        assertEquals(3f, w1630.headAngleDeg, 1e-2f)
        assertFrameApproxEquals(w0, w4800)

        // DONE: 7600ms loop, check glyph + ^^ joy eyes.
        val d0 = AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.DONE, 0.0)
        val d2300 = AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.DONE, 2300.0)
        val d5220 = AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.DONE, 5220.0)
        val d7600 = AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.DONE, 7600.0)
        assertEquals(1f, d0.check.opacity, 1e-4f)
        assertEquals(1f, d0.joy.opacity, 1e-4f)
        assertEquals(-2.5f, d2300.headAngleDeg, 1e-2f)
        assertEquals(-0.38f, d5220.headOffsetY, 1e-2f)
        assertFrameApproxEquals(d0, d7600)

        // FAILED: 7200ms loop, cross glyph + v v sad eyes.
        val fl0 = AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.FAILED, 0.0)
        val fl3500 = AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.FAILED, 3500.0)
        val fl5550 = AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.FAILED, 5550.0)
        val fl7200 = AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.FAILED, 7200.0)
        assertEquals(1f, fl0.cross.opacity, 1e-4f)
        assertEquals(1f, fl0.sad.opacity, 1e-4f)
        assertEquals(0.35f, fl3500.headOffsetY, 1e-2f)
        assertEquals(0.1f, fl5550.sad.scaleY, 1e-2f)
        assertFrameApproxEquals(fl0, fl7200)

        // Reduced motion always locks every state to its static crisp rest pose.
        for (st in AgentSymbolState.entries) {
            val reduced = AgentSymbolMotionEngine.evaluateLoop(st, 2800.0, reducedMotion = true)
            assertEquals(AgentSymbolFrame.rest(st), reduced)
        }
        assertEquals(AgentSymbolFrame.rest(AgentSymbolState.Idle), AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.REST, 900.0))
    }

    @Test
    fun agentSymbolThreePhaseTransitionSettlesSwapsGlyphsAndPlaysWatchedBeats() {
        val activeWorking = AgentSymbolMotionEngine.evaluateLoop(AgentSymbolState.WORKING, 150.0)
        val toWaiting = AgentSymbolTransition(
            fromFrame = activeWorking,
            fromState = AgentSymbolState.WORKING,
            toState = AgentSymbolState.WAITING,
        )
        assertEquals(260.0, toWaiting.settleMs, 1e-4)
        assertEquals(840.0, toWaiting.totalDurationMs, 1e-4)

        // Mid-settle (130ms): wrench is still visible while its rotation decays toward 0.
        val midSettle = toWaiting.evaluate(130.0)
        assertEquals(1f, midSettle.wrench.opacity, 1e-4f)
        assertTrue(midSettle.wrench.angleDeg in 0.5f..21.5f)

        // Mid-swap-out (260 + 70 = 330ms): wrench counter-twists negative and shrinks toward 0.4.
        val midOut = toWaiting.evaluate(330.0)
        assertTrue(midOut.wrench.angleDeg < -2f)
        assertTrue(midOut.wrench.scale < 0.95f)
        assertEquals(0f, midOut.dots.opacity, 1e-4f)

        // Mid-swap-in (260 + 250 = 510ms): dots arrive and outline trims toward 0.798, question still waiting.
        val midIn = toWaiting.evaluate(510.0)
        assertTrue(midIn.dots.opacity > 0.4f)
        assertTrue(midIn.outlineTrim in 0.799f..0.99f)
        assertEquals(0f, midIn.question.opacity, 1e-4f)

        // Question arrival (260 + 470 = 730ms) and completion (840ms).
        val qArriving = toWaiting.evaluate(730.0)
        assertTrue(qArriving.question.opacity > 0.4f)
        assertTrue(qArriving.question.drawFraction in 0.1f..0.99f)
        assertEquals(AgentSymbolFrame.rest(AgentSymbolState.WAITING), toWaiting.evaluate(840.0))

        // Watched WORKING -> FAILED plays the >< wince-and-shake beat before settling into v v.
        val toFailed = AgentSymbolTransition(
            fromFrame = AgentSymbolFrame.rest(AgentSymbolState.WORKING),
            fromState = AgentSymbolState.WORKING,
            toState = AgentSymbolState.FAILED,
        )
        assertEquals(AgentSymbolTransition.BeatKind.FAILED, toFailed.beat)
        assertEquals(1080.0, toFailed.totalDurationMs, 1e-4)
        val winceMoment = toFailed.evaluate(240.0)
        assertEquals(1f, winceMoment.wince.opacity, 1e-4f)
        assertEquals(0f, winceMoment.sad.opacity, 1e-4f)
        assertNotEquals(0f, winceMoment.headAngleDeg)
        assertEquals(AgentSymbolFrame.rest(AgentSymbolState.FAILED), toFailed.evaluate(1080.0))

        // Watched WORKING -> DONE plays the hop beat.
        val toDone = AgentSymbolTransition(
            fromFrame = AgentSymbolFrame.rest(AgentSymbolState.WORKING),
            fromState = AgentSymbolState.WORKING,
            toState = AgentSymbolState.DONE,
        )
        assertEquals(AgentSymbolTransition.BeatKind.DONE, toDone.beat)
        assertTrue(toDone.evaluate(200.0).headOffsetY < -0.5f)
    }

    @Test
    fun compactSymbolFritschCarlsonSplineMonotonicityAnd2600MsLoopContinuity() {
        val splines = listOf(
            CompactSymbolMotion.arrowPress to (280.0 to 1300.0),
            CompactSymbolMotion.bottomPress to (340.0 to 1320.0),
            CompactSymbolMotion.middlePress to (400.0 to 1340.0),
        )
        for ((spline, activeRange) in splines) {
            var prev = spline.evaluate(0.0)
            var t = 5.0
            while (t <= 1440.0) {
                val cur = spline.evaluate(t)
                assertTrue("Monotonicity violated at t=$t: $cur < $prev", cur >= prev - 1e-9)
                prev = cur
                t += 5.0
            }
            // Strained middle stretch (780..920ms) slows down smoothly without stalling to zero velocity.
            if (activeRange.first <= 780.0 && activeRange.second >= 920.0) {
                val d780 = spline.evaluate(780.0)
                val d850 = spline.evaluate(850.0)
                val d920 = spline.evaluate(920.0)
                assertTrue("Expected positive displacement in strained stretch", d850 > d780 && d920 > d850)
            }
        }

        assertEquals(0f, CompactSymbolMotion.visibleAt(1.2), 1e-4f)
        assertEquals(0.5f, CompactSymbolMotion.visibleAt(1.65), 1e-4f)
        assertEquals(1f, CompactSymbolMotion.visibleAt(2.1), 1e-4f)

        val c0 = CompactSymbolMotion.sample(0.0)
        val c900 = CompactSymbolMotion.sample(900.0)
        val c1600 = CompactSymbolMotion.sample(1600.0)
        val c2100 = CompactSymbolMotion.sample(2100.0)
        val c2600 = CompactSymbolMotion.sample(2600.0)
        val c3500 = CompactSymbolMotion.sample(2600.0 + 900.0)

        assertEquals(CompactSymbolFrame.Rest, c0)
        assertEquals(CompactSymbolFrame.Rest, c2100)
        assertEquals(c0, c2600)
        assertEquals(c900, c3500)
        assertTrue(c900.arrowY < -2.5f && c900.bottomY < -1.5f && c900.middleY < -0.7f)
        assertTrue(c1600.topY < 0f && c1600.topOpacity in 0.01f..1f)
        assertEquals(CompactSymbolFrame.Rest, CompactSymbolMotion.sample(900.0, reducedMotion = true))
    }

    @Test
    fun sparkFieldEngineScalesWithThumbPlaceAndDrainsCleanly() {
        assertEquals(6, SparkFieldEngine.sparksAt(0f))
        assertEquals(15, SparkFieldEngine.sparksAt(0.5f))
        assertEquals(24, SparkFieldEngine.sparksAt(1f))
        assertEquals(60f, SparkFieldEngine.speedAt(0f), 1e-4f)
        assertEquals(180f, SparkFieldEngine.speedAt(1f), 1e-4f)

        val sparks = SparkFieldEngine.newSparks()
        assertEquals(SparkFieldEngine.MAX_SPARKS, sparks.size)
        SparkFieldEngine.step(sparks, dtSec = 0.05f, originDp = 80f, heightDp = 28f, place = 0.5f, rand = { 0.5f })
        assertEquals(15, sparks.count { it.live })

        // Deactivate (place = null) and step until every in-flight spark drifts past x < 0.
        repeat(80) {
            SparkFieldEngine.step(sparks, dtSec = 0.05f, originDp = 80f, heightDp = 28f, place = null, rand = { 0.5f })
        }
        assertEquals(0, sparks.count { it.live })
    }

    private fun assertFrameApproxEquals(a: AgentSymbolFrame, b: AgentSymbolFrame) {
        assertEquals(a.headOffsetX, b.headOffsetX, 1e-3f)
        assertEquals(a.headOffsetY, b.headOffsetY, 1e-3f)
        assertEquals(a.headAngleDeg, b.headAngleDeg, 1e-3f)
        assertEquals(a.eyeOffsetX, b.eyeOffsetX, 1e-3f)
        assertEquals(a.eyeOffsetY, b.eyeOffsetY, 1e-3f)
        assertEquals(a.outlineTrim, b.outlineTrim, 1e-3f)
        assertEquals(a.wrench.angleDeg, b.wrench.angleDeg, 1e-3f)
        assertEquals(a.lids.scaleY, b.lids.scaleY, 1e-3f)
        assertEquals(a.joy.scaleY, b.joy.scaleY, 1e-3f)
        assertEquals(a.sad.scaleY, b.sad.scaleY, 1e-3f)
        assertEquals(a.question.angleDeg, b.question.angleDeg, 1e-3f)
    }
}
