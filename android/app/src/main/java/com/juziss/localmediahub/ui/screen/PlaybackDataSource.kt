package com.juziss.localmediahub.ui.screen

import androidx.media3.common.C
import androidx.media3.datasource.DataSource
import androidx.media3.datasource.DataSpec
import androidx.media3.datasource.HttpDataSource
import androidx.media3.datasource.okhttp.OkHttpDataSource
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicLong
import java.util.concurrent.atomic.AtomicReference
import okhttp3.Call
import okhttp3.OkHttpClient
import okhttp3.Request

internal fun DataSpec.isOpenDirectRange(): Boolean =
    httpMethod == DataSpec.HTTP_METHOD_GET && position > 0 && length == C.LENGTH_UNSET.toLong() &&
        uri.path?.endsWith("/media/stream") == true && uri.getQueryParameter("transcode") != "true"

/**
 * One per player. A seek inside buffered media may keep its current HTTP
 * request. Only wake a socket read if Media3 actually interrupted that
 * loader and the captured response is still the current one.
 */
internal class DirectTransfer {
    class Response(val call: Call, val owner: Thread)
    private val current = AtomicReference<Response?>()

    @Volatile var replayWindow: Any? = null
    @Volatile var hitWindow: Any? = null
    private val coldIntent = AtomicLong()

    fun armColdSeek(eligible: Boolean) {
        coldIntent.set(if (eligible) System.nanoTime() else 0L)
    }

    fun takeColdSeek(): Boolean {
        val armedAt = coldIntent.getAndSet(0L)
        return armedAt != 0L && System.nanoTime() - armedAt in 0L..500_000_000L
    }

    fun opened(call: Call) = Response(call, Thread.currentThread()).also(current::set)
    fun closed(response: Response) {
        current.compareAndSet(response, null)
    }

    fun snapshot(): Response? = current.get()

    fun cancelInterrupted(previous: Response) {
        if (previous === current.get() && previous.owner.isInterrupted) previous.call.cancel()
    }
}

internal fun playbackDataSourceFactory(
    client: OkHttpClient,
    link: PlaybackLink,
    mediaVersion: () -> Long = { 0L },
    transfer: DirectTransfer? = null,
): DataSource.Factory {
    val network = playbackNetworkFactory(client, link, transfer)
    return DataSource.Factory { SeekRangeDataSource(network.createDataSource(), mediaVersion) }
}

// The unbuffered transport is also the control in the repeated-range workload.
internal fun playbackNetworkFactory(
    client: OkHttpClient,
    link: PlaybackLink,
    transfer: DirectTransfer? = null,
): DataSource.Factory {
    val okClient = client.newBuilder()
        .cache(null) // Do not use the REST disk cache for streaming ranges.
        .readTimeout(15, TimeUnit.SECONDS)
        .addInterceptor { chain ->
            val request = chain.request()
            val source = when {
                // HLS may wait for a transcode slot plus the first fragment.
                request.url.encodedPath.endsWith("/hls/playlist") -> chain.withReadTimeout(45, TimeUnit.SECONDS)
                // Direct Range reads can resume at the exact failed byte.
                // Bound silence, not total time: slow transfers can keep moving.
                request.url.encodedPath.endsWith("/media/stream") -> chain
                    .withReadTimeout(5, TimeUnit.SECONDS)
                else -> chain
            }
            source.proceed(request)
        }
        .build()
    return DataSource.Factory {
        // Each source owns only its in-flight call. Other players and HLS
        // tracks can share the dispatcher and connection pool safely.
        var current: Call? = null
        var candidate: ColdSeek? = null
        val calls = object : Call.Factory {
            override fun newCall(request: Request): Call {
                val plan = candidate
                candidate = null
                return (plan?.create(okClient, request) ?: okClient.newCall(request)).also { current = it }
            }
        }
        val source = OkHttpDataSource.Factory(calls).setUserAgent("LocalMediaHub").createDataSource()
        object : SeekNetwork, HttpDataSource by source {
            override val gestures = transfer
            private var sampleStartNs = 0L
            private var sampleBytes = 0L
            private var canOverlap = false
            private var attempted = false

            override fun prepareColdSeek(range: ColdSeek) {
                // Previous single-stream speed cannot prove there is spare
                // aggregate bandwidth. Limit the extra request to once per source.
                if (canOverlap && !attempted) {
                    attempted = true
                    candidate = range
                }
            }

            private var remaining = 0L
            private var tracked: DirectTransfer.Response? = null

            // Kotlin delegation skips this Java default method (empty headers).
            override fun getResponseHeaders() = source.responseHeaders

            override fun open(dataSpec: DataSpec): Long {
                link.awaitNetwork()
                val started = System.nanoTime()
                sampleStartNs = 0L
                sampleBytes = 0L
                canOverlap = false
                val plan = candidate
                val length = try {
                    source.open(dataSpec)
                } catch (failure: java.io.IOException) {
                    if (plan != null) {
                        current?.cancel()
                        plan.finishOpen(success = false)
                    }
                    throw failure
                }
                plan?.finishOpen(success = true)
                if (source.responseCode == 206 && source.uri == dataSpec.uri && dataSpec.isOpenDirectRange()) {
                    val opened = System.nanoTime()
                    if (gestures != null && !attempted && opened - started >= 100_000_000L) sampleStartNs = opened
                    remaining = length
                    if (length > 256 * 1024) tracked = current?.let { transfer?.opened(it) }
                }
                return length
            }

            override fun read(buffer: ByteArray, offset: Int, length: Int): Int {
                val count = source.read(buffer, offset, length)
                if (sampleStartNs != 0L && count > 0) {
                    sampleBytes += count
                    if (sampleBytes >= 256 * 1024) {
                        // With a shared bottleneck even half the measured rate
                        // should deliver the head in roughly 650 ms or less.
                        canOverlap = canOverlapSeek(sampleBytes, System.nanoTime() - sampleStartNs)
                        sampleStartNs = 0L
                    }
                }
                if (count == C.RESULT_END_OF_INPUT) remaining = 0
                else if (remaining > 0) remaining -= count
                return count
            }

            override fun close() {
                candidate = null
                tracked?.let { transfer?.closed(it) }
                tracked = null
                // Closing a long HTTP/1.1 body can spend 100 ms draining
                // obsolete bytes before the loader can open the next seek.
                // Let short tails finish normally for connection reuse.
                try {
                    if (remaining > 256 * 1024) current?.cancel()
                } finally {
                    remaining = 0
                    current = null
                    source.close()
                }
            }
        }
    }
}
