package com.juziss.localmediahub.data

import com.google.gson.Gson
import com.google.gson.JsonParseException
import com.juziss.localmediahub.ble.BleConnState
import com.juziss.localmediahub.ble.BleController
import com.juziss.localmediahub.ble.BleDegradedState
import com.juziss.localmediahub.ble.BleTransportFallback
import com.juziss.localmediahub.network.MediaHttp
import com.juziss.localmediahub.network.NetworkResult
import com.juziss.localmediahub.network.asNetworkError
import java.io.IOException
import java.lang.reflect.Type
import java.net.ProtocolException
import javax.net.ssl.SSLException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withContext
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow

/** Transport policy for read-only endpoints supported by both HTTP and the BLE peer. */
internal class MediaFailover(
    private val http: MediaHttp,
    private val controller: BleController,
    private val fallback: BleTransportFallback,
) {
    private val gson = Gson()
    private val degraded = MutableStateFlow(false)
    private val deliveries = MutableSharedFlow<Unit>(extraBufferCapacity = 1)
    val isBleDegraded = degraded.asStateFlow()
    val bleDegradedEvents = deliveries.asSharedFlow()
    val connected get() = controller.connectionState.value == BleConnState.CONNECTED

    private fun recordDelivery(viaBle: Boolean) {
        degraded.value = viaBle
        BleDegradedState.setBleDegraded(viaBle)
        if (viaBle) deliveries.tryEmit(Unit)
    }

    suspend fun <T : Any> get(
        route: String,
        type: Type,
        endpoint: Byte,
        path: String = "",
        forceNetwork: Boolean = false,
    ): NetworkResult<T> = read<T>(route, type, forceNetwork) { fetch(endpoint, path, 0, type) }

    /**
     * The cache can skip radio traffic only when HTTP is already unavailable.
     * A server error or decoding failure never selects a second transport.
     */
    suspend fun <T : Any> read(
        route: String,
        type: Type,
        forceNetwork: Boolean = false,
        cached: () -> T? = { null },
        onHttp: (T) -> Unit = {},
        viaBle: suspend () -> T?,
    ): NetworkResult<T> {
        val version = http.serverVersion
        val error = if (connected && !BleDegradedState.httpAllowed(System.currentTimeMillis())) {
            cached()?.let { return NetworkResult.Success(it) }
            NetworkResult.Error("HTTP fast path blocked (no Wi-Fi / breaker open) and BLE transfer failed")
        } else {
            val result = try {
                http.getOrThrow<T>(route, type, forceNetwork)
            } catch (e: IOException) {
                currentCoroutineContext().ensureActive()
                if (e is SSLException || e is ProtocolException || version != http.serverVersion) {
                    return e.asNetworkError()
                }
                BleDegradedState.httpBlockedUntilMs = System.currentTimeMillis() + BleDegradedState.HTTP_BACKOFF_MS
                return recover(e.asNetworkError(), viaBle)
            } catch (e: Exception) {
                return e.asNetworkError()
            }
            if (version != http.serverVersion) return NetworkResult.Error("Server changed.")
            BleDegradedState.httpBlockedUntilMs = 0L
            recordDelivery(false)
            onHttp(result)
            return NetworkResult.Success(result)
        }
        return recover(error, viaBle)
    }

    private suspend fun <T : Any> recover(error: NetworkResult.Error, viaBle: suspend () -> T?): NetworkResult<T> {
        if (!connected) return error
        val value = viaBle() ?: return error
        recordDelivery(true)
        return NetworkResult.Success(value)
    }

    suspend fun <T> fetch(endpoint: Byte, path: String, index: Int, type: Type, offset: Int? = null): T? {
        val server = http.serverVersion
        val link = controller.linkVersion
        fun active() = connected && server == http.serverVersion && link == controller.linkVersion
        if (index !in 0..0xFFFF || (offset ?: 0) !in 0..0xFFFF) return null
        val json = fallback.fetchJson(endpoint, path, index) {
            // Recheck after waiting for the shared GATT transfer slot.
            if (!active() || !controller.requestApi(endpoint, path, index, offset ?: 0)) {
                throw IOException("BLE dispatch failed")
            }
        } ?: return null
        val decoded = withContext(Dispatchers.Default) {
            try {
                gson.fromJson<T>(json, type)
            } catch (_: JsonParseException) {
                null
            }
        }
        return decoded.takeIf { active() }
    }
}
