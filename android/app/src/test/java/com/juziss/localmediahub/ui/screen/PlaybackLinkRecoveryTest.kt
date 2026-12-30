package com.juziss.localmediahub.ui.screen

import androidx.media3.common.C
import androidx.media3.datasource.DataSpec
import androidx.media3.datasource.HttpDataSource
import com.juziss.localmediahub.network.AuthInterceptor
import java.io.InterruptedIOException
import java.net.SocketTimeoutException
import java.util.Collections
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit
import kotlin.concurrent.thread
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import okhttp3.OkHttpClient
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

@RunWith(RobolectricTestRunner::class)
class PlaybackLinkRecoveryTest {
    @Test fun cancelledAndReleasedLoadsDoNotIssueStaleRequests() = runBlocking {
        val server = MockWebServer()
        val spec = DataSpec.Builder().setUri(server.url("/api/v1/media/stream?path=a").toString()).build()
        val link = PlaybackLink()
        val policy = PlaybackRetryPolicy(false, link)
        val factory = playbackDataSourceFactory(OkHttpClient(), link)
        link.setAvailable(false)
        try {
            for (release in listOf(false, true)) {
                val result = CompletableFuture<Throwable?>()
                val worker = thread {
                    val src = factory.createDataSource()
                    try {
                        src.open(spec)
                        result.complete(null)
                    } catch (e: Exception) {
                        result.complete(e)
                    } finally {
                        src.close()
                    }
                }
                withTimeout(3_000L) { policy.reconnecting.first { it } }
                if (release) link.close() else worker.interrupt()
                assertTrue(result.get(2, TimeUnit.SECONDS) is InterruptedIOException)
                worker.join(2_000L)
                assertEquals(0, link.waiters.value)
                assertEquals(false, policy.reconnecting.first())
            }
            link.setAvailable(true)
            assertEquals(0, server.requestCount)
        } finally {
            link.close()
            server.shutdown()
        }
    }

    @Test fun maximumWaitIsSharedAcrossAnOutageAndResetsAfterRecovery() {
        val link = PlaybackLink(graceMs = 1L)
        link.setAvailable(false)
        link.awaitNetwork()
        link.setAvailable(false)
        link.awaitNetwork()
        assertEquals(0, link.waiters.value)
        link.setAvailable(true)
        link.awaitNetwork()
        assertEquals(0, link.waiters.value)
    }

    @Test fun onlyDirectMediaUsesShorterInactivityTimeoutAndRetainsOriginScopedAuth() = runBlocking(Dispatchers.IO) {
        val home = MockWebServer()
        val other = MockWebServer()
        val timeouts = Collections.synchronizedList(mutableListOf<Int>())
        val connectTimeouts = Collections.synchronizedList(mutableListOf<Int>())
        val origin = home.url("/").toString()
        val client = OkHttpClient.Builder()
            .connectTimeout(2, TimeUnit.SECONDS)
            .addInterceptor(AuthInterceptor({ "test-only" }, { origin }))
            .addNetworkInterceptor { chain ->
                timeouts.add(chain.readTimeoutMillis())
                connectTimeouts.add(chain.connectTimeoutMillis())
                chain.proceed(chain.request())
            }.build()
        val factory = playbackDataSourceFactory(client, PlaybackLink())
        try {
            for ((server, route) in listOf(home to "stream", home to "hls/playlist", other to "hls/segment")) {
                server.enqueue(MockResponse().setHeader("X-Route", route).setBody("x"))
                val request = DataSpec.Builder().setUri(server.url("/api/v1/media/$route").toString()).build()
                val source = factory.createDataSource()
                try {
                    assertEquals(1L, source.open(request))
                    val echoed = source.responseHeaders.entries.single { it.key.equals("X-Route", true) }
                    assertEquals(listOf(route), echoed.value)
                    assertEquals(1, source.read(ByteArray(1), 0, 1))
                } finally {
                    source.close()
                }
                val auth = server.takeRequest().getHeader("Authorization")
                if (server == home) assertEquals("Bearer test-only", auth) else assertNull(auth)
            }
            assertEquals(listOf(5_000, 45_000, 15_000), timeouts)
            assertEquals(listOf(2_000, 2_000, 2_000), connectTimeouts)
        } finally {
            home.shutdown()
            other.shutdown()
        }
    }

    @Test fun firstDirectRetryIsFasterButStillBounded() {
        val timeout = SocketTimeoutException()
        assertEquals(250L, playbackRetryDelayMs(timeout, 1, false, direct = true))
        assertEquals(2_000L, playbackRetryDelayMs(timeout, 2, false, direct = true))
        assertEquals(C.TIME_UNSET, playbackRetryDelayMs(timeout, 3, false, direct = true))
        assertEquals(C.TIME_UNSET, playbackRetryDelayMs(timeout, 1, true, direct = true))

        val spec = DataSpec.Builder().setUri("http://example.test/api/v1/media/stream").build()
        fun status(code: Int) = HttpDataSource.InvalidResponseCodeException(
            code, null, null, mapOf("Retry-After" to listOf("5")), spec, byteArrayOf(),
        )
        assertEquals(5_000L, playbackRetryDelayMs(status(503), 1, false, direct = true))
        for (code in listOf(401, 403, 404, 416, 429)) {
            assertEquals(C.TIME_UNSET, playbackRetryDelayMs(status(code), 1, false, direct = true))
        }
    }
}
