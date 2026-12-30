package com.juziss.localmediahub.ui.screen

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import java.io.InterruptedIOException
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.update

/**
 * Park only the Media3 loader thread, before acquiring an OkHttp connection.
 * A new seek cancels the old load by interruption. Losing a LAN does not
 * recreate a player, reset the requested byte position, or override a pause.
 */
internal class PlaybackLink(private val graceMs: Long = 8_000L) {
    private class Outage(val deadlineNs: Long) {
        val ready = CountDownLatch(1)
    }

    @Volatile private var offline: Outage? = null
    @Volatile private var closed = false
    private val blocked = MutableStateFlow(0)
    val waiters: StateFlow<Int> = blocked

    @Synchronized
    fun setAvailable(available: Boolean) {
        if (closed) return
        if (available) {
            val previous = offline
            offline = null
            previous?.ready?.countDown()
        } else if (offline == null) {
            offline = Outage(System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(graceMs))
        }
    }

    @Synchronized
    fun close() {
        closed = true
        offline?.ready?.countDown()
        offline = null
    }

    fun awaitNetwork() {
        while (true) {
            val outage = offline
            if (closed || Thread.currentThread().isInterrupted) throw InterruptedIOException("playback cancelled")
            if (outage == null) return
            val remaining = outage.deadlineNs - System.nanoTime()
            // Fail open once per outage. Missed callbacks or other transports
            // must never strand a load behind an unavailable LAN.
            if (remaining <= 0) return
            blocked.update { it + 1 }
            try {
                outage.ready.await(remaining, TimeUnit.NANOSECONDS)
            } catch (e: InterruptedException) {
                Thread.currentThread().interrupt()
                throw InterruptedIOException("playback cancelled").apply { initCause(e) }
            } finally {
                blocked.update { it - 1 }
            }
        }
    }
}

/** A home LAN can be usable without Android's internet validation. */
internal fun observePlaybackLink(context: Context, link: PlaybackLink): (() -> Unit)? {
    val manager = context.getSystemService(ConnectivityManager::class.java) ?: return null
    val request = NetworkRequest.Builder()
        .addTransportType(NetworkCapabilities.TRANSPORT_WIFI)
        .addTransportType(NetworkCapabilities.TRANSPORT_ETHERNET)
        .build()
    val callback = object : ConnectivityManager.NetworkCallback() {
        private val active = mutableSetOf<Network>()
        override fun onAvailable(network: Network) {
            active.add(network)
            link.setAvailable(true)
        }

        override fun onLost(network: Network) {
            if (active.remove(network) && active.isEmpty()) link.setAvailable(false)
        }
    }
    try {
        if (manager.activeNetwork == null) link.setAvailable(false)
        manager.registerNetworkCallback(request, callback)
    } catch (_: RuntimeException) {
        // A permission failure or the platform callback cap must not break playback.
        link.setAvailable(true)
        return null
    }
    return { runCatching { manager.unregisterNetworkCallback(callback) } }
}
