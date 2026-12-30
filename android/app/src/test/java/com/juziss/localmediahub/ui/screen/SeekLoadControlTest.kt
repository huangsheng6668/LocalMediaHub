package com.juziss.localmediahub.ui.screen

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

@RunWith(RobolectricTestRunner::class)
class SeekLoadControlTest {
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
