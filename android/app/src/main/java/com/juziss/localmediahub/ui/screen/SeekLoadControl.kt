package com.juziss.localmediahub.ui.screen

import android.os.SystemClock
import androidx.media3.common.C
import androidx.media3.exoplayer.DefaultLoadControl
import androidx.media3.exoplayer.LoadControl
import androidx.media3.exoplayer.upstream.DefaultAllocator

/**
 * Direct playback only. A single seek uses the ordinary forward target. During
 * repeated drags, defer speculative reads only if we can play through the
 * remaining pause with a reserve for the next network read.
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
    @Volatile private var untilMs = 0L

    // Called on the player application thread before an exact seek.
    fun onGestureSeek(direct: Boolean) {
        val time = now()
        val previous = previousMs
        previousMs = if (direct) time else null
        untilMs = if (direct && previous != null && time - previous <= 1_500) time + 1_200 else 0L
    }

    internal fun deferReadAhead(bufferedUs: Long, speed: Float): Boolean {
        val until = untilMs
        if (until == 0L) return false
        val remainingMs = until - now()
        if (remainingMs !in 1L..1_200L) return false
        // At release the requirement is still 2.5 s. Charging the full 1.2 s
        // again at every check would reopen a suffix just before the next seek.
        return bufferedUs >= (1_300L + remainingMs) * 1_000L * speed.coerceAtLeast(1f)
    }

    override fun shouldContinueLoading(parameters: LoadControl.Parameters): Boolean =
        !deferReadAhead(parameters.bufferedDurationUs, parameters.playbackSpeed) &&
            super.shouldContinueLoading(parameters)
}
