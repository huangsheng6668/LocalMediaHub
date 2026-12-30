package com.juziss.localmediahub.network

import com.google.gson.Gson
import com.google.gson.JsonParser
import com.juziss.localmediahub.R
import java.lang.reflect.Type
import java.net.ConnectException
import java.net.SocketTimeoutException
import java.net.UnknownHostException
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import okhttp3.ResponseBody

/** Shared request execution. Callers provide explicit Gson types to preserve generics under R8. */
internal class MediaHttp(private val client: OkHttpClient, private val config: ServerConfig) {
    private val gson = Gson()
    private val jsonMedia = "application/json; charset=utf-8".toMediaType()

    fun url(route: String): String = "${config.getBaseUrl()}/api/v1/$route"

    suspend fun <T> get(route: String, type: Type, forceNetwork: Boolean = false): NetworkResult<T> =
        networkResult { getOrThrow(route, type, forceNetwork) }

    /** Used by callers that need to distinguish transport failures from server responses. */
    suspend fun <T> getOrThrow(route: String, type: Type, forceNetwork: Boolean = false): T =
        execute({
            val builder = Request.Builder().url(url(route))
            if (forceNetwork) builder.header("Cache-Control", "no-cache")
            builder.build()
        }) { gson.fromJson(it.body?.string(), type) }

    suspend fun <T> post(route: String, payload: Any, type: Type): NetworkResult<T> = networkResult {
        execute({
            Request.Builder().url(url(route)).post(gson.toJson(payload).toRequestBody(jsonMedia)).build()
        }) { gson.fromJson<T>(it.body?.string(), type) }
    }

    suspend fun empty(route: String, method: String, payload: Any? = null): NetworkResult<Unit> =
        networkResult {
            execute({
                val body = payload?.let { gson.toJson(it).toRequestBody(jsonMedia) }
                Request.Builder().url(url(route)).method(method, body).build()
            }, readError = true) { Unit }
        }

    suspend fun health(): NetworkResult<Map<String, String>> = networkResult {
        execute({ Request.Builder().url(url("health")).build() }) { mapOf("status" to "ok") }
    }

    suspend fun pairing(): String? = try {
        execute({ Request.Builder().url(url("pair")).post("".toRequestBody(null)).build() }) {
            it.body?.string()
        }
    } catch (e: CancellationException) {
        throw e
    } catch (_: Exception) {
        null
    }

    private suspend fun <T> execute(
        request: () -> Request,
        readError: Boolean = false,
        parse: (Response) -> T,
    ): T = withContext(Dispatchers.IO) {
        client.newCall(request()).execute().use { response ->
            if (!response.isSuccessful) {
                val detail = if (readError) try {
                    JsonParser.parseString(response.body?.string()).asJsonObject.get("error")?.asString
                } catch (_: Exception) { null } else null
                throw HttpStatusException(response.code, detail)
            }
            parse(response)
        }
    }

    /** The download worker owns a successful body, including the 416 response. */
    suspend fun <T> stream(
        url: String,
        offset: Long? = null,
        accept: (ResponseBody, Int) -> T,
    ): NetworkResult<T> = networkResult {
        withContext(Dispatchers.IO) {
            val builder = Request.Builder().url(url)
            if (offset != null && offset > 0) builder.header("Range", "bytes=$offset-")
            val response = client.newCall(builder.build()).execute()
            val valid = if (offset == null) response.isSuccessful
                        else response.code == 200 || response.code == 206 || response.code == 416
            val body = response.body
            if (!valid || body == null) {
                response.close()
                throw HttpStatusException(response.code)
            }
            accept(body, response.code)
        }
    }
}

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
    else -> NetworkResult.Error(message ?: "An unexpected error occurred.")
}

internal inline fun <T, R> NetworkResult<T>.mapSuccess(transform: (T) -> R): NetworkResult<R> = when (this) {
    is NetworkResult.Success -> NetworkResult.Success(transform(data))
    is NetworkResult.Error -> this
    NetworkResult.Loading -> NetworkResult.Loading
}
