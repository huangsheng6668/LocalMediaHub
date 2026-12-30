package com.juziss.localmediahub.ui.screen

import android.os.Handler
import android.os.Looper
import androidx.media3.common.Player
import androidx.media3.common.SimpleBasePlayer
import com.google.common.util.concurrent.Futures
import com.juziss.localmediahub.ui.component.SeekState
import java.lang.reflect.Proxy
import java.time.Duration
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlin.concurrent.thread
import okhttp3.OkHttpClient
import okhttp3.Request
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf

@RunWith(RobolectricTestRunner::class)
class GestureSeekControllerTest {
    private val looper = Looper.getMainLooper()
    private var now = 0L
    private val control = SeekLoadControl { now }
    private val preview = SeekState(isSeeking = true, offsetMs = 16_000, basePositionMs = 43_620)
    private val release = preview.copy(isSeeking = false)

    @Test fun archivedDragsCommitOnceFromTheOriginalPress() {
        val rows = checkNotNull(javaClass.getResourceAsStream("/seek/gestures.csv"))
            .bufferedReader().use { it.readLines().drop(1) }
        var position = 0L
        val targets = mutableListOf<Long>()
        val player = Proxy.newProxyInstance(Player::class.java.classLoader, arrayOf(Player::class.java)) { _, method, args ->
            when (method.name) {
                "getDuration" -> 84_000L
                "getCurrentPosition" -> position
                "seekTo" -> targets.add(args!![0] as Long)
                else -> error(method.name)
            }
        } as Player
        val seeks = GestureSeekController(player, null, control, looper) { true }
        for ((index, row) in rows.withIndex()) {
            val fields = row.split(',')
            val step = fields[1].toInt()
            if (step == 1) seeks.reset()
            position = fields[4].toLong()
            val offset = if (step % 2 == 0) 16_000L else -16_000L
            val drag = SeekState(true, offset, position)
            seeks.onGesture(drag.copy(offsetMs = offset / 2))
            seeks.onGesture(drag)
            // The oldest traces have positions only.
            now = fields[3].toLongOrNull() ?: fields[2].toLong()
            val release = drag.copy(isSeeking = false)
            seeks.onGesture(release)
            seeks.onGesture(release)
            assertEquals(index + 1, targets.size)
            assertEquals(position + offset, targets.last())
            assertTrue(kotlin.math.abs(targets.last() - fields[6].toLong()) <= 100L)
        }
        assertEquals(600, targets.size)
    }

    @Test fun movesCancelAndDuplicateReleaseNeverConsultThePlayer() {
        val calls = mutableListOf<String>()
        val player = Proxy.newProxyInstance(Player::class.java.classLoader, arrayOf(Player::class.java)) { _, method, args ->
            calls += method.name
            when (method.name) {
                "getDuration" -> 58_500L
                "getCurrentPosition" -> 44_000L
                "seekTo" -> assertEquals(58_500L, args!![0])
                else -> error(method.name)
            }
        } as Player
        val seeks = GestureSeekController(player, null, control, looper) { true }
        repeat(100) { seeks.onGesture(preview.copy(offsetMs = it * 100L)) }
        seeks.onGesture(SeekState())
        seeks.onGesture(release)
        seeks.onGesture(preview)
        seeks.onGesture(release.copy(offsetMs = 0))
        assertTrue(calls.isEmpty())
        seeks.onGesture(preview)
        seeks.onGesture(release)
        seeks.onGesture(release)
        assertEquals(listOf("getDuration", "getCurrentPosition", "seekTo"), calls)
        seeks.onGesture(preview)
        seeks.onGesture(release.copy(offsetMs = 380))
        assertEquals(1, calls.count { it == "seekTo" })
    }

    private class Source : SimpleBasePlayer(Looper.getMainLooper()) {
        private var value = State.Builder()
            .setAvailableCommands(Player.Commands.Builder().addAllCommands().build())
            .setPlaylist(listOf(MediaItemData.Builder("video").setDurationUs(84_000_000L).build()))
            .setPlayWhenReady(true, Player.PLAY_WHEN_READY_CHANGE_REASON_USER_REQUEST)
            .setPlaybackState(Player.STATE_READY)
            .setContentPositionMs(1_000L)
            .build()

        var onSeek: () -> Unit = {}
        override fun getState() = value
        override fun handleSeek(mediaItemIndex: Int, positionMs: Long, seekCommand: Int) =
            Futures.immediateVoidFuture().also {
                onSeek()
                value = value.buildUpon().setPlaybackState(Player.STATE_BUFFERING)
                    .setContentPositionMs(positionMs)
                    .setPositionDiscontinuity(Player.DISCONTINUITY_REASON_SEEK, positionMs)
                    .build()
            }
    }

    @Test fun directReleaseUpdatesPlayerBeforeSessionAndWakesOnlyAfterTheQueuedSeek() {
        val player = Source()
        val session = SeekSessionPlayer(player)
        val seeks = GestureSeekController(player, session, control, looper) { true }
        assertTrue(session.isPlaying)
        val call = OkHttpClient().newCall(Request.Builder().url("http://localhost/").build())
        val opened = CountDownLatch(1)
        val gate = Any()
        val owner: Thread
        synchronized(gate) {
            owner = thread {
                control.transfer.opened(call)
                opened.countDown()
                synchronized(gate) {} // Hold the interrupted flag until the playback queue drains.
            }
            assertTrue(opened.await(3, TimeUnit.SECONDS))
            player.onSeek = { Handler(looper).post { owner.interrupt() } }
            seeks.onGesture(preview)
            seeks.onGesture(release)
            assertEquals(59_620L, player.currentPosition)
            assertFalse(player.isPlaying)
            assertFalse(call.isCanceled())
            shadowOf(looper).idle()
            assertTrue(call.isCanceled())
            assertTrue(session.isPlaying)
            shadowOf(looper).idleFor(Duration.ofMillis(16))
            assertEquals(59_620L, session.currentPosition)
        }
        owner.join(1_000L)
    }

    @Test fun onlyConsecutiveDirectReleasesKeepTheLoadWindow() {
        val player = Source()
        var direct = true
        val seeks = GestureSeekController(player, null, control, looper) { direct }
        player.onSeek = { seeks.onDiscontinuity(Player.DISCONTINUITY_REASON_SEEK) }
        fun drag(offset: Long) {
            now += 900L
            seeks.onGesture(preview.copy(offsetMs = offset))
            seeks.onGesture(release.copy(offsetMs = offset))
        }
        fun deferred() = control.deferReadAhead(3_000_000L, 1f)
        drag(16_000)
        drag(-16_000)
        assertTrue(deferred())
        seeks.seekBy(-10_000)
        assertEquals(17_620L, player.currentPosition)
        assertFalse(deferred())
        drag(16_000)
        assertFalse(deferred())
        drag(-16_000)
        assertTrue(deferred())
        seeks.onDiscontinuity(Player.DISCONTINUITY_REASON_SEEK)
        assertFalse(deferred())
        drag(16_000)
        drag(-16_000)
        direct = false
        drag(16_000)
        assertFalse(deferred())
        seeks.onGesture(preview)
        seeks.reset()
        seeks.onGesture(preview.copy(offsetMs = -16_000))
        seeks.onGesture(release.copy(offsetMs = -16_000))
        assertEquals(59_620L, player.currentPosition)
        seeks.seekBy(40_000L)
        assertEquals(84_000L, player.currentPosition)
        seeks.seekTo(0)
        assertEquals(0L, player.currentPosition)
    }
}
