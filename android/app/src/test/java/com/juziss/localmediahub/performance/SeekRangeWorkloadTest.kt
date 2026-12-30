package com.juziss.localmediahub.performance

import androidx.media3.datasource.DataSource
import androidx.media3.datasource.DataSpec
import androidx.media3.datasource.TransferListener
import com.juziss.localmediahub.ui.screen.PlaybackLink
import com.juziss.localmediahub.ui.screen.playbackDataSourceFactory
import com.juziss.localmediahub.ui.screen.playbackNetworkFactory
import java.io.File
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import okhttp3.OkHttpClient
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import okio.Buffer
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

/**
 * Replay two observed keyframe offsets with a fixed read budget per open.
 * Compare R5's unbuffered transport with the production factory wrapping it.
 * The optional device fixture enables real network waits. No decoder here.
 */
@RunWith(RobolectricTestRunner::class)
class SeekRangeWorkloadTest {
    @Test fun tenAlternatingSeeks() = runBlocking(Dispatchers.IO) {
        val fixture = System.getenv("LMH_SEEK_VIDEO")?.let(::File)
        val media = fixture?.readBytes() ?: ByteArray(16_874_672) { (it * 31 + it / 8192).toByte() }
        val server = MockWebServer()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                val start = request.getHeader("Range")!!.removePrefix("bytes=").removeSuffix("-").toInt()
                return MockResponse().setResponseCode(206)
                    .setHeader("Content-Range", "bytes $start-${media.lastIndex}/${media.size}")
                    .setHeader("Content-Type", "video/mp4")
                    .setHeader("Last-Modified", "Tue, 14 Nov 2023 22:13:20 GMT")
                    .setBody(Buffer().write(media, start, media.size - start))
                    .apply {
                        if (fixture != null) {
                            setHeadersDelay(180, TimeUnit.MILLISECONDS)
                            throttleBody(16 * 1024L, 33, TimeUnit.MILLISECONDS)
                        }
                    }
            }
        }
        val url = server.url("/api/v1/media/stream?path=movie.mp4")
        val link = PlaybackLink()
        val client = OkHttpClient()
        val baseline = playbackNetworkFactory(client, link)
        val buffered = playbackDataSourceFactory(client, link)
        fun runSample(round: Int, replay: Boolean) {
            val source = (if (replay) buffered else baseline).createDataSource()
            val requests = server.requestCount
            var networkBytes = 0
            source.addTransferListener(object : TransferListener {
                override fun onTransferInitializing(s: DataSource, d: DataSpec, network: Boolean) {}
                override fun onTransferStart(s: DataSource, d: DataSpec, network: Boolean) {}
                override fun onTransferEnd(s: DataSource, d: DataSpec, network: Boolean) {}
                override fun onBytesTransferred(s: DataSource, d: DataSpec, network: Boolean, bytes: Int) {
                    if (network) networkBytes += bytes
                }
            })
            val timings = mutableListOf<Long>()
            repeat(10) { step ->
                val start = if (step % 2 == 0) 8_451_055 else 11_656_797
                val spec = DataSpec.Builder().setUri(url.toString()).setPosition(start.toLong())
                    .setFlags(DataSpec.FLAG_DONT_CACHE_IF_LENGTH_UNKNOWN or DataSpec.FLAG_ALLOW_CACHE_FRAGMENTATION)
                    .setHttpRequestHeaders(mapOf("Icy-MetaData" to "1")).build()
                val bytes = ByteArray((if (step == 9) 416 else 336) * 1024)
                val begin = System.nanoTime()
                try {
                    assertEquals((media.size - start).toLong(), source.open(spec))
                    var offset = 0
                    while (offset < bytes.size) {
                        val read = source.read(bytes, offset, minOf(8192, bytes.size - offset))
                        check(read > 0)
                        offset += read
                    }
                    timings += (System.nanoTime() - begin) / 1_000
                    assertArrayEquals(media.copyOfRange(start, start + bytes.size), bytes)
                } finally {
                    source.close()
                }
            }
            val count = server.requestCount - requests
            reportWorkload("seek-ranges", "round" to round, "replay" to replay, "paced" to (fixture != null),
                "requests" to count, "networkBytes" to networkBytes, "readUs" to timings)
            assertEquals(if (replay) 3 else 10, count)
            assertEquals(((if (replay) 1 else 9) * 336 + 416) * 1024, networkBytes)
        }
        try {
            repeat(if (fixture != null) 3 else 1) { round ->
                runSample(round + 1, round % 2 == 1)
                runSample(round + 1, round % 2 == 0)
            }
        } finally {
            link.close()
            server.shutdown()
        }
    }
}
