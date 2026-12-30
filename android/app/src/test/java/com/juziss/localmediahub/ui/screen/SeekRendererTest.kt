package com.juziss.localmediahub.ui.screen

import androidx.media3.common.C
import androidx.media3.common.Format
import androidx.media3.common.MediaItem
import androidx.media3.common.MimeTypes
import androidx.media3.common.util.ParsableByteArray
import androidx.media3.decoder.DecoderInputBuffer
import androidx.media3.exoplayer.FormatHolder
import androidx.media3.exoplayer.LoadControl
import androidx.media3.exoplayer.Renderer
import androidx.media3.exoplayer.analytics.PlayerId
import androidx.media3.exoplayer.source.MediaSource
import androidx.media3.exoplayer.source.SampleQueue
import androidx.media3.exoplayer.source.SampleStream
import androidx.media3.exoplayer.source.SinglePeriodTimeline
import androidx.media3.exoplayer.upstream.DefaultAllocator
import androidx.media3.extractor.TrackOutput
import com.juziss.localmediahub.performance.reportWorkload
import java.lang.reflect.Proxy
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

@RunWith(RobolectricTestRunner::class)
class SeekRendererTest {
    private var now = 0L
    private val control = SeekLoadControl { now }
    private val timeline = SinglePeriodTimeline(84_000_000L, true, false, false, null,
        MediaItem.fromUri("http://lan.test/api/v1/media/stream"))
    private val id = MediaSource.MediaPeriodId(timeline.getUidOfPeriod(0))
    private val queue = SampleQueue.createWithoutDrm(DefaultAllocator(true, C.DEFAULT_BUFFER_SEGMENT_SIZE))
    private val stream = object : SampleStream {
        override fun isReady() = queue.isReady(false)
        override fun maybeThrowError() = Unit
        override fun readData(holder: FormatHolder, buffer: DecoderInputBuffer, flags: Int): Int =
            error("A scheduling hint must never consume data")
        override fun skipData(positionUs: Long): Int = error("A scheduling hint must never skip data")
    }
    private var state = Renderer.STATE_ENABLED
    private var forwarded = 0
    private var wakeups = 0
    private val listener = object : Renderer.WakeupListener {
        override fun onSleep() = error("Unexpected sleep")
        override fun onWakeup() { wakeups++ }
    }

    private fun bind(): SeekRenderer {
        val delegate = Proxy.newProxyInstance(Renderer::class.java.classLoader,
            arrayOf(Renderer::class.java)) { _, method, _ ->
            when (method.name) {
                "getState" -> state
                "getStream" -> stream
                "handleMessage" -> { forwarded++; null }
                "stop", "disable", "reset", "release" -> null
                else -> error(method.name)
            }
        } as Renderer
        return SeekRenderer(delegate, control).apply {
            handleMessage(Renderer.MSG_SET_WAKEUP_LISTENER, listener)
        }
    }

    @Before fun prepare() {
        control.onPrepared(PlayerId.UNSET)
        bind()
    }

    @After fun release() {
        control.onReleased(PlayerId.UNSET)
        queue.release()
    }

    private fun load(playing: Boolean = true, stalled: Boolean = false) =
        control.shouldContinueLoading(LoadControl.Parameters(PlayerId.UNSET, timeline, id,
            59_650_000L, 0L, 1f, playing, stalled, C.TIME_UNSET, C.TIME_UNSET))

    private fun preroll() {
        queue.reset()
        queue.setStartTimeUs(59_650_000L)
        queue.format(Format.Builder().setSampleMimeType(MimeTypes.VIDEO_H264).build())
        val buffer = DecoderInputBuffer(DecoderInputBuffer.BUFFER_REPLACEMENT_MODE_NORMAL)
        assertEquals(C.RESULT_FORMAT_READ,
            queue.read(FormatHolder(), buffer, SampleStream.FLAG_REQUIRE_FORMAT, false))
        assertFalse(queue.isReady(false))
        queue.sampleData(ParsableByteArray(byteArrayOf(0)), 1, TrackOutput.SAMPLE_DATA_PART_MAIN)
        queue.sampleMetadata(58_000_000L, C.BUFFER_FLAG_KEY_FRAME, 1, 0, null)
        assertTrue(queue.isReady(false))
    }

    @Test fun waitForReadablePrerollAndWakeOnlyOncePerMatchingHit() {
        control.onGestureSeek(true)
        assertNull(control.transfer.replayWindow)
        now += 900
        control.onGestureSeek(true)
        control.transfer.hitWindow = control.transfer.replayWindow
        assertTrue(load())
        assertEquals(0, wakeups)
        preroll()
        load(playing = false)
        load(stalled = true)
        state = Renderer.STATE_STARTED
        load()
        state = Renderer.STATE_ENABLED
        assertEquals(0, wakeups)
        repeat(3) { assertTrue(load()) }
        assertEquals(1, wakeups)
        assertEquals(0, queue.readIndex)
        now += 900
        control.onGestureSeek(true)
        load() // previous open still publishing
        assertEquals(1, wakeups)
        control.transfer.hitWindow = control.transfer.replayWindow
        load()
        assertEquals(2, wakeups)
    }

    @Test fun ignoreMissExpiredOrSupersededWindowAndNonDirectPlayback() {
        preroll()
        control.onGestureSeek(true)
        now += 900
        control.onGestureSeek(true)
        load()
        control.transfer.hitWindow = control.transfer.replayWindow
        now += 1_200
        load()
        control.onGestureSeek(true)
        control.transfer.hitWindow = control.transfer.replayWindow
        control.transfer.replayWindow = Any()
        load()
        control.onGestureSeek(false)
        assertNull(control.transfer.replayWindow)
        load()
        assertEquals(0, wakeups)
    }

    @Test fun forwardMessagesAndKeepOnlyTheCurrentListenerThroughStop() {
        val first = checkNotNull(control.video)
        first.handleMessage(Renderer.MSG_SET_VIDEO_OUTPUT, null)
        assertEquals(2, forwarded)
        first.stop()
        assertSame(first, control.video)
        val second = bind()
        first.disable()
        assertSame(second, control.video)
        second.disable()
        assertNull(control.video)
        bind().reset()
        assertNull(control.video)
        bind().release()
        assertNull(control.video)
    }

    @Test fun secondSeekCheckpointPhaseSweep() {
        fun rows(name: String) = checkNotNull(javaClass.getResourceAsStream("/seek/$name.csv"))
            .bufferedReader().use { it.readLines().drop(1).map { row -> row.split(',') } }
        val gestures = rows("gestures").associateBy { it[0] to it[1] }
        val checkpoint = rows("checkpoints").first { it[0] == "58000" }
        val reads = rows("reads").filter { it[1] == "2" }
        assertEquals(42, reads.size)
        // Recorded up/open times only. Model the first checkpoint as an
        // immediate cache hit at open, sweeping unknown CPU cost + poll phase
        // across one 10 ms period. Existing earlier wakes can erase any gain.
        // No codec, actual Handler dispatch time or phone latency is measured.
        val poll = LongArray(10)
        val hinted = LongArray(10)
        val advanced = IntArray(10)
        for (read in reads) {
            val run = read[0]
            val second = gestures.getValue(run to "2")
            assertEquals(checkpoint[1], read[3])
            assertTrue(read[4].toInt() >= checkpoint[2].toInt())
            assertTrue(checkpoint[3].toLong() < second[6].toLong() * 1_000)
            now = gestures.getValue(run to "1")[3].toLong()
            control.onGestureSeek(false)
            control.onGestureSeek(true)
            val up = second[3].toLong()
            now = up
            control.onGestureSeek(true)
            now = read[2].toLong()
            assertTrue(now >= up)
            preroll()
            control.transfer.hitWindow = control.transfer.replayWindow
            val before = wakeups
            repeat(3) { load() }
            val sent = wakeups - before
            assertEquals(1, sent)
            for (phase in poll.indices) {
                val wait = (10L - (now - up + phase) % 10L) % 10L
                val next = if (sent > 0) minOf(wait, 1L) else wait
                poll[phase] += wait
                hinted[phase] += next
                if (next < wait) advanced[phase]++
            }
        }
        reportWorkload("seek-wakeup", "samples" to reads.size, "periodMs" to 10,
            "modeledDispatchMs" to 1, "wakeups" to wakeups,
            "pollWaitSumMsByPhase" to poll, "hintWaitSumMsByPhase" to hinted,
            "advancedByPhase" to advanced)
    }
}
