package com.juziss.localmediahub.data

import com.google.gson.reflect.TypeToken
import com.juziss.localmediahub.network.MediaHttp
import com.juziss.localmediahub.network.NetworkResult
import com.juziss.localmediahub.network.ServerConfig
import com.juziss.localmediahub.network.mapSuccess
import javax.inject.Inject
import javax.inject.Singleton
import okhttp3.OkHttpClient

/** A peripheral discovered by the PC's BLE Central. */
data class BleDevice(val id: String, val name: String, val rssi: Int)

/**
 * BLE control messages travel over HTTP. Leave authentication to the shared
 * origin-scoped interceptor, including when the server changes mid-request.
 * These small JSON replies are independent of GATT media transfers.
 */
@Singleton
class BleApi @Inject constructor(
    client: OkHttpClient,
    private val serverConfig: ServerConfig,
) {
    private val http = MediaHttp(client, serverConfig, maxJsonBytes = 1024 * 1024L)
    private val replyType = object : TypeToken<Map<String, Any?>>() {}.type

    private suspend fun request(
        route: String,
        payload: Map<String, String>? = null,
    ): NetworkResult<Map<String, Any?>> {
        val version = http.serverVersion
        if (!serverConfig.isInitialized()) return NetworkResult.Error("未连接服务器")
        val result: NetworkResult<Map<String, Any?>> = if (payload == null) {
            http.get(route, replyType, forceNetwork = true)
        } else {
            http.post(route, payload, replyType)
        }
        if (result is NetworkResult.Success) {
            if (version != http.serverVersion) return NetworkResult.Error("服务器已切换")
            // BLE unavailability and device errors use HTTP 200 plus "error".
            val message = result.data["error"] as? String
            if (!message.isNullOrBlank()) return NetworkResult.Error(message)
        }
        return result
    }

    suspend fun scan(): NetworkResult<List<BleDevice>> = request("ble/scan").mapSuccess { reply ->
        (reply["devices"] as? List<*>).orEmpty().mapNotNull { entry ->
            val device = entry as? Map<*, *> ?: return@mapNotNull null
            val id = (device["id"] ?: device["ID"]) as? String ?: return@mapNotNull null
            BleDevice(
                id = id,
                name = (device["name"] ?: device["Name"]) as? String ?: "",
                rssi = ((device["rssi"] ?: device["RSSI"]) as? Number)?.toInt() ?: 0,
            )
        }
    }

    suspend fun connect(id: String): NetworkResult<Boolean> =
        request("ble/connect", mapOf("id" to id)).mapSuccess { it["connected"] == true }

    suspend fun send(payload: String): NetworkResult<String?> =
        request("ble/send", mapOf("payload" to payload)).mapSuccess { it["echo"] as? String }
}
