package com.juziss.localmediahub.ui.screen

import android.os.SystemClock
import androidx.media3.common.C
import androidx.media3.exoplayer.DefaultLoadControl
import androidx.media3.exoplayer.LoadControl
import androidx.media3.exoplayer.upstream.DefaultAllocator

/**
 * Direct playback only. A single seek uses the ordinary forward target. During
 * repeated drags, defer speculative reads while there is a safe reserve.
 * Media3 rechecks coverage as the buffer drains, even while reads are paused.
 */
internal class SeekLoadControl(
    private val now: () -> Long = SystemClock::elapsedRealtime,
) : DefaultLoadControl(
    DefaultAllocator(true, C.DEFAULT_BUFFER_SEGMENT_SIZE),
    // Media3 takes the streaming and local value of each setting in pairs.
    10_000, 10_000,  // minBufferMs
    45_000, 45_000,  // maxBufferMs
    250, 250,        // bufferForPlaybackMs
    500, 500,        // bufferForPlaybackAfterRebufferMs
    DEFAULT_TARGET_BUFFER_BYTES, true, true,
    15_000, true,    // retain the back buffer from a keyframe
    emptyMap(),
) {
    val transfer = DirectTransfer()
    private var previousMs: Long? = null
    private var previousGapMs = Long.MAX_VALUE

    // Issued on the app thread. Growth samples belong exclusively to Media3's
    // playback thread and are discarded with the window on every new seek.
    private class Window(val untilMs: Long, val sustained: Boolean, val cadenceMs: Long, val targetMs: Long) {
        val growth = SeekBufferGrowth()
    }
    @Volatile private var window: Window? = null

    // Called on the player application thread before an exact seek.
    fun onGestureSeek(direct: Boolean, targetMs: Long = C.TIME_UNSET) {
        val time = now()
        val previous = previousMs
        previousMs = if (direct) time else null
        val gap = if (direct && previous != null) time - previous else Long.MAX_VALUE
        val sustained = gap in 1..1_000L && previousGapMs in 1..1_000L
        // Predict only from two similar gaps. Keep the full horizon for
        // irregular scrubbing and never extrapolate an extremely short gap.
        val cadence = if (sustained && kotlin.math.abs(gap - previousGapMs) <= 100) {
            maxOf(750L, gap, previousGapMs)
        } else 1_200L
        window = if (gap in 0..1_500L) Window(time + 1_200, sustained, cadence, targetMs) else null
        previousGapMs = gap
    }

    internal fun deferReadAhead(bufferedUs: Long, speed: Float): Boolean {
        val current = window ?: return false
        val remainingMs = current.untilMs - now()
        if (remainingMs !in 1L..1_200L) return false
        // Avoid starting a late request just before the predicted release.
        // If the user stops dragging we still check the 1.3 s floor on every
        // call, and hand control back to Media3 at the original deadline.
        // Use the full remaining horizon for a long response already in
        // progress during regular drags. Stopping at a shorter checkpoint
        // can abandon in-flight bytes, then fetch them again on a return.
        // Pure replay still uses the short budget to avoid opening a suffix.
        val filling = current.cadenceMs < 1_200L && speed == 1f && transfer.snapshot() != null
        val lookAheadMs = if (current.sustained && speed <= 1f && !filling) {
            (current.cadenceMs - (1_200L - remainingMs)).coerceIn(0L, 450L)
        } else remainingMs
        return bufferedUs >= (1_300L + lookAheadMs) * 1_000L * speed.coerceAtLeast(1f)
    }

    // Media3 clears lastRebufferRealtimeMs on a new seek. Remember actual
    // stalls across windows on the playback thread, including fast recoveries.
    private var lastStallMs = C.TIME_UNSET

    private fun observeStall(parameters: LoadControl.Parameters) {
        if (parameters.lastRebufferRealtimeMs != C.TIME_UNSET) {
            lastStallMs = parameters.lastRebufferRealtimeMs
        }
    }

    override fun shouldStartPlayback(parameters: LoadControl.Parameters): Boolean {
        observeStall(parameters)
        if (super.shouldStartPlayback(parameters)) return true
        val current = window ?: return false
        if (!current.sustained || current.targetMs < 0) return false
        val time = now()
        if (current.untilMs - time !in 1L..1_200L ||
            parameters.playbackPositionUs / 1_000 != current.targetMs ||
            parameters.rebuffering || !parameters.playWhenReady || parameters.playbackSpeed != 1f ||
            parameters.targetLiveOffsetUs != C.TIME_UNSET ||
            (lastStallMs != C.TIME_UNSET && time - lastStallMs < 10_000L)
        ) return false
        return current.growth.canStart(time, parameters.bufferedDurationUs)
    }

    override fun shouldContinueLoading(parameters: LoadControl.Parameters): Boolean {
        observeStall(parameters)
        return !deferReadAhead(parameters.bufferedDurationUs, parameters.playbackSpeed) &&
            super.shouldContinueLoading(parameters)
    }
}

/**
 * One exact, repeated VOD seek. Only shorten the last part of a cold wait
 * after observing two separate increases in playable coverage. A large
 * initial cache hit, a flat buffer or one burst cannot establish a trend.
 */
internal class SeekBufferGrowth {
    private var startMs = 0L
    private var startUs = -1L
    private var previousUs = -1L
    private var firstIncreaseMs = -1L

    fun canStart(nowMs: Long, bufferedUs: Long): Boolean {
        val elapsed = nowMs - startMs
        if (startUs < 0 || elapsed !in 0L..120L || bufferedUs < previousUs) {
            startMs = nowMs
            startUs = bufferedUs
            previousUs = bufferedUs
            firstIncreaseMs = -1L
            return false
        }
        if (bufferedUs <= previousUs) return false
        previousUs = bufferedUs
        if (firstIncreaseMs < 0) firstIncreaseMs = nowMs
        return nowMs - firstIncreaseMs >= 15 && elapsed >= 30 && bufferedUs >= 160_000L &&
            bufferedUs - startUs >= elapsed * 2_000L
    }
}
