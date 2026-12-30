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

    // The app thread publishes one immutable window to the playback thread.
    private data class Window(val releasedMs: Long, val gapMs: Long)
    @Volatile private var window: Window? = null

    // Both the renderer lifecycle and loading decisions run on the playback thread.
    internal var video: SeekRenderer? = null
    private var lastWake: Window? = null

    fun onGestureSeek(direct: Boolean) {
        val time = now()
        val gap = previousMs?.let { time - it }
        previousMs = if (direct) time else null
        val next = if (direct && gap != null && gap in 0L..1_500L) Window(time, gap) else null
        transfer.replayWindow = next
        window = next
        transfer.armColdSeek(direct && window == null)
    }

    internal fun deferReadAhead(bufferedUs: Long, speed: Float): Boolean {
        val current = window ?: return false
        val elapsed = now() - current.releasedMs
        if (elapsed !in 0L until WINDOW_MS) return false

        // Finish useful work on a live response. For short repeated drags
        // served from memory, limit speculative *new* requests. A pause in
        // loading never extends the deadline, nor relaxes the reserve.
        val replay = current.gapMs in 1L..1_000L && speed <= 1f && transfer.snapshot() == null
        val lookAhead = if (replay) {
            (current.gapMs.coerceAtLeast(750L) - elapsed).coerceIn(0L, 450L)
        } else WINDOW_MS - elapsed
        return bufferedUs >= (RESERVE_MS + lookAhead) * 1000L * speed.coerceAtLeast(1f)
    }

    override fun shouldContinueLoading(parameters: LoadControl.Parameters): Boolean {
        val current = window
        if (current != null && current !== lastWake && transfer.hitWindow === current &&
            parameters.playWhenReady && !parameters.rebuffering &&
            now() - current.releasedMs in 0L until WINDOW_MS
        ) {
            // Pre-roll samples can be available while bufferedDurationUs is
            // still zero. Only nudge a waiting renderer with a readable stream.
            val wakeup = video?.pendingWakeup()
            if (wakeup != null && transfer.replayWindow === current && transfer.hitWindow === current) {
                lastWake = current
                wakeup.onWakeup()
            }
        }
        return !deferReadAhead(parameters.bufferedDurationUs, parameters.playbackSpeed) &&
            super.shouldContinueLoading(parameters)
    }

    private companion object {
        const val WINDOW_MS = 1_200L
        const val RESERVE_MS = 1_300L
    }
}
