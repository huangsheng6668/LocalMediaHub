package com.juziss.localmediahub.ui.screen

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

@RunWith(RobolectricTestRunner::class)
class SeekLoadControlTest {
    @Test fun doNotReopenWhileRemainingDeferralIsCovered() {
        var time = 15_000L
        val control = SeekLoadControl { time }
        control.onGestureSeek(true)
        time += 900
        control.onGestureSeek(true)
        time += 800
        assertTrue(control.deferReadAhead(1_700_000L, 1f))
        assertFalse(control.deferReadAhead(1_699_999L, 1f))
        assertFalse(control.deferReadAhead(1_700_000L, 2f))
        assertTrue(control.deferReadAhead(3_400_000L, 2f))
        time += 400
        assertFalse(control.deferReadAhead(4_000_000L, 1f))
    }

    @Test fun rollingLookAheadNeedsTwoShortIntervalsAndStopsWhenCoverageDrops() {
        var time = 0L
        val control = SeekLoadControl { time }
        fun seek(gap: Long, direct: Boolean = true) {
            time += gap
            control.onGestureSeek(direct)
        }
        seek(0)
        seek(900)
        assertFalse(control.deferReadAhead(2_000_000L, 1f))
        seek(900)
        assertTrue(control.deferReadAhead(1_750_000L, 1f))
        assertFalse(control.deferReadAhead(1_749_999L, 1f))
        assertFalse(control.deferReadAhead(3_500_000L, 2f))
        assertTrue(control.deferReadAhead(5_000_000L, 2f))
        time += 300
        assertFalse(control.deferReadAhead(1_700_000L, 1f))
        time += 800
        assertTrue(control.deferReadAhead(1_400_000L, 1f))
        assertFalse(control.deferReadAhead(1_399_999L, 1f))
        time += 100
        assertFalse(control.deferReadAhead(5_000_000L, 1f))
        seek(0)
        assertFalse(control.deferReadAhead(2_000_000L, 1f))
        seek(900)
        assertFalse(control.deferReadAhead(2_000_000L, 1f))
        seek(900)
        assertTrue(control.deferReadAhead(2_000_000L, 1f))
        seek(900, direct = false)
        assertFalse(control.deferReadAhead(5_000_000L, 1f))
        seek(900)
        seek(900)
        assertFalse(control.deferReadAhead(2_000_000L, 1f))
    }

    @Test fun limitOnlySpeculativeReadsDuringBursts() {
        var time = 0L
        val control = SeekLoadControl { time }
        fun deferred(us: Long = 3_000_000, speed: Float = 1f) = control.deferReadAhead(us, speed)
        control.onGestureSeek(true)
        assertFalse(deferred())
        time += 900
        control.onGestureSeek(true)
        assertTrue(deferred())
        assertFalse(deferred(2_499_999))
        assertFalse(deferred(speed = 2f))
        assertTrue(deferred(5_000_000, 2f))
        time += 1_200
        assertFalse(deferred())
        time += 500
        control.onGestureSeek(true)
        assertFalse(deferred())
        control.onGestureSeek(true)
        assertTrue(deferred())
        control.onGestureSeek(false)
        assertFalse(deferred())
        control.onGestureSeek(true)
        assertFalse(deferred())
    }
}
