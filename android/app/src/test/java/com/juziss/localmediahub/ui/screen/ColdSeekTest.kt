package com.juziss.localmediahub.ui.screen

import androidx.media3.datasource.DataSpec
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import java.io.IOException
import java.util.concurrent.CompletableFuture
import java.util.concurrent.ExecutionException
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import okhttp3.Call
import okhttp3.Callback
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import okio.Buffer
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

@RunWith(RobolectricTestRunner::class)
class ColdSeekTest {
    private val date = "Tue, 14 Nov 2023 22:13:20 GMT"
    private val bytes = ByteArray(400_000) { (it * 37 + it / 213).toByte() }
    private val active = AtomicBoolean(true)
    private val client = OkHttpClient.Builder().callTimeout(5, TimeUnit.SECONDS).build()
    private val seek = ColdSeek(100L, bytes.size.toLong(), date, active::get)

    private fun run(
        modify: (Boolean, MockResponse) -> Unit = { _, _ -> },
        verify: (Call, CompletableFuture<Response>, MockWebServer) -> Unit,
    ) {
        MockWebServer().use { server ->
            server.dispatcher = object : Dispatcher() {
                override fun dispatch(request: RecordedRequest): MockResponse {
                    if (request.getHeader("If-Unmodified-Since") != date) return MockResponse().setResponseCode(412)
                    val prefix = request.getHeader("Range") == "bytes=100-${99 + COLD_HEAD_BYTES}"
                    val start = if (prefix) 100 else 100 + COLD_HEAD_BYTES.toInt()
                    val end = if (prefix) start + COLD_HEAD_BYTES.toInt() else bytes.size
                    return MockResponse().setResponseCode(206)
                        .setHeader("Content-Range", "bytes $start-${end - 1}/${bytes.size}")
                        .setHeader("Last-Modified", date)
                        .setBody(Buffer().write(bytes, start, end - start))
                        .apply { modify(prefix, this) }
                }
            }
            val request = Request.Builder().url(server.url("/api/v1/media/stream"))
                .header("Range", "bytes=100-").build()
            val call = seek.create(client, request)
            val result = CompletableFuture<Response>()
            call.enqueue(object : Callback {
                override fun onResponse(call: Call, response: Response) {
                    if (!result.complete(response)) response.close()
                }
                override fun onFailure(call: Call, e: IOException) {
                    result.completeExceptionally(e)
                }
            })
            try {
                verify(call, result, server)
            } finally {
                call.cancel()
            }
        }
    }

    @Test fun reverseArrivalStillDeliversAnExactStream() {
        run({ prefix, response -> if (prefix) response.setHeadersDelay(60, TimeUnit.MILLISECONDS) }) { _, result, _ ->
            result.get(3, TimeUnit.SECONDS).use {
                assertEquals("bytes 100-399999/400000", it.header("Content-Range"))
                assertArrayEquals(bytes.copyOfRange(100, bytes.size), it.body!!.bytes())
            }
        }
    }

    @Test fun neverPublishAnUnverifiedPair() {
        val changes = listOf<(MockResponse) -> Unit>(
            { it.setHeader("Last-Modified", "changed") },
            { it.addHeader("Last-Modified", date) },
            { it.setHeader("ETag", "\"other\"") },
            { it.setHeader("Content-Range", "bytes 100-499/500") },
            { it.setHeader("Cache-Control", "private, no-store") },
            { it.setHeader("Content-Encoding", "gzip") },
            { it.setResponseCode(200) },
            { active.set(false) },
        )
        for (change in changes) {
            active.set(true)
            run({ prefix, response -> if (!prefix) change(response) }) { _, result, _ ->
                val failure = assertThrows(ExecutionException::class.java) { result.get(3, TimeUnit.SECONDS) }
                assertTrue(failure.cause is IOException)
            }
        }
    }

    @Test fun preserveHttpErrorsForRetryPolicy() {
        for (status in listOf(401, 412, 503)) {
            run({ prefix, response -> if (prefix) response.setResponseCode(status).setBody("") }) { _, result, _ ->
                result.get(3, TimeUnit.SECONDS).use { assertEquals(status, it.code) }
            }
        }
    }

    @Test fun cancellingBothRequestsCompletesThePendingOpen() {
        run({ prefix, response -> if (!prefix) response.setHeadersDelay(400, TimeUnit.MILLISECONDS) }) { call, result, server ->
            repeat(2) { checkNotNull(server.takeRequest(2, TimeUnit.SECONDS)) }
            call.cancel()
            assertThrows(ExecutionException::class.java) { result.get(3, TimeUnit.SECONDS) }
        }
    }

    @Test fun publishOnlyTheFirstCopyAndSpendAtMostOneExtraRequestPerSource() = runBlocking(Dispatchers.IO) {
        MockWebServer().use { server ->
            val size = 3_000_000
            server.dispatcher = object : Dispatcher() {
                override fun dispatch(request: RecordedRequest): MockResponse {
                    val parts = request.getHeader("Range")!!.removePrefix("bytes=").split('-')
                    val start = parts.first().toInt()
                    val end = parts.last().toIntOrNull() ?: size - 1
                    return MockResponse().setResponseCode(206)
                        .setHeadersDelay(120, TimeUnit.MILLISECONDS)
                        .setHeader("Content-Range", "bytes $start-$end/$size")
                        .setHeader("Last-Modified", date)
                        .setBody(Buffer().write(ByteArray(end - start + 1)))
                }
            }
            val url = server.url("/api/v1/media/stream?path=clip").toString()
            var time = 0L
            val policy = SeekLoadControl { time }
            val source = playbackDataSourceFactory(client, PlaybackLink(), { 0L }, policy.transfer).createDataSource()
            fun read(at: Int, hit: Boolean = false) {
                val buf = ByteArray(256 * 1024)
                val spec = DataSpec.Builder().setUri(url).setPosition(at.toLong()).build()
                try {
                    source.open(spec)
                    assertTrue(policy.transfer.hitWindow == null)
                    var done = 0
                    while (done < buf.size) {
                        val n = source.read(buf, done, buf.size - done)
                        check(n > 0)
                        if (hit) {
                            assertTrue(policy.transfer.hitWindow != null)
                            assertTrue(policy.transfer.hitWindow === policy.transfer.replayWindow)
                        } else assertTrue(policy.transfer.hitWindow == null)
                        done += n
                    }
                } finally {
                    source.close()
                }
                assertTrue(policy.transfer.hitWindow == null)
            }
            read(2_200_000)
            policy.onGestureSeek(true)
            read(1_300_000)
            assertEquals(3, server.requestCount)
            time += 900L
            policy.onGestureSeek(true)
            read(2_200_000, hit = true)
            assertEquals(3, server.requestCount)
            time += 3_000L
            policy.onGestureSeek(true)
            read(100_000)
            assertEquals(4, server.requestCount)
        }
    }

    @Test fun requireEnoughPriorBodyThroughputEvenWithASharedLink() {
        assertFalse(canOverlapSeek(64 * 1024L, 1_000_000L))
        assertFalse(canOverlapSeek(256 * 1024L, 0L))
        assertFalse(canOverlapSeek(256 * 1024L, 1_048_576_000L)) // 250 kB/s
        assertTrue(canOverlapSeek(256 * 1024L, 524_288_000L)) // 500 kB/s
    }

    @Test fun onlyFirstGestureOfABurstCanSpendOneParallelOpen() {
        var time = 0L
        val policy = SeekLoadControl { time }
        policy.onGestureSeek(true)
        assertTrue(policy.transfer.takeColdSeek())
        assertFalse(policy.transfer.takeColdSeek())
        time += 900L
        policy.onGestureSeek(true)
        assertFalse(policy.transfer.takeColdSeek())
        time += 1_600L
        policy.onGestureSeek(true)
        policy.onGestureSeek(false)
        assertFalse(policy.transfer.takeColdSeek())
    }
}
