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
    private var previousMs: Long? = null
    private var previousWasRapid = false
    private class Window(val untilMs: Long, val sustained: Boolean)
    @Volatile private var window: Window? = null

    // Called on the player application thread before an exact seek.
    fun onGestureSeek(direct: Boolean) {
        val time = now()
        val previous = previousMs
        previousMs = if (direct) time else null
        val gap = if (direct && previous != null) time - previous else Long.MAX_VALUE
        val rapid = gap in 1..1_000L
        window = if (gap in 0..1_500L) Window(time + 1_200, rapid && previousWasRapid) else null
        previousWasRapid = rapid
    }

    internal fun deferReadAhead(bufferedUs: Long, speed: Float): Boolean {
        val current = window ?: return false
        val remainingMs = current.untilMs - now()
        if (remainingMs !in 1L..1_200L) return false
        // After two short gaps, check a rolling horizon rather than
        // demanding the entire 1.2 s up front. Keep the 1.3 s reserve
        // and the original policy at faster playback speeds.
        val lookAheadMs = if (current.sustained && speed <= 1f) minOf(450L, remainingMs) else remainingMs
        return bufferedUs >= (1_300L + lookAheadMs) * 1_000L * speed.coerceAtLeast(1f)
    }

    override fun shouldContinueLoading(parameters: LoadControl.Parameters): Boolean =
        !deferReadAhead(parameters.bufferedDurationUs, parameters.playbackSpeed) &&
            super.shouldContinueLoading(parameters)
}
