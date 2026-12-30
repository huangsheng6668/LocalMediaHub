package com.juziss.localmediahub.ui.screen

import android.os.SystemClock
import androidx.media3.common.C
import androidx.media3.exoplayer.DefaultLoadControl
import androidx.media3.exoplayer.LoadControl
import androidx.media3.exoplayer.upstream.DefaultAllocator

/**
 * Direct playback only. A single seek uses the ordinary forward target. During
 * repeated drags, defer speculative reads while we still have 2.5 seconds of
 * playable media. Buffer starvation always wins over the gesture hint.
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

    internal fun deferReadAhead(bufferedUs: Long, speed: Float): Boolean =
        bufferedUs >= 2_500_000L * speed.coerceAtLeast(1f) && now() < untilMs

    override fun shouldContinueLoading(parameters: LoadControl.Parameters): Boolean =
        !deferReadAhead(parameters.bufferedDurationUs, parameters.playbackSpeed) &&
            super.shouldContinueLoading(parameters)
}
