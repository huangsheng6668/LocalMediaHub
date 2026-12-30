package com.juziss.localmediahub.ui.screen

import android.os.Handler
import androidx.media3.common.ForwardingSimpleBasePlayer
import androidx.media3.common.Player

/**
 * Only the system media session observes this player. The view, gestures,
 * PiP and progress listener see the real player's synchronous seek.
 *
 * Publishing a playing -> buffering seek produces several synchronous
 * legacy session updates. Give the release UI one turn to draw first.
 * Never queue individual callbacks: invalidate once from the latest state.
 */
internal class SeekSessionPlayer(source: Player) : ForwardingSimpleBasePlayer(source) {
    private val handler = Handler(source.applicationLooper)
    private var published: State? = null
    private var pendingTarget: Long? = null
    private val publish = Runnable {
        pendingTarget = null
        invalidateState()
    }

    fun beforeGesture(targetMs: Long) {
        cancelPending()
        if (player.isPlaying && published?.playbackState == Player.STATE_READY) {
            pendingTarget = targetMs
            handler.postDelayed(publish, 16)
        }
    }

    fun cancelPending() {
        if (pendingTarget != null) {
            pendingTarget = null
            handler.removeCallbacks(publish)
        }
    }

    override fun getState(): State {
        val target = pendingTarget
        val old = published
        if (target != null && old != null && player.playbackState == Player.STATE_BUFFERING &&
            player.playWhenReady && player.playerError == null && player.currentPosition == target &&
            player.playbackSuppressionReason == Player.PLAYBACK_SUPPRESSION_REASON_NONE &&
            player.currentTimeline == old.timeline
        ) {
            // Don't consume the pending seek from super until publication.
            // Don't announce a one-shot flag from the previous snapshot twice.
            if (!old.hasPositionDiscontinuity && !old.newlyRenderedFirstFrame) return old
            return old.buildUpon().clearPositionDiscontinuity().setNewlyRenderedFirstFrame(false)
                .build().also { published = it }
        }
        cancelPending()
        return super.getState().also { published = it }
    }
}
