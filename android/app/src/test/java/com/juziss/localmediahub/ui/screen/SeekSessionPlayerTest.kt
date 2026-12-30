package com.juziss.localmediahub.ui.screen

import android.os.Looper
import androidx.media3.common.Player
import androidx.media3.common.SimpleBasePlayer
import java.time.Duration
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf

@RunWith(RobolectricTestRunner::class)
class SeekSessionPlayerTest {
    private class Source : SimpleBasePlayer(Looper.getMainLooper()) {
        private var value = State.Builder()
            .setAvailableCommands(Player.Commands.Builder().addAllCommands().build())
            .setPlaylist(listOf(MediaItemData.Builder("video").setDurationUs(90_000_000L).build()))
            .setPlayWhenReady(true, Player.PLAY_WHEN_READY_CHANGE_REASON_USER_REQUEST)
            .setPlaybackState(Player.STATE_READY)
            .setContentPositionMs(1_000L)
            .build()

        override fun getState(): State = value

        fun change(target: Long? = null, state: Int = Player.STATE_BUFFERING, play: Boolean = true) {
            val next = value.buildUpon().clearPositionDiscontinuity()
                .setPlayWhenReady(play, Player.PLAY_WHEN_READY_CHANGE_REASON_USER_REQUEST)
                .setPlaybackState(state)
            if (target != null) next.setContentPositionMs(target)
                .setPositionDiscontinuity(Player.DISCONTINUITY_REASON_SEEK, target)
            value = next.build()
            invalidateState()
        }
    }

    private fun tick(ms: Long = 0) = shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(ms))

    @Test fun publishesLatestSeekOnceOutsideReleaseAndNeverDelaysThePlayer() {
        val player = Source()
        val session = SeekSessionPlayer(player)
        val seeks = mutableListOf<Long>()
        session.addListener(object : Player.Listener {
            override fun onPositionDiscontinuity(
                oldPosition: Player.PositionInfo, newPosition: Player.PositionInfo, reason: Int,
            ) {
                if (reason == Player.DISCONTINUITY_REASON_SEEK) seeks.add(newPosition.positionMs)
            }
        })
        assertTrue(session.isPlaying)
        session.beforeGesture(32_000)
        player.change(32_000)
        tick()
        assertEquals(32_000L, player.currentPosition)
        assertFalse(player.isPlaying)
        assertTrue(session.isPlaying)
        tick(16)
        assertEquals(Player.STATE_BUFFERING, session.playbackState)
        assertEquals(32_000L, session.currentPosition)
        assertEquals(listOf(32_000L), seeks)
        session.beforeGesture(50_000)
        player.change(50_000)
        tick()
        assertEquals(50_000L, session.currentPosition) // already buffering
        player.change(state = Player.STATE_READY)
        tick()
        assertTrue(session.isPlaying)
        session.beforeGesture(24_000)
        player.change(24_000)
        tick()
        player.change(state = Player.STATE_READY)
        tick()
        assertEquals(listOf(32_000L, 50_000L, 24_000L), seeks)
        tick(20)
        assertTrue(session.isPlaying)
        assertEquals(3, seeks.size)
    }

    @Test fun pauseDifferentTargetAndDisposalBypassPendingUpdate() {
        val player = Source()
        val session = SeekSessionPlayer(player)
        assertTrue(session.isPlaying)
        session.beforeGesture(21_000)
        player.change(21_000)
        tick()
        player.change(play = false)
        tick()
        assertFalse(session.playWhenReady)
        assertEquals(21_000L, session.currentPosition)
        player.change(state = Player.STATE_READY)
        tick()
        session.beforeGesture(45_000)
        player.change(12_000)
        tick()
        assertEquals(12_000L, session.currentPosition)
        player.change(state = Player.STATE_READY)
        tick()
        session.beforeGesture(16_000)
        player.change(16_000)
        tick()
        assertTrue(session.isPlaying)
        session.cancelPending()
        tick(30)
        assertTrue(session.isPlaying) // no stale runnable after disposal
    }
}
