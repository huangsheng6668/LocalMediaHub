package com.juziss.localmediahub.ui.screen

import androidx.media3.datasource.DataSource
import androidx.media3.datasource.DataSpec
import androidx.media3.datasource.okhttp.OkHttpDataSource
import java.io.IOException
import java.util.concurrent.CountDownLatch
import java.util.concurrent.FutureTask
import java.util.concurrent.TimeUnit
import okhttp3.Call
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okio.Buffer
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

@RunWith(RobolectricTestRunner::class)
class PlaybackRangeCloseTest {
    private val payload = ByteArray(512 * 1024) { (it % 251).toByte() }

    private fun response() = MockResponse().setResponseCode(206)
        .setBody(Buffer().write(payload))
        .setHeader("Content-Range", "bytes 1-${payload.size}/${payload.size + 1}")

    private fun request(server: MockWebServer, path: String = "stream") = DataSpec.Builder()
        .setUri(server.url("/api/v1/media/$path").toString()).setPosition(1L).build()

    private fun read(source: DataSource, size: Int) {
        var n = 0
        val buffer = ByteArray(size)
        while (n < size) {
            val count = source.read(buffer, n, size - n)
            assertTrue(count > 0)
            n += count
        }
        assertTrue(payload.copyOf(size).contentEquals(buffer))
    }

    @Test fun closingOneDirectRangeDoesNotCancelAnotherCallOrShortTails() {
        val calls = mutableListOf<Call>()
        val client = OkHttpClient.Builder().addInterceptor { chain ->
            calls.add(chain.call())
            chain.proceed(chain.request())
        }.build()
        val factory = playbackNetworkFactory(client, PlaybackLink())
        MockWebServer().use { server ->
            val a = factory.createDataSource()
            val b = factory.createDataSource()
            repeat(5) { server.enqueue(response()) }
            a.open(request(server))
            b.open(request(server))
            read(a, 4096)
            a.close()
            assertTrue(calls[0].isCanceled())
            assertFalse(calls[1].isCanceled())
            read(b, payload.size)
            b.close()
            for (route in listOf("stream", "hls/segment", "stream?transcode=true")) {
                a.open(request(server, route))
                read(a, if (route == "stream") payload.size - 16 else 1)
                a.close()
            }
            assertEquals(5, calls.size)
            assertTrue(calls.drop(1).none { it.isCanceled() })
        }
    }

    @Test fun interruptedLoaderCannotCancelReplacementsOrOtherPlayers() {
        val transfer = DirectTransfer()
        val other = DirectTransfer()
        val client = OkHttpClient()
        fun newCall() = client.newCall(Request.Builder().url("http://localhost/").build())
        val old = transfer.opened(newCall())
        transfer.cancelInterrupted(old)
        assertFalse(old.call.isCanceled()) // buffered seek keeps loading
        val current = transfer.opened(newCall())
        val unrelated = other.opened(newCall())
        transfer.closed(old)
        Thread.currentThread().interrupt()
        try {
            transfer.cancelInterrupted(old)
            transfer.cancelInterrupted(unrelated)
            assertTrue(transfer.snapshot() === current)
            assertFalse(old.call.isCanceled())
            assertFalse(unrelated.call.isCanceled())
            transfer.cancelInterrupted(current)
            assertTrue(current.call.isCanceled())
        } finally {
            Thread.interrupted()
        }
        transfer.closed(current)
        assertEquals(null, transfer.snapshot())
    }

    @Test fun onlyLongOpenEndedDirectResponsesAreTracked() {
        val transfer = DirectTransfer()
        val factory = playbackNetworkFactory(OkHttpClient(), PlaybackLink(), transfer)
        MockWebServer().use { server ->
            for (path in listOf("stream", "hls/segment", "stream?transcode=true")) {
                server.enqueue(response())
                val source = factory.createDataSource()
                source.open(request(server, path))
                assertEquals(path == "stream", transfer.snapshot() != null)
                source.close()
                assertEquals(null, transfer.snapshot())
            }
            server.enqueue(MockResponse().setResponseCode(206).setBody("tail")
                .setHeader("Content-Range", "bytes 1-4/5"))
            val source = factory.createDataSource()
            source.open(request(server))
            assertEquals(null, transfer.snapshot())
            source.close()
        }
    }

    @Test fun compareBlockedReadsAfterLoaderInterrupt() {
        val transfer = DirectTransfer()
        val factory = playbackNetworkFactory(OkHttpClient(), PlaybackLink(), transfer)
        val times = List(2) { mutableListOf<Long>() }
        MockWebServer().use { server ->
            val spec = request(server)
            repeat(6) { pair ->
                for (i in if (pair % 2 == 0) listOf(0, 1) else listOf(1, 0)) {
                    val chunk = 16 * 1024
                    server.enqueue(response().throttleBody(chunk.toLong(), 33, TimeUnit.MILLISECONDS))
                    val source = factory.createDataSource()
                    val reading = CountDownLatch(1)
                    val task = FutureTask {
                        try {
                            source.open(spec)
                            read(source, chunk)
                            reading.countDown()
                            try {
                                source.read(ByteArray(chunk), 0, chunk)
                            } catch (e: IOException) {
                                if (i == 0 && !Thread.currentThread().isInterrupted) throw e
                            }
                            System.nanoTime()
                        } finally {
                            source.close()
                        }
                    }
                    val loader = Thread(task).apply { start() }
                    assertTrue(reading.await(5, TimeUnit.SECONDS))
                    // Give the loader a chance to enter the socket read. The
                    // scheduler can deliver the next block first on busy CI.
                    val previous = transfer.snapshot()
                    Thread.sleep(3)
                    val start = System.nanoTime()
                    loader.interrupt()
                    if (i == 1 && previous != null) transfer.cancelInterrupted(previous)
                    val end = task.get(6, TimeUnit.SECONDS)
                    if (end > start) times[i] += (end - start) / 1000
                    assertEquals(null, transfer.snapshot())
                }
            }
        }
        println("Interrupted read microseconds interruptOnly=${times[0]} scoped=${times[1]}")
    }

    @Test fun compareSlowDirectResponseCloseWithMedia3Default() {
        val client = OkHttpClient()
        val baseline = OkHttpDataSource.Factory(client)
        val candidate = playbackNetworkFactory(client, PlaybackLink())
        MockWebServer().use { server ->
            // Match the device fixture's 16 KiB pacing. Timings are evidence,
            // never pass/fail thresholds on a loaded builder.
            val spec = request(server)
            val timings = List(2) { mutableListOf<Long>() }
            repeat(6) { pair ->
                for (i in if (pair % 2 == 0) listOf(0, 1) else listOf(1, 0)) {
                    server.enqueue(response().throttleBody(16 * 1024L, 33L, TimeUnit.MILLISECONDS))
                    val source = if (i == 0) baseline.createDataSource() else candidate.createDataSource()
                    assertEquals(payload.size.toLong(), source.open(spec))
                    read(source, 4096)
                    val start = System.nanoTime()
                    source.close()
                    timings[i] += (System.nanoTime() - start) / 1000L
                }
            }
            println("Direct close microseconds default=${timings[0]} scoped=${timings[1]}")
        }
    }
}
