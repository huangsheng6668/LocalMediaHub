// Added only to isolated test APKs by build.sh. No exported entry in the app.
package com.juziss.localmediahub

import android.app.Activity
import android.content.Context
import android.content.ContextWrapper
import android.os.*
import android.view.*
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.exoplayer.ExoPlayer
import com.juziss.localmediahub.data.MediaFile
import org.json.JSONArray
import org.json.JSONObject
import java.io.File

class BenchActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val file = MediaFile("movie.mp4", "/movie.mp4", "movie.mp4", 0L, "v1", "video", "mp4")
        startActivity(VideoPlayerIntentBuilder.build(this, file,
            "http://127.0.0.1:19765/api/v1/media/stream?path=movie.mp4", 0L, false))
        finish()
    }
}

// Measure the production video Activity. UI frame deadlines are independent
// of decoded video buffers, which are presented on a separate surface.
@androidx.media3.common.util.UnstableApi
object BenchProbe {
    private const val recovery = false
    private const val diagnostics = false
    @Volatile private var epoch = 0L
    private val badgeDraws = ArrayList<Long>()
    private var badgeVisible = false
    private val reads = ArrayList<JSONArray>()
    private val ranges = ArrayList<JSONArray>()
    private val earlyStarts = ArrayList<JSONArray>()

    // Playback-thread probes, enabled only in the two r6-tail APKs. Record
    // changes, not every 10 ms poll. Keep the extra work and output bounded.
    private val starts = ArrayList<LongArray>()
    private val loads = ArrayList<LongArray>()

    fun startCheck(targetMs: Long, positionUs: Long, bufferedUs: Long) {
        if (targetMs < 0 || positionUs < 0 || bufferedUs < 0) return
        synchronized(starts) {
            val last = starts.lastOrNull()
            if (starts.size < 256 && (last == null || last[1] != targetMs || last[3] != bufferedUs)) {
                starts.add(longArrayOf(SystemClock.elapsedRealtime() - epoch, targetMs, positionUs, bufferedUs))
            }
        }
    }

    fun loadCheck(targetMs: Long, bufferedUs: Long, defer: Boolean) {
        if (targetMs < 0 || bufferedUs < 0) return
        val paused = if (defer) 1L else 0L
        synchronized(loads) {
            val last = loads.lastOrNull()
            if (loads.size < 256 && (last == null || last[1] != targetMs || last[3] != paused)) {
                loads.add(longArrayOf(SystemClock.elapsedRealtime() - epoch, targetMs, bufferedUs, paused))
            }
        }
    }

    // Called on the playback thread only if the conditional start was granted.
    fun earlyStart(targetMs: Long, bufferedUs: Long) {
        val row = JSONArray().put(SystemClock.elapsedRealtime() - epoch).put(targetMs).put(bufferedUs)
        synchronized(earlyStarts) { earlyStarts.add(row) }
    }

    // Isolated APK only. Codes: 0 lookup, positive HTTP status, -1 interruption,
    // -2 other I/O, -3 and -4 mark upstream close. No URL, headers, or exception message is retained.
    fun range(first: Long, cached: Int, code: Int) {
        val row = JSONArray().put(SystemClock.elapsedRealtime() - epoch).put(first)
            .put(cached).put(code).put(if (Thread.currentThread().isInterrupted) 1 else 0)
        synchronized(ranges) { ranges.add(row) }
    }

    fun badge(visible: Boolean) {
        if (visible && !badgeVisible) badgeDraws.add(SystemClock.elapsedRealtime() - epoch)
        badgeVisible = visible
    }

    // Record once per closed validated interval, never on the read hot path.
    fun closed(opened: Long, first: Long, upstream: Long, end: Long) {
        val split = if (upstream < 0) end else upstream
        val row = JSONArray().put(opened - epoch).put(first).put(end - split).put(split - first)
        synchronized(reads) { reads.add(row) }
    }

    fun install(context: Context, player: ExoPlayer) {
        var host = context
        while (host is ContextWrapper && host !is Activity) host = host.baseContext
        val activity = host as Activity
        val window = activity.window
        window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        val view = window.decorView
        val worker = HandlerThread("lmh-frame-probe").apply { start() }
        val background = Handler(worker.looper)
        val main = Handler(Looper.getMainLooper())
        val start = SystemClock.elapsedRealtime()
        epoch = start
        badgeVisible = false
        badgeDraws.clear()
        synchronized(reads) { reads.clear() }
        synchronized(ranges) { ranges.clear() }
        synchronized(earlyStarts) { earlyStarts.clear() }
        synchronized(starts) { starts.clear() }
        synchronized(loads) { loads.clear() }
        fun elapsed() = SystemClock.elapsedRealtime() - start
        val events = JSONArray()
        val frames = JSONArray()
        val stages = JSONArray()
        val pipeline = JSONArray()
        val dragHz = JSONArray()
        var missing = 0
        val handler = Window.OnFrameMetricsAvailableListener { _, metrics, lost ->
            missing += lost
            val total = metrics.getMetric(FrameMetrics.TOTAL_DURATION)
            val deadline = if (Build.VERSION.SDK_INT >= 31) metrics.getMetric(FrameMetrics.DEADLINE) else -1L
            if (total > 0L) {
                frames.put(JSONArray().put(elapsed()).put(total).put(deadline))
                // Parallel array preserves the original three-column frame schema.
                // Only collected on the frame worker. Durations may overlap.
                pipeline.put(JSONArray()
                    .put(metrics.getMetric(FrameMetrics.INPUT_HANDLING_DURATION))
                    .put(metrics.getMetric(FrameMetrics.ANIMATION_DURATION))
                    .put(metrics.getMetric(FrameMetrics.UNKNOWN_DELAY_DURATION))
                    .put(metrics.getMetric(FrameMetrics.COMMAND_ISSUE_DURATION))
                    .put(metrics.getMetric(FrameMetrics.SWAP_BUFFERS_DURATION)))
                stages.put(JSONArray()
                    .put(metrics.getMetric(FrameMetrics.LAYOUT_MEASURE_DURATION))
                    .put(metrics.getMetric(FrameMetrics.DRAW_DURATION))
                    .put(metrics.getMetric(FrameMetrics.SYNC_DURATION))
                    .put(if (Build.VERSION.SDK_INT >= 31) metrics.getMetric(FrameMetrics.GPU_DURATION) else -1L))
            }
        }
        window.addOnFrameMetricsAvailableListener(handler, background)
        fun record(kind: String, expected: Long? = null) {
            val entry = JSONArray().put(elapsed()).put(kind).put(player.currentPosition)
            if (expected != null) entry.put(expected)
            events.put(entry)
        }
        val listener = object : Player.Listener {
            override fun onPositionDiscontinuity(oldPosition: Player.PositionInfo,
                newPosition: Player.PositionInfo, reason: Int) {
                if (reason == Player.DISCONTINUITY_REASON_SEEK) record("seek-applied")
            }
            override fun onRenderedFirstFrame() = record("frame")
            override fun onIsPlayingChanged(isPlaying: Boolean) = record(if (isPlaying) "playing" else "stopped")
            override fun onPlaybackStateChanged(playbackState: Int) = record("state-$playbackState")
            override fun onPlayerError(error: PlaybackException) = record("error-" + error.errorCode)
        }
        player.addListener(listener)
        // Exercise only our own window. No device-wide input or system settings.
        fun drag(index: Int) {
            if (!view.hasWindowFocus()) return
            // Fixed distance across screen sizes, alternate to stay away
            // from the end of the clip even on tablets.
            dragHz.put(view.display?.refreshRate?.toDouble() ?: 0.0)
            val delta = view.resources.displayMetrics.density * (if (index % 2 == 0) -42f else 42f)
            val down = SystemClock.uptimeMillis()
            var base: Long? = null
            for (i in 0..30) main.postDelayed({
                if (activity.isFinishing || activity.isDestroyed || !view.hasWindowFocus()) return@postDelayed
                val action = when (i) {
                    0 -> MotionEvent.ACTION_DOWN
                    30 -> MotionEvent.ACTION_UP
                    else -> MotionEvent.ACTION_MOVE
                }
                val event = MotionEvent.obtain(down, SystemClock.uptimeMillis(), action,
                    view.width * 0.5f + delta * i / 30f, view.height * 0.5f, 0)
                if (i == 0) {
                    record("drag")
                    base = player.currentPosition
                }
                // Last MOVE travels 42 * 29/30 dp. The gesture contract is
                // one second per 2.5 dp, truncated towards zero. Time from
                // dispatch, so coalescing waits are included on both builds.
                if (i == 30) base?.let {
                    val target = it + if (delta < 0) -16_000L else 16_000L
                    record("drag-up", target.coerceIn(0L, 84_000L))
                }
                try { view.dispatchTouchEvent(event) } finally { event.recycle() }
                if (i == 30) record("drag-return")
            }, i * 16L)
        }
        main.postDelayed({
            if (!activity.isDestroyed && !activity.isFinishing) {
                record("seek")
                player.seekTo(48000)
            }
        }, 6000L)
        for (i in 0..9) main.postDelayed({ if (!activity.isDestroyed) drag(i) }, 18000L + 900L * i)
        main.postDelayed({
            if (activity.isDestroyed || activity.isFinishing) return@postDelayed
            record("end")
            player.removeListener(listener)
            window.removeOnFrameMetricsAvailableListener(handler)
            val counters = player.videoDecoderCounters
            counters?.ensureUpdated()
            val result = JSONObject().put("events", events).put("refreshHz", view.display?.refreshRate?.toDouble())
                .put("rendered", counters?.renderedOutputBufferCount).put("dropped", counters?.droppedBufferCount)
                .put("dragHz", dragHz)
                .put("api", Build.VERSION.SDK_INT).put("package", context.packageName)
            if (recovery) {
                result.put("badgeDrawMS", JSONArray(badgeDraws))
                    .put("sourceReads", synchronized(reads) { JSONArray(reads) })
            }
            if (diagnostics) result.put("rangeEvents", synchronized(ranges) { JSONArray(ranges) })
            result.put("earlyStarts", synchronized(earlyStarts) { JSONArray(earlyStarts) })
            val startChecks = synchronized(starts) { starts.toList() }
            val loadChecks = synchronized(loads) { loads.toList() }
            background.post {
                if (startChecks.isNotEmpty()) result.put("startChecks", JSONArray(startChecks))
                if (loadChecks.isNotEmpty()) result.put("loadChecks", JSONArray(loadChecks))
                val output = File(activity.filesDir, "frames.json")
                val temp = File(activity.filesDir, "frames.tmp")
                temp.writeText(result.put("frames", frames).put("frameStages", stages)
                    .put("framePipeline", pipeline).put("missing", missing).toString())
                temp.renameTo(output)
                worker.quitSafely()
            }
        }, 29000L)
    }
}
