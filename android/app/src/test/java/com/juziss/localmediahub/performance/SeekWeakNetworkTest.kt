package com.juziss.localmediahub.performance

import androidx.media3.common.C
import androidx.media3.datasource.DataSource
import androidx.media3.datasource.DataSpec
import androidx.media3.datasource.HttpDataSource
import androidx.media3.datasource.TransferListener
import androidx.media3.exoplayer.source.LoadEventInfo
import androidx.media3.exoplayer.source.MediaLoadData
import androidx.media3.exoplayer.upstream.LoadErrorHandlingPolicy
import com.juziss.localmediahub.ui.screen.PlaybackLink
import com.juziss.localmediahub.ui.screen.PlaybackRetryPolicy
import com.juziss.localmediahub.ui.screen.playbackDataSourceFactory
import java.io.File
import java.io.IOException
import java.security.MessageDigest
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import okhttp3.OkHttpClient
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import okhttp3.mockwebserver.SocketPolicy
import okio.Buffer
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

/** Fixed byte demand over real loopback HTTP. No decoder, gesture timing or host-write estimates. */
@RunWith(RobolectricTestRunner::class)
class SeekWeakNetworkTest {
    private val baseline = System.getenv("LMH_SEEK_BASELINE") == "1"
    private val fixture = System.getenv("LMH_SEEK_VIDEO")?.let(::File)
    private val headerMs = if (fixture == null) 20L else 180L
    private val blockMs = if (fixture == null) 3L else 33L
    private val modified = "Tue, 14 Nov 2023 22:13:20 GMT"
    private val media = fixture?.let {
        require(it.length() == 16_874_672L)
        val bytes = it.readBytes()
        val digest = MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") { b -> "%02x".format(b) }
        require(digest == "4b50c79b4c1821250b205aa62bfbcc4e57e050d6d08229934551ca8f0b26f1c1")
        bytes
    } ?: ByteArray(16_874_672) { (it * 31 + it / 8192).toByte() }

    @Test(timeout = 240_000L) fun interruptedPlaybackAndBackwardSeeks() = runBlocking(Dispatchers.IO) {
        val rounds = (System.getenv("LMH_SEEK_ROUNDS") ?: "1").toInt()
        require(rounds in 1..6)
        repeat(rounds) { round ->
            // 020919 after pair 2 (reads.csv run 52). The first two reads form
            // one load with a cut and a 503. Seek 10 never closed on-device.
            probe(round + 1, cut = 2_392_064, reads = listOf(
                9_651_853 to (2_392_064 + 2_382_099),
                8_451_055 to 328_688, 11_656_797 to 946_187,
                8_451_055 to 658_825, 11_656_797 to 946_187,
                8_858_268 to 541_496, 12_056_693 to 679_498,
                8_858_268 to 676_688, 12_056_693 to 810_807,
                8_858_268 to 889_680,
            ))
            // Synthetic extension using the same movie's 44 s / 42 s keyframes.
            // The last demand crosses the second interval into the first.
            probe(round + 1, cut = null, reads = listOf(
                8_858_268 to 676_688, 8_451_055 to 658_825, 8_451_055 to 889_680,
            ))
        }
    }

    private fun probe(round: Int, cut: Int?, reads: List<Pair<Int, Int>>) {
        val server = MockWebServer()
        val ranges = mutableListOf<Int>()
        val conditional = mutableListOf<Boolean>()
        server.dispatcher = object : Dispatcher() {
            @Synchronized override fun dispatch(request: RecordedRequest): MockResponse {
                val start = request.getHeader("Range")!!.removePrefix("bytes=").removeSuffix("-").toInt()
                ranges += start
                conditional += request.getHeader("If-Unmodified-Since") == modified
                val response = MockResponse().setHeadersDelay(headerMs, TimeUnit.MILLISECONDS)
                if (cut != null && ranges.size == 2) return response.setResponseCode(503)
                val available = media.size - start
                val truncate = cut != null && ranges.size == 1
                return response.setResponseCode(206)
                    .setBody(Buffer().write(media, start, if (truncate) checkNotNull(cut) else available))
                    .setHeader("Content-Length", available)
                    .setHeader("Content-Range", "bytes $start-${media.lastIndex}/${media.size}")
                    .setHeader("Content-Type", "video/mp4")
                    .setHeader("Last-Modified", modified)
                    .throttleBody(16_384, blockMs, TimeUnit.MILLISECONDS)
                    .apply { if (truncate) setSocketPolicy(SocketPolicy.DISCONNECT_AT_END) }
            }
        }
        val url = server.url("/api/v1/media/stream?path=movie.mp4").toString()
        val link = PlaybackLink()
        val policy = PlaybackRetryPolicy(local = false, link = link)
        val client = OkHttpClient.Builder().callTimeout(20, TimeUnit.SECONDS).build()
        val source = playbackDataSourceFactory(client, link).createDataSource()
        var transferred = 0
        source.addTransferListener(object : TransferListener {
            override fun onTransferInitializing(s: DataSource, d: DataSpec, network: Boolean) {}
            override fun onTransferStart(s: DataSource, d: DataSpec, network: Boolean) {}
            override fun onTransferEnd(s: DataSource, d: DataSpec, network: Boolean) {}
            override fun onBytesTransferred(s: DataSource, d: DataSpec, network: Boolean, bytes: Int) {
                if (network) transferred += bytes
            }
        })
        val delays = mutableListOf<Long>()
        val upstream = mutableListOf<Int>()
        val timings = mutableListOf<Long>()
        val started = System.nanoTime()
        try {
            for ((step, read) in reads.withIndex()) {
                val (start, count) = read
                val before = transferred
                val bytes = ByteArray(count)
                var done = 0
                val begin = System.nanoTime()
                while (done < count) {
                    val spec = DataSpec.Builder().setUri(url).setPosition((start + done).toLong())
                        .setHttpRequestHeaders(mapOf("Icy-MetaData" to "1")).build()
                    val error = try {
                        assertEquals((media.size - start - done).toLong(), source.open(spec))
                        while (done < count) {
                            val n = source.read(bytes, done, minOf(8192, count - done))
                            check(n > 0) { "unexpected EOF at ${start + done}" }
                            done += n
                        }
                        null
                    } catch (e: IOException) {
                        e
                    } finally {
                        source.close()
                    } ?: break
                    if (cut == null || step != 0 || delays.size >= 2) throw error
                    assertEquals(cut, done)
                    if (delays.size == 1) assertEquals(503, (error as HttpDataSource.InvalidResponseCodeException).responseCode)
                    val delay = policy.getRetryDelayMsFor(LoadErrorHandlingPolicy.LoadErrorInfo(
                        LoadEventInfo(1L, spec, 0L), MediaLoadData(C.DATA_TYPE_MEDIA), error, delays.size + 1,
                    ))
                    assertTrue(delay in 0L..2_000L)
                    delays += delay
                    Thread.sleep(delay)
                }
                timings += (System.nanoTime() - begin) / 1_000
                upstream += transferred - before
                assertArrayEquals(media.copyOfRange(start, start + count), bytes)
                policy.onLoadTaskConcluded(1L)
            }
            val elapsed = (System.nanoTime() - started) / 1_000
            assertEquals(server.requestCount, ranges.size)
            if (cut != null) {
                assertEquals(listOf(9_651_853, 12_043_917, 12_043_917), ranges.take(3))
                assertEquals(listOf(false, true, true), conditional.take(3))
                assertEquals(listOf(250L, 2_000L), delays)
                assertEquals(listOf(4_774_163, 328_688, 0, 330_137, 0, 289_884, 0, 135_192, 0, 212_992), upstream)
                assertEquals(8, ranges.size)
            } else {
                assertEquals(listOf(676_688, 658_825, if (baseline) 230_855 else 0), upstream)
                assertEquals(if (baseline) 3 else 2, ranges.size)
            }
            val verified = reads.sumOf { it.second }
            reportWorkload(if (cut != null) "seek-outage" else "seek-overlap",
                "round" to round, "baseline" to baseline, "fixture" to (fixture != null),
                "headerMs" to headerMs, "blockBytes" to 16_384, "blockMs" to blockMs,
                "requests" to ranges.size, "ranges" to ranges, "conditional" to conditional,
                "delaysMs" to delays, "networkBytes" to transferred, "verifiedBytes" to verified,
                "replayBytes" to verified - transferred, "stepNetworkBytes" to upstream,
                "readUs" to timings, "elapsedUs" to elapsed,
            )
        } finally {
            policy.onLoadTaskConcluded(1L)
            link.close()
            server.shutdown()
        }
    }
}
