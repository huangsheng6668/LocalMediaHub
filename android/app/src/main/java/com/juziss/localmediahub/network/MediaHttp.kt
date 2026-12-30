package com.juziss.localmediahub.network

import com.google.gson.Gson
import com.google.gson.JsonParseException
import com.google.gson.JsonParser
import com.juziss.localmediahub.R
import java.io.IOException
import java.lang.reflect.Type
import java.net.ConnectException
import java.net.SocketTimeoutException
import java.net.UnknownHostException
import kotlin.coroutines.resumeWithException
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import okhttp3.Call
import okhttp3.Callback
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import okhttp3.ResponseBody
import okio.Buffer
import okio.ForwardingSource
import okio.buffer

/** Shared request execution. Callers provide explicit Gson types to preserve generics under R8. */
internal class MediaHttp(
    private val client: OkHttpClient,
    private val config: ServerConfig,
    // Includes unpaged recursive catalogs and books with no chapter markers.
    private val maxJsonBytes: Long = 64L * 1024 * 1024,
) {
    private val gson = Gson()
    private val jsonMedia = "application/json; charset=utf-8".toMediaType()

    // Candidate servers are untrusted until the connection succeeds. Neither a
    // discovery response nor a redirect can authorize a different pairing host.
    private val publicClient by lazy {
        client.newBuilder()
            .apply { interceptors().removeAll { it is AuthInterceptor } }
            .cache(null)
            .followRedirects(false)
            .followSslRedirects(false)
            .build()
    }

    val serverVersion: Long get() = config.mediaVersion

    fun url(route: String): String = "${config.getBaseUrl()}/api/v1/$route"

    suspend fun <T> get(route: String, type: Type, forceNetwork: Boolean = false): NetworkResult<T> =
        networkResult { getOrThrow(route, type, forceNetwork) }

    /** Used by callers that need to distinguish transport failures from server responses. */
    suspend fun <T> getOrThrow(route: String, type: Type, forceNetwork: Boolean = false): T {
        val builder = Request.Builder().url(url(route))
        if (forceNetwork) builder.header("Cache-Control", "no-cache")
        return execute(builder.build()) { it.decode(type) }
    }

    suspend fun <T> post(
        route: String,
        payload: Any,
        type: Type,
        expectedServerVersion: Long? = null,
    ): NetworkResult<T> = networkResult {
        val builder = Request.Builder().url(url(route))
        val body = withContext(Dispatchers.Default) { gson.toJson(payload).toRequestBody(jsonMedia) }
        // A debounced batch must not send paths from the old library to a newly paired server.
        if (expectedServerVersion != null && serverVersion != expectedServerVersion) {
            throw IOException("media connection changed")
        }
        execute(builder.post(body).build()) { it.decode<T>(type) }
    }

    suspend fun empty(route: String, method: String, payload: Any? = null): NetworkResult<Unit> =
        networkResult {
            val body = payload?.let { gson.toJson(it).toRequestBody(jsonMedia) }
            execute(Request.Builder().url(url(route)).method(method, body).build(), readError = true) { Unit }
        }

    suspend fun health(baseUrl: String = config.getBaseUrl()): NetworkResult<Map<String, String>> = networkResult {
        val request = Request.Builder().url("$baseUrl/api/v1/health").build()
        execute(request, publicClient) { mapOf("status" to "ok") }
    }

    suspend fun pairing(baseUrl: String = config.getBaseUrl()): String? = try {
        val request = Request.Builder().url("$baseUrl/api/v1/pair").post("".toRequestBody(null)).build()
        execute(request, publicClient) { it.limitedSource(16 * 1024L).readUtf8() }
    } catch (e: CancellationException) {
        throw e
    } catch (_: Exception) {
        null
    }

    private suspend fun <T> execute(
        request: Request,
        http: OkHttpClient = client,
        readError: Boolean = false,
        parse: (ResponseBody) -> T,
    ): T = http.newCall(request).awaitResult { response ->
        response.use {
            if (!it.isSuccessful) {
                val detail = if (readError) it.body?.errorDetail() else null
                throw HttpStatusException(it.code, detail)
            }
            parse(it.body ?: throw InvalidResponse())
        }
    }

    /** The download worker owns a successful body, including the 416 response. */
    suspend fun <T> stream(
        url: String,
        offset: Long? = null,
        accept: (ResponseBody, Int) -> T,
    ): NetworkResult<T> = networkResult {
        val builder = Request.Builder().url(url)
        if (offset != null && offset > 0) builder.header("Range", "bytes=$offset-")
        client.newCall(builder.build()).awaitResult { response ->
            val valid = if (offset == null) response.isSuccessful
                        else response.code == 200 || response.code == 206 || response.code == 416
            if (!valid) throw HttpStatusException(response.code)
            accept(response.body ?: throw InvalidResponse(), response.code)
        }
    }

    // Parse directly from the decompressed source. Avoid duplicating the entire
    // directory/chapter as a String in memory before building the model.
    private fun <T> ResponseBody.decode(type: Type): T = try {
        gson.fromJson<T>(limitedSource(maxJsonBytes).inputStream().reader(Charsets.UTF_8), type)
            ?: throw InvalidResponse()
    } catch (e: JsonParseException) {
        // Gson wraps body read failures in JsonSyntaxException. Preserve a real
        // network timeout so it still qualifies for the offline transport.
        val cause = e.cause
        if (cause is SocketTimeoutException || cause is java.net.SocketException) throw cause
        throw e
    }

    private fun ResponseBody.errorDetail(): String? = try {
        JsonParser.parseString(limitedSource(4 * 1024L).readUtf8()).asJsonObject.get("error")?.asString
    } catch (_: Exception) {
        null // Malformed or oversized details must never mask the HTTP status.
    }
}

/**
 * Keep cancellation attached through header wait AND body decoding on OkHttp's
 * dispatcher. On a successful stream handoff, a canceled continuation may
 * never reach DownloadWorker, in which case we still own and close the body.
 */
private suspend fun <T> Call.awaitResult(read: (Response) -> T): T = suspendCancellableCoroutine { continuation ->
    continuation.invokeOnCancellation { cancel() }
    enqueue(object : Callback {
        override fun onFailure(call: Call, e: IOException) {
            continuation.resumeWithException(e)
        }

        override fun onResponse(call: Call, response: Response) {
            if (!continuation.isActive) {
                response.close()
                return
            }
            val result = try {
                read(response)
            } catch (e: Exception) {
                response.close()
                continuation.resumeWithException(e)
                return
            }
            continuation.resume(result) { _, _, _ -> response.close() }
        }
    })
}

/** Content-Length can be absent or refer to compressed bytes. Enforce the actual read budget too. */
private fun ResponseBody.limitedSource(limit: Long): okio.BufferedSource {
    if (contentLength() > limit) throw InvalidResponse()
    return object : ForwardingSource(source()) {
        var remaining = limit
        override fun read(sink: Buffer, byteCount: Long): Long {
            val count = super.read(sink, minOf(byteCount, remaining + 1))
            if (count > remaining) throw InvalidResponse()
            if (count > 0L) remaining -= count
            return count
        }
    }.buffer()
}

private class InvalidResponse : Exception()

private class HttpStatusException(val code: Int, detail: String? = null) :
    Exception(detail ?: "Server returned $code")

internal suspend fun <T> networkResult(block: suspend () -> T): NetworkResult<T> = try {
    NetworkResult.Success(block())
} catch (e: Exception) {
    e.asNetworkError()
}

internal fun Exception.asNetworkError(): NetworkResult.Error = when (this) {
    is CancellationException -> throw this
    is HttpStatusException -> NetworkResult.Error(message.orEmpty(), code)
    is ConnectException -> NetworkResult.Error(
        "Cannot connect to server. Check IP and port.", userMessageRes = R.string.error_cannot_connect,
    )
    is SocketTimeoutException -> NetworkResult.Error("Connection timed out.", userMessageRes = R.string.error_timeout)
    is UnknownHostException -> NetworkResult.Error(
        "Unknown host. Check the server address.", userMessageRes = R.string.error_unknown_host,
    )
    is JsonParseException, is InvalidResponse -> NetworkResult.Error("Invalid or oversized server response.")
    else -> NetworkResult.Error("Request failed.")
}

internal inline fun <T, R> NetworkResult<T>.mapSuccess(transform: (T) -> R): NetworkResult<R> = when (this) {
    is NetworkResult.Success -> NetworkResult.Success(transform(data))
    is NetworkResult.Error -> this
    NetworkResult.Loading -> NetworkResult.Loading
}
