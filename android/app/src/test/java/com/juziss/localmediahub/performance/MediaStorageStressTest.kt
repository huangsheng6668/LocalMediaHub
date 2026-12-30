package com.juziss.localmediahub.performance

import androidx.test.core.app.ApplicationProvider
import com.google.gson.JsonParser
import com.juziss.localmediahub.ble.BleTransportFallback
import com.juziss.localmediahub.ble.TestBleFixtures
import com.juziss.localmediahub.data.BookProgress
import com.juziss.localmediahub.data.MediaFile
import com.juziss.localmediahub.data.MediaRepository
import com.juziss.localmediahub.data.RecentActivityStore
import com.juziss.localmediahub.network.ServerConfig
import com.juziss.localmediahub.viewmodel.BrowseSharedState
import com.juziss.localmediahub.viewmodel.LibraryController
import java.util.concurrent.atomic.AtomicInteger
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import okhttp3.OkHttpClient
import okhttp3.Protocol
import okhttp3.Response
import okhttp3.ResponseBody.Companion.toResponseBody
import okio.Buffer
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

@RunWith(RobolectricTestRunner::class)
class MediaStorageStressTest {
    @Test fun pagingLibraryRequests() = runBlocking {
        val calls = AtomicInteger()
        val pathCount = AtomicInteger()
        val client = OkHttpClient.Builder().addInterceptor { chain ->
            val request = chain.request()
            calls.incrementAndGet()
            val payload = Buffer().also { checkNotNull(request.body).writeTo(it) }.readUtf8()
            val paths = JsonParser.parseString(payload).asJsonObject["paths"].asJsonArray
            pathCount.addAndGet(paths.size())
            val items = paths.map { it.asString }.filter { it.substringAfterLast('/').toInt() % 100 == 0 }
                .joinToString(",") { """"$it":{"status":"reading","percent":0.4}""" }
            Response.Builder().request(request).protocol(Protocol.HTTP_1_1)
                .code(200).message("OK")
                .body("""{"states":{$items},"favorites":[]}""".toResponseBody())
                .build()
        }.build()
        val repo = MediaRepository(client, ServerConfig().apply { setBaseUrl("http://example.test") },
            TestBleFixtures.disabledBleController(), BleTransportFallback())
        val state = BrowseSharedState().apply { currentPath.value = "books" }
        val controller = LibraryController(repo, state)
        val files = List(5_000) { MediaFile("$it.txt", "/books/$it", "books/$it", 200, "v1", "text", "txt") }
        for (page in 1..50) {
            // Simulate settling after each 100-file server page, after the UI debounce.
            state.rawFiles.value = files.take(page * 100)
            controller.loadDecorations(emptyList(), state.rawFiles.value)
        }
        assertEquals(50, calls.get())
        assertEquals(5_000, pathCount.get())
        assertEquals(50, state.libraryStates.value.size)
        assertEquals(0.4, state.libraryStates.value.getValue("/books/0").percent, 0.0)
        reportWorkload("paging", "pages" to 50, "pageSize" to 100, "postCalls" to calls.get(),
            "pathsPosted" to pathCount.get())
    }

    @Test fun videoProgressUpdatesWithActiveBookshelf() = runBlocking {
        withTimeout(30_000L) {
            val history = RecentActivityStore(ApplicationProvider.getApplicationContext())
            val movie = MediaFile("movie.mp4", "/movie", "movie", 4096, "v1", "video", "mp4")
            history.clearAllBookProgress()
            history.clearPlaybackProgress(movie, false)
            repeat(50) { history.saveBookProgress(BookProgress("book-$it", it, 0, 0, it.toLong())) }
            val started = CompletableDeferred<Unit>()
            val shelf = async(Dispatchers.Default) {
                var emissions = 0
                history.getAllBookProgressFlow().first { rows ->
                    if (rows.size == 51) true else {
                        emissions++
                        started.complete(Unit)
                        false
                    }
                }
                emissions
            }
            val ticks = Channel<Long>(Channel.UNLIMITED)
            val video = launch(Dispatchers.Default) {
                history.playbackProgress.collect { ticks.send(it.firstOrNull()?.positionMs ?: 0L) }
            }
            started.await()
            assertEquals(0L, ticks.receive())
            repeat(120) { i ->
                val position = (i + 1) * 10_000L
                history.savePlaybackProgress(movie, false, position, 7_200_000L, i.toLong())
                assertEquals(position, ticks.receive())
            }
            history.saveBookProgress(BookProgress("sentinel", 1, 0, 0, 500L))
            val refreshes = shelf.await() - 1 // Exclude initial and sentinel updates.
            assertEquals(0, refreshes)
            video.cancelAndJoin()
            reportWorkload("videoStore", "books" to 50, "positionWrites" to 120,
                "unrelatedShelfEmissions" to refreshes)
        }
    }
}
