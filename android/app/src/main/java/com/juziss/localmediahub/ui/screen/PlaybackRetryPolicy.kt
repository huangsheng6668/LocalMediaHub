package com.juziss.localmediahub.ui.screen

import androidx.media3.common.C
import androidx.media3.common.PlaybackException
import androidx.media3.datasource.HttpDataSource
import androidx.media3.exoplayer.upstream.DefaultLoadErrorHandlingPolicy
import androidx.media3.exoplayer.upstream.LoadErrorHandlingPolicy
import java.io.EOFException
import java.io.IOException
import java.io.InterruptedIOException
import java.net.SocketException
import java.net.SocketTimeoutException
import java.net.UnknownHostException
import javax.net.ssl.SSLException
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.flow.update

private const val RETRIES_PER_LOAD = 2

/**
 * Media3 owns the load, its byte offset and cancellation. Do not recreate the
 * player or force play() when the network returns. HLS playlist and segment
 * loads can overlap, so their retry indicators are cleared independently.
 */
internal class PlaybackRetryPolicy(private val local: Boolean) :
    DefaultLoadErrorHandlingPolicy(RETRIES_PER_LOAD) {
    private val pending = MutableStateFlow<Set<Long>>(emptySet())
    val reconnecting = pending.map { it.isNotEmpty() }.distinctUntilChanged()

    override fun getRetryDelayMsFor(info: LoadErrorHandlingPolicy.LoadErrorInfo): Long {
        val delayMs = playbackRetryDelayMs(info.exception, info.errorCount, local)
        val id = info.loadEventInfo.loadTaskId
        if (delayMs != C.TIME_UNSET) pending.update { it + id } else onLoadTaskConcluded(id)
        return delayMs
    }

    override fun onLoadTaskConcluded(loadTaskId: Long) {
        pending.update { if (loadTaskId in it) it - loadTaskId else it }
    }
}

internal fun playbackRetryDelayMs(error: IOException, count: Int, local: Boolean): Long {
    if (local || count !in 1..RETRIES_PER_LOAD) return C.TIME_UNSET
    val backoff = if (count == 1) 800L else 2_000L
    val causes = generateSequence<Throwable>(error) { it.cause }
    val httpError = causes.filterIsInstance<HttpDataSource.InvalidResponseCodeException>().firstOrNull()
    if (httpError != null) {
        // Never repeat authentication, missing-file or rate-limited requests.
        when (httpError.responseCode) {
            408, 500, 502, 503, 504 -> Unit
            else -> return C.TIME_UNSET
        }
        val retryAfter = httpError.headerFields.entries
            .firstOrNull { it.key.equals("Retry-After", ignoreCase = true) }?.value?.firstOrNull()
            ?: return backoff
        // A server may ask for more time than an interactive player should wait.
        // Stop rather than sending a request earlier than it requested.
        val seconds = retryAfter.trim().toLongOrNull()?.takeIf { it in 0..30 } ?: return C.TIME_UNSET
        return maxOf(backoff, seconds * 1_000L)
    }
    if (causes.any { it is SSLException || (it is InterruptedIOException && it !is SocketTimeoutException) }) {
        return C.TIME_UNSET
    }
    val temporary = causes.any {
        it is SocketTimeoutException || it is SocketException || it is UnknownHostException || it is EOFException ||
            (it is HttpDataSource.HttpDataSourceException &&
                (it.reason == PlaybackException.ERROR_CODE_IO_NETWORK_CONNECTION_FAILED ||
                    it.reason == PlaybackException.ERROR_CODE_IO_NETWORK_CONNECTION_TIMEOUT))
    }
    return if (temporary) backoff else C.TIME_UNSET
}
