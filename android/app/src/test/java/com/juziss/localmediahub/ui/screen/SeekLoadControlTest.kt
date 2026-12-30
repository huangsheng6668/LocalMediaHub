package com.juziss.localmediahub.ui.screen

import androidx.media3.common.C
import androidx.media3.common.MediaItem
import androidx.media3.exoplayer.LoadControl
import androidx.media3.exoplayer.analytics.PlayerId
import androidx.media3.exoplayer.source.MediaSource
import androidx.media3.exoplayer.source.SinglePeriodTimeline
import okhttp3.OkHttpClient
import okhttp3.Request
import org.junit.Assert.assertEquals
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
        assertTrue(control.deferReadAhead(1_300_000L, 1f))
        assertFalse(control.deferReadAhead(1_299_999L, 1f))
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

    @Test fun regularCadenceAvoidsLateFetchButIrregularOrFastPlaybackKeepsPreviousHorizon() {
        var time = 0L
        val control = SeekLoadControl { time }
        control.onGestureSeek(true)
        time = 900
        control.onGestureSeek(true)
        time = 1_800
        control.onGestureSeek(true)
        time += 600
        assertTrue(control.deferReadAhead(1_600_000, 1f))
        assertFalse(control.deferReadAhead(1_599_999, 1f))
        assertFalse(control.deferReadAhead(3_799_999, 2f))
        time += 300
        assertTrue(control.deferReadAhead(1_300_000, 1f))
        assertFalse(control.deferReadAhead(1_299_999, 1f))
        time += 300
        assertFalse(control.deferReadAhead(3_000_000, 1f))
        control.onGestureSeek(true)
        time += 500
        control.onGestureSeek(true)
        time += 900
        control.onGestureSeek(true)
        time += 600
        assertFalse(control.deferReadAhead(1_749_999, 1f))
        assertTrue(control.deferReadAhead(1_750_000, 1f))
    }

    @Test fun lastCoveredPacketOnNinthSeekWithRecordedReleaseCadence() {
        // 1.6.8 six paired trials. Upper bound from complete samples at the
        // final 128 KiB load check before the first uncached byte. The model
        // drains at 1x after playing and grants no further cache or network.
        val coverage = listOf(2269, 2292, 1766, 2303, 1761, 2320)
        val playback = listOf(97, 93, 92, 93, 91, 106)
        val reopen = coverage.indices.map { i ->
            var time = 0L
            val control = SeekLoadControl { time }
            repeat(3) { time = it * 900L; control.onGestureSeek(true) }
            (0 until 900 step 10).firstOrNull { elapsed ->
                time = 1_800L + elapsed
                val available = coverage[i] - maxOf(0, elapsed - playback[i])
                !control.deferReadAhead(available * 1_000L, 1f)
            }
        }
        assertEquals(listOf(null, null, 110, null, 110, null), reopen)
    }

    @Test fun continueAnOpenResponseButDoNotCreateOneForTheSameCoverage() {
        var time = 0L
        val control = SeekLoadControl { time }
        repeat(3) { time = it * 900L; control.onGestureSeek(true) }
        // 47.4 s checkpoint, target near 45 s. A 1x player has consumed
        // ~530 ms since first playback at +70 ms. The response is open.
        time += 600
        assertTrue(control.deferReadAhead(1_870_000, 1f))
        val call = OkHttpClient().newCall(Request.Builder().url("http://localhost/").build())
        val response = control.transfer.opened(call)
        assertFalse(control.deferReadAhead(1_870_000, 1f))
        assertTrue(control.deferReadAhead(1_900_000, 1f))
        assertTrue(control.deferReadAhead(2_470_000, 1f)) // 48 s checkpoint
        control.transfer.closed(response)
        assertTrue(control.deferReadAhead(1_870_000, 1f))
        time += 600
        assertFalse(control.deferReadAhead(3_000_000, 1f))
    }

    @Test fun ninthReplayCanStayInMemoryAfterOneMoreSeventhCheckpoint() {
        // This batch's 1.6.9 positions. Compare 47.4 s to 48 s coverage,
        // 1x and 10 ms evaluations. Neither implies a real delivery time.
        val targets = listOf(45667, 45673, 45735, 45692, 45684, 45816)
        val plays = listOf(90, 85, 105, 84, 94, 93)
        fun resumes(pts: Int) = targets.indices.count { i ->
            var time = 0L
            val control = SeekLoadControl { time }
            repeat(3) { time = it * 900L; control.onGestureSeek(true) }
            (0 until 900 step 10).any { elapsed ->
                time = 1_800L + elapsed
                val ahead = pts - targets[i] - maxOf(0, elapsed - plays[i])
                !control.deferReadAhead(ahead * 1000L, 1f)
            }
        }
        assertEquals(6, resumes(47_400))
        assertEquals(0, resumes(48_000))
    }

    @Test fun requiresFreshSustainedGrowthAndNeverInfersThroughputFromOneBurst() {
        val burst = SeekBufferGrowth()
        assertFalse(burst.canStart(0, 0))
        assertFalse(burst.canStart(30, 0))
        assertFalse(burst.canStart(40, 100_000))
        assertFalse(burst.canStart(40, 160_000))
        assertFalse(burst.canStart(54, 180_000))
        val growth = SeekBufferGrowth()
        assertFalse(growth.canStart(0, 10_000))
        assertFalse(growth.canStart(10, 170_000))
        assertFalse(growth.canStart(32, 170_000))
        assertFalse(growth.canStart(33, 20_000)) // coverage regressed
        assertFalse(growth.canStart(65, 80_000))
        assertFalse(growth.canStart(104, 160_000)) // below twice real time
        assertFalse(growth.canStart(200, 200_000)) // expired
        assertFalse(growth.canStart(201, 0))
        assertFalse(growth.canStart(211, 100_000))
        assertFalse(growth.canStart(220, 165_000)) // too soon
        assertTrue(growth.canStart(232, 170_000))
    }

    @Test fun quickerStartOnlyForCurrentRepeatedExactSeekDuringHealthyPlayback() {
        var time = 12_000L
        val control = SeekLoadControl { time }
        val timeline = SinglePeriodTimeline(84_000_000L, true, false, false, null,
            MediaItem.fromUri("http://lan.test/api/v1/media/stream"))
        val id = MediaSource.MediaPeriodId(timeline.getUidOfPeriod(0))
        val player = PlayerId.UNSET
        control.onPrepared(player)
        fun checkStart(
            buffered: Long, at: Long = 44_000L, play: Boolean = true, stall: Boolean = false,
            speed: Float = 1f, last: Long = C.TIME_UNSET, live: Long = C.TIME_UNSET,
        ) = control.shouldStartPlayback(LoadControl.Parameters(
            player, timeline, id, at * 1_000, buffered, speed, play, stall, live, last,
        ))
        for (i in 0..2) {
            time = 12_000L + 900L * i
            control.onGestureSeek(true, 44_000L)
            time += 420
            assertFalse(checkStart(25_000))
            time += 20
            assertFalse(checkStart(91_000))
            time += 20
            assertFalse(checkStart(159_999))
            assertFalse(checkStart(160_000, at = 43_999L))
            assertFalse(checkStart(160_000, play = false))
            assertFalse(checkStart(160_000, speed = 2f))
            assertFalse(checkStart(160_000, stall = true))
            assertFalse(checkStart(160_000, live = 2_000_000))
            assertEquals(i == 2, checkStart(160_000))
            assertTrue(checkStart(250_000))
            assertFalse(checkStart(499_999, stall = true))
            assertTrue(checkStart(500_000, stall = true))
        }
        control.onGestureSeek(true, 44_000L)
        assertFalse(checkStart(190_000)) // no growth history carried across seeks
        time += 1_200
        assertFalse(checkStart(200_000))
        control.onGestureSeek(false)
        assertFalse(checkStart(200_000))

        // A new seek clears the timestamp in LoadControl.Parameters. The
        // 10 s cooldown must survive both a seek and a full default start.
        val stalledAt = time
        assertTrue(checkStart(510_000, stall = true, last = stalledAt))
        fun repeatBurst(end: Long): Boolean {
            for (i in 2 downTo 0) {
                time = end - i * 900
                control.onGestureSeek(true, 44_000L)
            }
            assertFalse(checkStart(5_000))
            time += 30
            assertFalse(checkStart(90_000))
            time += 30
            return checkStart(165_000)
        }
        assertFalse(repeatBurst(stalledAt + 4_000))
        assertTrue(repeatBurst(stalledAt + 10_000))
        control.onReleased(player)
    }
}
