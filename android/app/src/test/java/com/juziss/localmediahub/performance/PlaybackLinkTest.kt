package com.juziss.localmediahub.performance

import androidx.media3.common.C
import androidx.media3.datasource.DataSpec
import androidx.media3.exoplayer.source.LoadEventInfo
import androidx.media3.exoplayer.source.MediaLoadData
import androidx.media3.exoplayer.upstream.LoadErrorHandlingPolicy
import com.juziss.localmediahub.ui.screen.PlaybackLink
import com.juziss.localmediahub.ui.screen.PlaybackRetryPolicy
import com.juziss.localmediahub.ui.screen.playbackDataSourceFactory
import java.io.ByteArrayOutputStream
import java.io.EOFException
import java.io.IOException
import java.util.Collections
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import kotlin.concurrent.thread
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

private const val WINDOW = 64 * 1024
private const val SEEK = 3 * 1024 * 1024L
private const val TOTAL = 4 * 1024 * 1024L

/**
 * Media3's real OkHttpDataSource and the player's load policy against loopback HTTP.
 * Drive byte offsets and retries explicitly to separate transport from decoding.
 * Every successful probe must return the original bytes in order, even across EOF.
 */
@RunWith(RobolectricTestRunner::class)
class PlaybackLinkTest {
    private enum class Fault(val outageMs: Long = 0) {
        HEALTHY, SILENT, BUSY, TRUNCATED, SHORT_OUTAGE(1_400), LONG_OUTAGE(3_600),
    }

    private val media = ByteArray(TOTAL.toInt()) { (it * 31 + it / 1024).toByte() }

    @Test fun directPlaybackAndSeeking() = runBlocking(Dispatchers.IO) {
        probe(Fault.HEALTHY, 0L, warmup = true)
        probe(Fault.HEALTHY, 0L)
        probe(Fault.SILENT, 0L)
        probe(Fault.BUSY, SEEK)
        probe(Fault.TRUNCATED, SEEK / 2)
        probe(Fault.SHORT_OUTAGE, SEEK)
        probe(Fault.LONG_OUTAGE, SEEK)
    }

    private fun probe(fault: Fault, position: Long, warmup: Boolean = false) {
        val calls = AtomicInteger()
        val offsets = Collections.synchronizedList(mutableListOf<Long>())
        val available = AtomicBoolean(fault.outageMs == 0L)
        val server = MockWebServer()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                val range = checkNotNull(request.getHeader("Range")).removePrefix("bytes=").split('-')
                val start = range.first().toLong()
                val end = range.last().toLong()
                offsets.add(start)
                val first = calls.getAndIncrement() == 0
                if (first && fault == Fault.SILENT) return MockResponse().setSocketPolicy(SocketPolicy.NO_RESPONSE)
                if (!available.get() || (first && fault == Fault.BUSY)) {
                    return MockResponse().setResponseCode(503).setHeadersDelay(60, TimeUnit.MILLISECONDS)
                }
                val bytes = media.copyOfRange(start.toInt(), end.toInt() + 1)
                return MockResponse().setResponseCode(206)
                    .setHeader("Content-Range", "bytes $start-$end/$TOTAL")
                    .setHeader("Content-Type", "video/mp4")
                    .setHeadersDelay(60, TimeUnit.MILLISECONDS)
                    .setBody(Buffer().write(bytes))
                    .throttleBody(16 * 1024L, 45, TimeUnit.MILLISECONDS)
                    .apply {
                        if (first && fault == Fault.TRUNCATED) setSocketPolicy(SocketPolicy.DISCONNECT_DURING_RESPONSE_BODY)
                    }
            }
        }
        val url = server.url("/api/v1/media/stream?path=movie.mp4")
        val link = PlaybackLink().apply { setAvailable(available.get()) }
        val policy = PlaybackRetryPolicy(local = false, link = link)
        val source = playbackDataSourceFactory(OkHttpClient(), link).createDataSource()
        val delays = mutableListOf<Long>()
        val errors = mutableListOf<String>()
        val bytes = ByteArrayOutputStream(WINDOW)
        val scratch = ByteArray(8192)
        val started = System.nanoTime()
        var firstByteMs = -1L
        val reconnect = if (fault.outageMs > 0L) thread {
            Thread.sleep(fault.outageMs)
            available.set(true)
            link.setAvailable(true)
        } else null
        try {
            while (bytes.size() < WINDOW) {
                val spec = DataSpec.Builder().setUri(url.toString())
                    .setPosition(position + bytes.size())
                    .setLength((WINDOW - bytes.size()).toLong()).build()
                val error = try {
                    source.open(spec)
                    while (bytes.size() < WINDOW) {
                        val count = source.read(scratch, 0, scratch.size)
                        if (count < 0) throw EOFException()
                        if (firstByteMs == -1L && count > 0) firstByteMs = elapsedMs(started)
                        bytes.write(scratch, 0, count)
                    }
                    null
                } catch (e: IOException) {
                    e
                } finally {
                    source.close()
                } ?: break
                errors.add(error.cause?.javaClass?.simpleName ?: error.javaClass.simpleName)
                val delay = policy.getRetryDelayMsFor(LoadErrorHandlingPolicy.LoadErrorInfo(
                    LoadEventInfo(1L, spec, 0L), MediaLoadData(C.DATA_TYPE_MEDIA), error, errors.size,
                ))
                if (delay == C.TIME_UNSET) break
                delays.add(delay)
                Thread.sleep(delay)
            }
            val duration = elapsedMs(started)
            val success = bytes.size() == WINDOW
            if (!warmup) reportWorkload("link-$fault",
                "offset" to position, "requests" to calls.get(), "ranges" to offsets.toList(),
                "outageMs" to fault.outageMs, "errors" to errors, "delaysMs" to delays,
                "bytes" to bytes.size(), "firstByteMs" to firstByteMs, "elapsedMs" to duration,
                "success" to success,
            )
            assertEquals(offsets.size, calls.get())
            assertTrue(calls.get() in 1..3)
            assertTrue("fault=$fault errors=$errors", success)
            when (fault) {
                Fault.BUSY, Fault.SILENT -> assertEquals(listOf(position, position), offsets.toList())
                Fault.TRUNCATED -> assertEquals(listOf(position, position + WINDOW / 2), offsets.toList())
                else -> assertEquals(listOf(position), offsets.toList())
            }
            assertArrayEquals(media.copyOfRange(position.toInt(), position.toInt() + bytes.size()), bytes.toByteArray())
        } finally {
            reconnect?.join()
            policy.onLoadTaskConcluded(1L)
            link.close()
            server.shutdown()
        }
    }

    private fun elapsedMs(started: Long): Long = (System.nanoTime() - started) / 1_000_000L
}
