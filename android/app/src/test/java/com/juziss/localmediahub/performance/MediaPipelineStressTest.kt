package com.juziss.localmediahub.performance

import android.content.Context
import android.content.ContextWrapper
import android.view.MotionEvent
import android.view.View
import androidx.activity.ComponentActivity
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.media3.common.Player
import coil3.ImageLoader
import coil3.fetch.SourceFetchResult
import coil3.network.okhttp.OkHttpNetworkFetcherFactory
import coil3.request.CachePolicy
import coil3.request.Options
import com.google.gson.Gson
import com.google.gson.JsonParser
import com.juziss.localmediahub.data.BatchThumbnailFetcherFactory
import com.juziss.localmediahub.network.ServerConfig
import com.juziss.localmediahub.ui.component.rememberPlayerGestureListener
import com.juziss.localmediahub.ui.screen.seekTarget
import java.lang.reflect.Proxy
import java.util.Base64
import java.util.concurrent.atomic.AtomicInteger
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import okhttp3.OkHttpClient
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

@RunWith(RobolectricTestRunner::class)
class MediaPipelineStressTest {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()

    @Test fun thumbnailFetchThroughCoil() {
        val gets = AtomicInteger()
        val posts = AtomicInteger()
        val entries = AtomicInteger()
        val server = MockWebServer()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                if (request.method == "GET") {
                    gets.incrementAndGet()
                    entries.incrementAndGet()
                    return MockResponse().setHeader("Content-Type", "image/jpeg")
                        .setBody(checkNotNull(request.requestUrl?.queryParameter("path")))
                }
                posts.incrementAndGet()
                val paths = JsonParser.parseString(request.body.readUtf8()).asJsonObject["paths"].asJsonArray
                if (paths.size() > 64) return MockResponse().setResponseCode(400)
                entries.addAndGet(paths.size())
                val items = paths.map {
                    val path = it.asString
                    mapOf("path" to path, "thumbnail" to Base64.getEncoder().encodeToString(path.toByteArray()))
                }
                return MockResponse().setBody(Gson().toJson(mapOf("items" to items)))
            }
        }
        val origin = server.url("/").toString().trimEnd('/')
        val client = OkHttpClient()
        val context = compose.activity
        val loader = ImageLoader.Builder(context)
            .components {
                add(BatchThumbnailFetcherFactory(client, ServerConfig().apply { setBaseUrl(origin) }))
                add(OkHttpNetworkFetcherFactory(callFactory = { client }))
            }
            .build()
        val options = Options(context, diskCachePolicy = CachePolicy.DISABLED)
        val registry = loader.components
        // Use Coil's actual model mapper and fetcher selection. Read the returned
        // bytes before decoding so network counts are independent of device codecs.
        try {
            runBlocking {
                withContext(Dispatchers.IO) {
                    repeat(3) { wave ->
                        val paths = List(96) { "img-${wave}-${it % 48}.jpg" }
                        val fetchers = paths.map {
                            val mapped = registry.map("$origin/api/v1/media/thumbnail?path=$it&mtime=1", options)
                            checkNotNull(registry.newFetcher(mapped, options, loader)).first
                        }
                        val delivered = fetchers.map { fetcher ->
                            async(start = CoroutineStart.UNDISPATCHED) {
                                val result = fetcher.fetch() as SourceFetchResult
                                result.source.use { it.source().readUtf8() }
                            }
                        }.awaitAll()
                        assertEquals(paths, delivered)
                    }
                }
            }
            assertEquals(0, gets.get())
            // The 40ms window can split on a heavily loaded JVM.
            assertTrue(posts.get() in 3..24)
            assertTrue(entries.get() in 144..192)
            reportWorkload("images", "consumers" to 288, "uniquePaths" to 144, "gets" to gets.get(),
                "posts" to posts.get(), "serverEntries" to entries.get())
        } finally {
            loader.shutdown()
            server.shutdown()
        }
    }

    @Test fun immediateDragsUseTheCurrentPlayerTargetAndIgnoreCancel() {
        var position = 59_600L
        val player = Proxy.newProxyInstance(Player::class.java.classLoader, arrayOf(Player::class.java)) { self, method, args ->
            when (method.name) {
                "getDuration" -> 84_000L
                "getCurrentPosition" -> position
                "getPlaybackState" -> Player.STATE_BUFFERING
                "hashCode" -> System.identityHashCode(self)
                "equals" -> self === args?.get(0)
                "toString" -> "SeekGestureProbe"
                else -> error(method.name)
            }
        } as Player
        val targets = mutableListOf<Long>()
        lateinit var listener: View.OnTouchListener
        compose.setContent {
            listener = rememberPlayerGestureListener(
                player, "暂停", "播放",
                onSeekStateChange = {
                    if (!it.isSeeking && it.offsetMs != 0L) targets += it.seekTarget(player.duration)
                },
                onBrightnessIndicatorChange = {}, onVolumeIndicatorChange = {}, onPlayPauseIndicatorChange = {},
            )
        }
        compose.runOnIdle {
            val view = View(compose.activity).apply { layout(0, 0, 1080, 1920) }
            fun drag(start: Long, deltaDp: Int, cancel: Boolean = false) {
                val x = 540f + deltaDp * view.resources.displayMetrics.density
                fun send(step: Long, action: Int, point: Float) {
                    val event = MotionEvent.obtain(start, start + step, action, point, 480f, 0)
                    try { listener.onTouch(view, event) } finally { event.recycle() }
                }
                send(0, MotionEvent.ACTION_DOWN, 540f)
                send(1, MotionEvent.ACTION_MOVE, x)
                send(2, if (cancel) MotionEvent.ACTION_CANCEL else MotionEvent.ACTION_UP, x)
            }
            // No Compose frame between the three gestures. A media controller
            // changed the masked target while the stream was still buffering.
            drag(0, -42)
            position = 65_000L
            drag(4, 42)
            drag(8, -42, cancel = true)
            assertEquals(listOf(43_600L, 81_000L), targets)
        }
    }

    @Test fun videoSeekGestures() {
        var durationReads = 0
        var audioLookups = 0
        var seeks = 0
        var offsetSum = 0L
        val player = Proxy.newProxyInstance(Player::class.java.classLoader, arrayOf(Player::class.java)) { self, method, args ->
            when (method.name) {
                "getDuration" -> { durationReads++; 3_600_000L }
                "getCurrentPosition" -> 1_800_000L
                "getPlaybackState" -> Player.STATE_READY
                "hashCode" -> System.identityHashCode(self)
                "equals" -> self === args?.get(0)
                "toString" -> "PlaybackProbe"
                else -> error(method.name)
            }
        } as Player
        lateinit var listener: View.OnTouchListener
        compose.setContent {
            listener = rememberPlayerGestureListener(
                player, "暂停", "播放",
                onSeekStateChange = { if (!it.isSeeking) { seeks++; offsetSum += it.offsetMs } },
                onBrightnessIndicatorChange = {}, onVolumeIndicatorChange = {}, onPlayPauseIndicatorChange = {},
            )
        }
        compose.runOnIdle {
            val context = object : ContextWrapper(compose.activity) {
                override fun getSystemService(name: String): Any? {
                    if (name == Context.AUDIO_SERVICE) audioLookups++
                    return super.getSystemService(name)
                }
            }
            val view = View(context).apply { layout(0, 0, 1080, 1920) }
            audioLookups = 0
            repeat(100) { gesture ->
                val start = gesture * 2_000L
                fun event(action: Int, step: Int) {
                    val event = MotionEvent.obtain(start, start + step * 8L, action, 20f + step * 8f, 500f, 0)
                    try { listener.onTouch(view, event) } finally { event.recycle() }
                }
                event(MotionEvent.ACTION_DOWN, 0)
                for (step in 1..120) event(MotionEvent.ACTION_MOVE, step)
                event(MotionEvent.ACTION_UP, 120)
            }
        }
        assertEquals(100, seeks)
        assertEquals(100, durationReads)
        assertEquals(0, audioLookups)
        assertEquals(30_000_000L, offsetSum)
        reportWorkload("video", "gestures" to 100, "moves" to 12_000, "durationReads" to durationReads,
            "audioLookups" to audioLookups, "completedSeeks" to seeks, "offsetChecksum" to offsetSum)
    }
}
