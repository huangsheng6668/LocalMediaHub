package com.juziss.localmediahub.ui.screen

import androidx.media3.datasource.HttpDataSource
import java.io.IOException
import java.io.InterruptedIOException
import okhttp3.Call
import okhttp3.Callback
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.ResponseBody.Companion.asResponseBody
import okio.Buffer
import okio.ForwardingSource
import okio.buffer

/** Only a validated miss can nominate the next open. Loader-thread confined. */
internal interface SeekNetwork : HttpDataSource {
    val gestures: DirectTransfer?
    fun prepareColdSeek(range: ColdSeek)
}

internal const val COLD_HEAD_BYTES = 144 * 1024L

internal fun canOverlapSeek(bytes: Long, elapsedNs: Long): Boolean =
    bytes >= 256 * 1024L && elapsedNs > 0 &&
        bytes.toDouble() / elapsedNs >= 2 * COLD_HEAD_BYTES / 650_000_000.0

/** Two adjacent ranges, both pinned to the already observed resource. */
internal class ColdSeek(
    private val start: Long,
    private val total: Long,
    private val modified: String,
    private val stillCurrent: () -> Boolean,
) {
    private val cut = start + COLD_HEAD_BYTES

    // If the Media3 loader leaves future.get() on interrupt, its callback
    // may still receive a response. Only close an unclaimed body here.
    private var abandoned = false
    private var unclaimed: Response? = null

    fun finishOpen(success: Boolean) {
        val result = synchronized(this) {
            abandoned = !success
            unclaimed.also { unclaimed = null }
        }
        if (!success) result?.close()
    }

    private fun deliver(call: Call, downstream: Callback, response: Response) {
        synchronized(this) {
            if (abandoned) return response.close()
            unclaimed = response
        }
        downstream.onResponse(call, response)
    }

    fun create(client: OkHttpClient, request: Request): Call {
        if (!stillCurrent()) throw InterruptedIOException("Media session changed during seek")
        if (request.header("Range") != "bytes=$start-") return client.newCall(request)
        fun part(range: String) = client.newCall(request.newBuilder()
            .header("Range", "bytes=$range")
            .header("If-Unmodified-Since", modified)
            .build())
        return PairCall(request, part("$start-${cut - 1}"), part("$cut-"))
    }

    // OkHttpDataSource uses enqueue. Neither callback waits for a dispatcher
    // slot, and no worker thread or second payload cache is owned by the player.
    private inner class PairCall(
        private val original: Request,
        private val head: Call,
        private val tail: Call,
    ) : Call by head, Callback {
        private lateinit var downstream: Callback
        private var pending: Response? = null
        private var finished = false

        override fun request() = original
        override fun clone(): Call = PairCall(original, head.clone(), tail.clone())
        override fun execute(): Response = throw UnsupportedOperationException("Asynchronous media requests only")
        override fun enqueue(responseCallback: Callback) {
            downstream = responseCallback
            head.enqueue(this)
            tail.enqueue(this)
        }

        override fun cancel() {
            head.cancel()
            tail.cancel()
            if (::downstream.isInitialized) onFailure(this, InterruptedIOException("Cancelled seek"))
        }

        override fun onFailure(call: Call, e: IOException) {
            val abandoned = synchronized(this) {
                if (finished) return
                finished = true
                pending.also { pending = null }
            }
            head.cancel()
            tail.cancel()
            abandoned?.close()
            downstream.onFailure(this, e)
        }

        override fun onResponse(call: Call, response: Response) {
            val first = call === head
            val from = if (first) start else cut
            val until = if (first) cut else total
            if (isCanceled()) {
                onFailure(call, IOException("Cancelled seek"))
                response.close()
                return
            }
            if (!response.isSuccessful) {
                // Let Media3 handle the real status, including 401/412/503.
                synchronized(this) {
                    if (finished) return response.close()
                    finished = true
                    (if (first) tail else head).cancel()
                    pending?.close()
                    pending = null
                }
                deliver(this, downstream, response)
                return
            }
            if (response.code != 206 || response.request.url != original.url ||
                response.body?.contentLength() != until - from ||
                response.headers("Content-Range") != listOf("bytes $from-${until - 1}/$total") ||
                response.headers("Last-Modified") != listOf(modified) ||
                response.header("Content-Encoding") != null ||
                response.cacheControl.noStore || response.cacheControl.noCache || !stillCurrent()
            ) {
                onFailure(call, IOException("Invalid seek range"))
                response.close()
                return
            }
            val other = synchronized(this) {
                if (finished) return response.close()
                val previous = pending
                if (previous == null) {
                    pending = response
                    return
                }
                pending = null
                finished = true
                previous
            }
            val prefix = if (first) response else other
            val suffix = if (first) other else response
            if (prefix.headers("ETag") != suffix.headers("ETag") || !stillCurrent()) {
                cancel()
                prefix.close()
                suffix.close()
                downstream.onFailure(this, IOException("Seek resource changed"))
                return
            }
            val firstBody = checkNotNull(prefix.body)
            val secondBody = checkNotNull(suffix.body)
            val joined = object : ForwardingSource(firstBody.source()) {
                var remaining = COLD_HEAD_BYTES
                override fun read(sink: Buffer, byteCount: Long): Long {
                    if (remaining == 0L) return secondBody.source().read(sink, byteCount)
                    val n = super.read(sink, minOf(byteCount, remaining))
                    if (n < 0) throw IOException("Truncated seek prefix")
                    remaining -= n
                    if (remaining == 0L) firstBody.close()
                    return n
                }
                override fun close() {
                    try {
                        firstBody.close()
                    } finally {
                        secondBody.close()
                    }
                }
            }
            val result = prefix.newBuilder().request(original)
                .header("Content-Length", (total - start).toString())
                .header("Content-Range", "bytes $start-${total - 1}/$total")
                .body(joined.buffer().asResponseBody(firstBody.contentType(), total - start))
                .build()
            deliver(this, downstream, result)
        }
    }
}
