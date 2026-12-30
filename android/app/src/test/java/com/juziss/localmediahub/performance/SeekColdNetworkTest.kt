package com.juziss.localmediahub.performance

import androidx.media3.datasource.DataSource
import androidx.media3.datasource.DataSpec
import androidx.media3.datasource.TransferListener
import com.juziss.localmediahub.ui.screen.PlaybackLink
import com.juziss.localmediahub.ui.screen.SeekLoadControl
import com.juziss.localmediahub.ui.screen.playbackDataSourceFactory
import java.io.File
import java.security.MessageDigest
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import okhttp3.Call
import okhttp3.EventListener
import okhttp3.OkHttpClient
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import okio.Buffer
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

/** Time verified packet bytes on loopback, without simulating a decoder or a rendered frame. */
@RunWith(RobolectricTestRunner::class)
class SeekColdNetworkTest {
    private val baseline = System.getenv("LMH_COLD_BASELINE") == "1"
    private val fixture = System.getenv("LMH_SEEK_VIDEO")?.let(::File)
    private val media = fixture?.let {
        require(it.length() == 16_874_672L)
        val bytes = it.readBytes()
        val digest = MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") { b -> "%02x".format(b) }
        require(digest == "4b50c79b4c1821250b205aa62bfbcc4e57e050d6d08229934551ca8f0b26f1c1")
        bytes
    } ?: ByteArray(16_874_672) { (it * 31 + it / 8192).toByte() }

    private fun rows(name: String): Map<Int, List<String>> = checkNotNull(javaClass.getResourceAsStream("/seek/$name.csv"))
        .bufferedReader().use { file ->
            file.readLines().filter { it.startsWith("52,") }.map { it.split(',') }.associateBy { it[1].toInt() }
        }

    private val reads = rows("reads")
    private val gestures = rows("gestures")
    private val startup = rows("startup")
    private fun release(step: Int) = gestures.getValue(step)[3].toLong()
    private fun offset(step: Int): Int = reads.getValue(step)[3].toInt()
    private val modified = "Tue, 14 Nov 2023 22:13:20 GMT"
    private val split: Int = offset(1) + 144 * 1024

    @Test(timeout = 120_000L) fun backwardSeekAndReturn() = runBlocking(Dispatchers.IO) {
        val rounds = (System.getenv("LMH_SEEK_ROUNDS") ?: "1").toInt()
        require(rounds in 1..6)
        repeat(rounds) { round ->
            for (shared in listOf(false, true)) {
                MockWebServer().use { probe(it, round + 1, shared) }
            }
        }
    }

    private data class Range(val start: Int, val end: Int?, val conditional: Boolean)

    private fun probe(server: MockWebServer, round: Int, shared: Boolean) {
        val requests = CopyOnWriteArrayList<Range>()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                val range = request.getHeader("Range")?.substringAfter("bytes=", "")?.split('-')
                    ?: return MockResponse().setResponseCode(400)
                if (range.size != 2) return MockResponse().setResponseCode(400)
                val start = range[0].toIntOrNull() ?: return MockResponse().setResponseCode(400)
                val last = range[1].takeIf { it.isNotEmpty() }?.toInt()
                val end = last ?: media.lastIndex
                if (start !in 0..end || end > media.lastIndex) return MockResponse().setResponseCode(416)
                val validator = request.getHeader("If-Unmodified-Since")
                if (validator != null && validator != modified) return MockResponse().setResponseCode(412)
                requests += Range(start, last, validator != null)
                // Unpaced setup bodies seed the same two intervals on each run.
                // Fixed halves never borrow the other lane's unused capacity.
                val setup = start == offset(-1) || start == offset(0)
                val half = shared && (last != null || start == split && requests.size <= 4)
                return MockResponse().setResponseCode(206)
                    .setBody(Buffer().write(media, start, end - start + 1))
                    .setHeader("Content-Range", "bytes $start-$end/${media.size}")
                    .setHeader("Last-Modified", modified)
                    .setHeader("Content-Type", "video/mp4")
                    .setHeadersDelay(180L, TimeUnit.MILLISECONDS)
                    .apply { if (!setup) throttleBody(if (half) 8192L else 16384L, 33L, TimeUnit.MILLISECONDS) }
            }
        }
        val url = server.url("/api/v1/media/stream?path=movie.mp4").toString()
        val bodies = CopyOnWriteArrayList<Long>()
        val client = OkHttpClient.Builder().callTimeout(10, TimeUnit.SECONDS)
            .eventListener(object : EventListener() {
                override fun responseBodyEnd(call: Call, byteCount: Long) { bodies += byteCount }
            }).build()
        val link = PlaybackLink()
        val control = SeekLoadControl { System.nanoTime() / 1_000_000 }
        val source = playbackDataSourceFactory(client, link, { 0L }, control.transfer).createDataSource()
        val network = AtomicLong()
        source.addTransferListener(object : TransferListener {
            override fun onTransferInitializing(s: DataSource, d: DataSpec, network: Boolean) {}
            override fun onTransferStart(s: DataSource, d: DataSpec, network: Boolean) {}
            override fun onTransferEnd(s: DataSource, d: DataSpec, network: Boolean) {}
            override fun onBytesTransferred(s: DataSource, d: DataSpec, isNetwork: Boolean, bytes: Int) {
                if (isNetwork) network.addAndGet(bytes.toLong())
            }
        })
        val checked = mutableListOf<Int>()
        val upstream = mutableListOf<Long>()
        val times = mutableMapOf<String, Long>()
        val windowMs = release(2) - release(1)
        var within = 0
        var origin = 0L
        fun await(at: Long) = TimeUnit.NANOSECONDS.sleep(at - System.nanoTime())
        try {
            for (step in -1..3) {
                val at = offset(step)
                val row = if (step > 0) startup.getValue(step) else null
                if (row != null) assertEquals(at, row[2].toInt())
                val target = row?.get(3)?.toInt() ?: 0
                val ready = row?.get(4)?.toInt() ?: reads.getValue(step)[4].toInt()
                val bytes = ByteArray(if (step == 1) 1536 * 1024 else ready)
                val spec = DataSpec.Builder().setUri(url).setPosition(at.toLong())
                    .setHttpRequestHeaders(mapOf("Icy-MetaData" to "1")).build()
                val before = network.get()
                var start = 0L
                var done = 0
                if (step > 0) {
                    if (step == 1) origin = System.nanoTime()
                    start = origin + (release(step) - release(1)) * 1_000_000
                    await(start)
                    control.onGestureSeek(true)
                    await(origin + (reads.getValue(step)[2].toLong() - release(1)) * 1_000_000)
                    times["open$step"] = (System.nanoTime() - start) / 1000
                }
                val deadline = if (step == 1) origin + windowMs * 1_000_000 else Long.MAX_VALUE
                try {
                    assertEquals((media.size - at).toLong(), source.open(spec))
                    while (done < bytes.size && System.nanoTime() < deadline) {
                        val n = source.read(bytes, done, minOf(8192, bytes.size - done))
                        check(n > 0)
                        done += n
                        val now = System.nanoTime()
                        if (step == 1 && now <= deadline) within = done
                        if (step > 0 && now <= deadline) {
                            val us = (now - start) / 1000
                            if (target in (done - n + 1)..done) times["target$step"] = us
                            if (ready in (done - n + 1)..done) times["ready$step"] = us
                        }
                    }
                } finally {
                    source.close()
                }
                if (step == 1) times["close1"] = (System.nanoTime() - start) / 1000
                assertArrayEquals(media.copyOfRange(at, at + done), bytes.copyOf(done))
                checked += done
                upstream += network.get() - before
            }
            assertEquals(server.requestCount, requests.size)
            assertEquals(Range(offset(-1), null, false), requests[0])
            assertEquals(Range(offset(0), null, true), requests[1])
            val cold = if (baseline) listOf(Range(offset(1), null, false))
                else listOf(Range(offset(1), split - 1, true), Range(split, null, true))
            assertEquals(cold, requests.drop(2).take(cold.size).sortedBy { it.start })
            assertEquals(0L, upstream[3])
            val suffix = requests.drop(2 + cold.size)
            val missing = (checked[4] - checked[2]).coerceAtLeast(0)
            val expected = if (missing > 0) listOf(Range(offset(3) + checked[2], null, checked[2] > 0)) else emptyList()
            assertEquals(expected, suffix)
            assertEquals(missing.toLong(), upstream[4])
            assertTrue("ready2" in times && "ready3" in times)
            // A read already in progress can finish past the deadline. Its
            // bytes remain verified and reusable, but cannot qualify step 1.
            reportWorkload("seek-cold", "round" to round, "baseline" to baseline, "run" to 52,
                "fixture" to (fixture != null), "fixedHalves" to shared, "windowMs" to windowMs,
                "requests" to requests.size, "ranges" to requests, "stepVerifiedBytes" to checked,
                "stepNetworkBytes" to upstream, "withinBytes" to within, "overrunBytes" to checked[2] - within,
                "bodyEndCount" to bodies.size, "bodyEndBytes" to bodies.sum(), "timesUs" to times)
        } finally {
            link.close()
        }
    }
}
