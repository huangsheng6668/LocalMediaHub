package com.juziss.localmediahub.data

import androidx.test.core.app.ApplicationProvider
import coil3.ImageLoader
import coil3.Uri
import coil3.decode.DataSource
import coil3.disk.DiskCache
import coil3.fetch.Fetcher
import coil3.fetch.SourceFetchResult
import coil3.request.CachePolicy
import coil3.request.Options
import com.google.gson.Gson
import com.google.gson.JsonParser
import com.juziss.localmediahub.network.ServerConfig
import java.io.IOException
import java.net.URLEncoder
import java.util.Base64
import java.util.Collections
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.runBlocking
import okhttp3.OkHttpClient
import okhttp3.Protocol
import okhttp3.Response
import okhttp3.ResponseBody.Companion.toResponseBody
import okio.Buffer
import okio.Path.Companion.toOkioPath
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

@RunWith(RobolectricTestRunner::class)
class BatchThumbnailFetcherTest {
    @get:Rule val temp = TemporaryFolder()

    @Test fun unicodeBatchLimitsDiskReuseAndSessionIsolation() = runBlocking(Dispatchers.IO) {
        val context = ApplicationProvider.getApplicationContext<android.content.Context>()
        val config = ServerConfig().apply { setConnection("http://example.test", "secret") }
        val batches = Collections.synchronizedList(mutableListOf<List<String>>())
        val client = OkHttpClient.Builder().addInterceptor { chain ->
            val request = chain.request()
            check(request.url.encodedPath == "/api/v1/media/thumbnails" && request.method == "POST")
            val data = Buffer().also { checkNotNull(request.body).writeTo(it) }.readUtf8()
            val paths = JsonParser.parseString(data).asJsonObject["paths"].asJsonArray.map { it.asString }
            batches.add(paths)
            val items = paths.map {
                val encoded = if (it == "invalid") "*" else Base64.getEncoder().encodeToString(it.toByteArray())
                mapOf("path" to it, "thumbnail" to encoded)
            }
            Response.Builder().request(request).protocol(Protocol.HTTP_1_1)
                .code(200).message("OK").body(Gson().toJson(mapOf("items" to items)).toResponseBody()).build()
        }.build()
        val factory = BatchThumbnailFetcherFactory(client, config)
        val loader = ImageLoader.Builder(context)
            .diskCache(DiskCache.Builder().directory(temp.newFolder().toOkioPath()).build())
            .components { add(factory) }
            .build()
        val options = Options(context)
        val offline = options.copy(networkCachePolicy = CachePolicy.DISABLED)
        val endpoint = "http://example.test/api/v1/media/thumbnail"
        fun fetcher(path: String, revision: Int = 1, opts: Options = options): Fetcher {
            val url = "$endpoint?path=${URLEncoder.encode(path, "UTF-8")}&mtime=$revision"
            return checkNotNull(factory.create(loader.components.map(url, opts) as Uri, opts, loader))
        }
        suspend fun bytes(fetcher: Fetcher): Pair<DataSource, String>? {
            val result = try { fetcher.fetch() as SourceFetchResult } catch (_: IOException) { return null }
            return result.dataSource to result.source.use { it.source().readUtf8() }
        }
        try {
            for (url in listOf("${endpoint}s?path=a", "http://other.test/api/v1/media/thumbnail?path=a")) {
                assertNull(factory.create(loader.components.map(url, options) as Uri, options, loader))
            }
            val name = "一 章/原图 &+%?.jpg"
            val paths = listOf(name, "invalid") + List(128) { "photo-$it" }
            val race = paths.map { fetcher(it) }
            val results = race.map { async(start = CoroutineStart.UNDISPATCHED) { bytes(it) } }.awaitAll()
            assertEquals(paths.map { it.takeUnless { it == "invalid" } }, results.map { it?.second })
            assertTrue(batches.all { it.size in 1..64 })
            assertEquals(130, batches.sumOf { it.size })
            assertEquals(DataSource.DISK to name, bytes(fetcher(name, opts = offline)))
            assertNull(bytes(fetcher(name, revision = 2, opts = offline)))
            val duplicate = async(start = CoroutineStart.UNDISPATCHED) { bytes(fetcher("keep")) }
            val keep = async(start = CoroutineStart.UNDISPATCHED) { bytes(fetcher("keep")) }
            duplicate.cancelAndJoin()
            assertEquals(DataSource.NETWORK to "keep", keep.await())
            assertEquals(1, batches.flatten().count { it == "keep" })
            val stale = fetcher("stale")
            config.setToken("next")
            assertNull(bytes(stale))
            assertNull(bytes(fetcher(name, opts = offline)))
            assertEquals(131, batches.sumOf { it.size })
        } finally {
            loader.shutdown()
        }
    }
}
