package com.juziss.localmediahub.data

import coil3.ImageLoader
import coil3.Uri
import coil3.decode.DataSource
import coil3.decode.ImageSource
import coil3.disk.DiskCache
import coil3.fetch.Fetcher
import coil3.fetch.SourceFetchResult
import coil3.request.Options
import com.juziss.localmediahub.network.MediaHttp
import com.juziss.localmediahub.network.NetworkResult
import com.juziss.localmediahub.network.ServerConfig
import java.io.IOException
import java.util.Base64
import java.util.UUID
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withPermit
import kotlinx.coroutines.withTimeoutOrNull
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import okhttp3.OkHttpClient
import okio.Buffer
import okio.FileSystem

private const val MAX_BATCH = 64 // server/internal/server/handler/media.go
private const val TIMEOUT_MS = 10_000L

/**
 * Coil maps URL strings to Uri before selecting fetchers. Intercept only this
 * server's thumbnail route and preserve the URL revision (mtime) in cache keys.
 */
class BatchThumbnailFetcherFactory(
    client: OkHttpClient,
    private val config: ServerConfig,
) : Fetcher.Factory<Uri> {
    private val http = MediaHttp(client, config, maxJsonBytes = 24L * 1024 * 1024)
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val permits = Semaphore(2)
    private val session = UUID.randomUUID()
    private val flights = LinkedHashMap<Key, Flight>()
    private var scheduled = false

    private data class Key(val version: Long, val url: String, val path: String)
    private class Flight(val key: Key) {
        val result = CompletableDeferred<ByteArray?>()
        var consumers = 0
        var dispatched = false
    }

    override fun create(data: Uri, options: Options, imageLoader: ImageLoader): Fetcher? {
        val url = data.toString()
        val version = config.mediaVersion
        val base = config.getBaseUrl()
        if (base.isEmpty() || !url.startsWith("$base/api/v1/media/thumbnail?")) return null
        val path = url.toHttpUrlOrNull()?.queryParameter("path")?.takeIf { it.isNotBlank() } ?: return null
        val key = Key(version, url, path)
        // Never persist a bearer token. Private entries can only be reused
        // within the same loader and connection generation.
        val namespace = if (config.getTokenSnapshot().isEmpty()) "public" else "$session-$version"
        val diskKey = "thumbnail-$namespace-$url"
        return Fetcher {
            checkCurrent(version)
            val disk = imageLoader.diskCache
            if (options.diskCachePolicy.readEnabled) {
                val snapshot = try { disk?.openSnapshot(diskKey) } catch (_: IOException) { null }
                if (snapshot != null && disk != null) {
                    if (config.mediaVersion != version) {
                        snapshot.close()
                        throw IOException("thumbnail connection changed")
                    }
                    val source = ImageSource(snapshot.data, disk.fileSystem, diskKey, snapshot)
                    return@Fetcher SourceFetchResult(source, "image/jpeg", DataSource.DISK)
                }
            }
            if (!options.networkCachePolicy.readEnabled) throw IOException("thumbnail unavailable offline")
            val bytes = awaitThumbnail(key) ?: throw IOException("thumbnail unavailable")
            checkCurrent(version)
            if (options.diskCachePolicy.writeEnabled) disk?.writeThumbnail(diskKey, bytes)
            SourceFetchResult(ImageSource(Buffer().write(bytes), FileSystem.SYSTEM), "image/jpeg", DataSource.NETWORK)
        }
    }

    private fun checkCurrent(version: Long) {
        if (version != config.mediaVersion) throw IOException("thumbnail connection changed")
    }

    private fun DiskCache.writeThumbnail(key: String, bytes: ByteArray) {
        try {
            val editor = openEditor(key) ?: return
            try {
                fileSystem.write(editor.data) { write(bytes) }
                editor.commit()
            } catch (e: IOException) {
                editor.abort()
            }
        } catch (_: IOException) {
            // A full disk should not discard a successful response.
        }
    }

    private suspend fun awaitThumbnail(key: Key): ByteArray? {
        val flight = synchronized(flights) {
            val entry = flights.getOrPut(key) { Flight(key) }
            entry.consumers++
            if (!entry.dispatched && !scheduled) {
                scheduled = true
                scope.launch {
                    delay(40)
                    drain()
                }
            }
            entry
        }
        try {
            return withTimeoutOrNull(TIMEOUT_MS) { flight.result.await() }
        } finally {
            synchronized(flights) {
                if (--flight.consumers == 0) flights.remove(key)
            }
        }
    }

    private fun drain() {
        val queued = synchronized(flights) {
            scheduled = false
            flights.values.filterNot { it.dispatched }.onEach { it.dispatched = true }
        }
        for ((version, entries) in queued.groupBy { it.key.version }) {
            for (batch in entries.chunked(MAX_BATCH)) scope.launch {
                var results = emptyMap<String, ByteArray>()
                try {
                    permits.withPermit {
                        val paths = synchronized(flights) {
                            batch.filter { it.consumers > 0 }.map { it.key.path }.distinct()
                        }
                        if (version == config.mediaVersion && paths.isNotEmpty()) {
                            results = withTimeoutOrNull(TIMEOUT_MS) { fetch(paths, version) }.orEmpty()
                        }
                    }
                } finally {
                    // Every live caller must finish, including missing and invalid items.
                    batch.forEach { it.result.complete(results[it.key.path]) }
                }
            }
        }
    }

    private class Envelope(val items: List<Item?>?)
    private class Item(val path: String?, val thumbnail: String?)

    private suspend fun fetch(paths: List<String>, version: Long): Map<String, ByteArray> {
        val response = http.post<Envelope>(
            "media/thumbnails", mapOf("paths" to paths), Envelope::class.java,
            expectedServerVersion = version,
        )
        if (response !is NetworkResult.Success) return emptyMap()
        val requested = paths.toHashSet()
        return buildMap {
            for (item in response.data.items.orEmpty()) {
                val path = item?.path ?: continue
                val encoded = item.thumbnail ?: continue
                if (path !in requested || encoded.isEmpty()) continue
                try {
                    put(path, Base64.getDecoder().decode(encoded))
                } catch (_: IllegalArgumentException) {
                    // Isolate invalid Base64 to just this item.
                }
            }
        }
    }
}
