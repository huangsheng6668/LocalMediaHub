package com.juziss.localmediahub.ui.screen

import android.os.Handler
import android.os.Looper
import androidx.media3.common.Player
import com.juziss.localmediahub.ui.component.SeekState

/** One per player. The application thread owns gestures and synchronous seeks. */
internal class GestureSeekController(
    private val player: Player,
    private val session: SeekSessionPlayer?,
    private val loadControl: SeekLoadControl,
    playbackLooper: Looper,
    private val isDirect: () -> Boolean,
) {
    private val playbackHandler = Handler(playbackLooper)
    private enum class Drag { IDLE, PREVIEW, CANCELLED }
    private var drag = Drag.IDLE
    private var submitting = false

    fun onGesture(state: SeekState) {
        if (state.isSeeking) {
            if (drag != Drag.CANCELLED) drag = Drag.PREVIEW
            return
        }
        val released = drag == Drag.PREVIEW
        drag = Drag.IDLE
        if (!released) return
        // ACTION_CANCEL delivers an empty state. A drag back to its origin
        // must also preserve any progress made since ACTION_DOWN.
        if (state.offsetMs == 0L) return
        val target = state.seekTarget(player.duration)
        if (target != player.currentPosition) submit(target, isDirect())
    }

    fun seekBy(deltaMs: Long) {
        val step = SeekState(offsetMs = deltaMs, basePositionMs = player.currentPosition)
        seekTo(step.seekTarget(player.duration))
    }

    fun seekTo(positionMs: Long) = submit(positionMs, directGesture = false)

    fun reset() {
        // A later MOVE still uses the original ACTION_DOWN position.
        // Ignore the rest of this gesture after a source change or external seek.
        if (drag == Drag.PREVIEW) drag = Drag.CANCELLED
        session?.cancelPending()
        loadControl.onGestureSeek(false)
    }

    // Media3 reports our own seek synchronously, inside player.seekTo().
    // Native controls and the media session can also seek independently.
    fun onDiscontinuity(reason: Int) {
        if (!submitting && reason == Player.DISCONTINUITY_REASON_SEEK) reset()
    }

    private fun submit(target: Long, directGesture: Boolean) {
        val transfer = loadControl.transfer
        val previous = if (directGesture) transfer.snapshot() else null
        if (directGesture) {
            session?.beforeGesture(target)
            loadControl.onGestureSeek(true)
        } else {
            reset()
        }
        submitting = true
        try {
            player.seekTo(target)
        } finally {
            submitting = false
        }
        // Run behind the internal seek on the playback thread. A buffered
        // seek may leave its loader running, or a new response may own it.
        if (previous != null) playbackHandler.post { transfer.cancelInterrupted(previous) }
    }
}
