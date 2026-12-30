package com.juziss.localmediahub.network

import com.juziss.localmediahub.ble.BleTransportFallback
import com.juziss.localmediahub.ble.TestBleFixtures
import com.juziss.localmediahub.data.MediaRepository
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.async
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.runBlocking
import okhttp3.Call
import okhttp3.EventListener
import okhttp3.OkHttpClient
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.SocketPolicy
import okio.Buffer
import okio.GzipSink
import okio.buffer
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class MediaHttpTest {
    private val server = MockWebServer()
    private val origin = server.url("/").toString().trimEnd('/')
    private val config = ServerConfig().apply { setConnection(origin, "original-token") }
    private val client = OkHttpClient.Builder().addInterceptor(AuthInterceptor(config)).build()
    private val http = MediaHttp(client, config, maxJsonBytes = 64)

    @After fun close() = server.shutdown()

    @Test fun publicRequestsNeverSendCredentialsOrFollowPairingRedirects() = runBlocking {
        server.enqueue(MockResponse())
        server.enqueue(MockResponse().setResponseCode(307).setHeader("Location", "$origin/elsewhere"))
        server.enqueue(MockResponse().setBody("""{"token":"wrong"}"""))
        assertTrue(http.health() is NetworkResult.Success)
        assertNull(http.pairing())
        assertEquals(2, server.requestCount)
        repeat(2) { assertNull(server.takeRequest().getHeader("Authorization")) }
        assertEquals("original-token", config.getTokenSnapshot())
    }

    @Test fun malformedTokenFailsBeforeDispatchWithoutDisclosingTheValue() = runBlocking {
        config.setToken("secret\nvalue")
        val result = http.get<String>("test", String::class.java)
        assertTrue(result is NetworkResult.Error)
        assertTrue("secret" !in (result as NetworkResult.Error).message)
        assertEquals(0, server.requestCount)
    }

    @Test fun switchingOriginDropsTheOriginalCredential() = runBlocking {
        server.enqueue(MockResponse().setBody("[]"))
        http.get<List<Any>>("tags", List::class.java)
        val first = server.takeRequest()
        assertEquals("Bearer original-token", first.getHeader("Authorization"))
        assertTrue(first.getHeader("Cache-Control").orEmpty().contains("no-store"))
        config.setBaseUrl("http://example.test")
        assertEquals("", config.getTokenSnapshot())
        config.setBaseUrl(origin)
        server.enqueue(MockResponse().setBody("[]"))
        http.get<List<Any>>("tags", List::class.java)
        assertNull(server.takeRequest().getHeader("Authorization"))
    }

    @Test fun oversizedDeclaredChunkedAndGzippedJsonStayWithinTheDecodedBudget() = runBlocking {
        val payload = "\"" + "x".repeat(70) + "\""
        val compressed = Buffer()
        GzipSink(compressed).buffer().use { it.writeUtf8(payload) }
        for (response in listOf(
            MockResponse().setBody(payload),
            MockResponse().setChunkedBody(payload, 5),
            MockResponse().setHeader("Content-Encoding", "gzip").setBody(compressed),
            MockResponse().setBody("null"),
            MockResponse().setBody(""),
        )) {
            server.enqueue(response)
            assertTrue(http.get<String>("test", String::class.java) is NetworkResult.Error)
        }
        val exact = "x".repeat(62)
        server.enqueue(MockResponse().setBody("\"$exact\""))
        assertEquals(NetworkResult.Success(exact), http.get<String>("test", String::class.java))
    }

    @Test fun pairingAndErrorBodiesHaveTheirOwnLimits() = runBlocking {
        server.enqueue(MockResponse().setChunkedBody("x".repeat(16_385), 512))
        assertNull(http.pairing())
        server.enqueue(MockResponse().setResponseCode(401).setBody("x".repeat(4_097)))
        assertEquals(NetworkResult.Error("Server returned 401", 401), http.empty("tags/1", "DELETE"))
        server.enqueue(MockResponse().setResponseCode(403))
        assertEquals(NetworkResult.Error("Server returned 403", 403), http.get<String>("tags", String::class.java))
    }

    @Test fun cancelingARequestCancelsItsOkHttpCallBeforeTheReadTimeout() = runBlocking {
        val canceled = CountDownLatch(1)
        val listener = object : EventListener() {
            override fun canceled(call: Call) { canceled.countDown() }
        }
        val source = MediaHttp(client.newBuilder().eventListener(listener).build(), config)
        server.enqueue(MockResponse().setSocketPolicy(SocketPolicy.NO_RESPONSE))
        val pending = async(start = CoroutineStart.UNDISPATCHED) { source.get<String>("test", String::class.java) }
        assertEquals("/api/v1/test", server.takeRequest(3, TimeUnit.SECONDS)?.path)
        pending.cancelAndJoin()
        assertTrue(canceled.await(1, TimeUnit.SECONDS))
        assertTrue(pending.isCancelled)
    }

    @Test fun realCatalogAndUnsegmentedBookCanExceedTheSmallEndpointLimits() = runBlocking {
        val repo = MediaRepository(client, config, TestBleFixtures.disabledBleController(), BleTransportFallback())
        val files = (1..10_000).joinToString(",") { """{"name":"$it","path":"/$it","relative_path":"$it"}""" }
        server.enqueue(MockResponse().setBody("""{"current_path":"/","folders":[],"files":[$files]}"""))
        val result = repo.browseFolder("folder")
        assertEquals(10_000, (result as NetworkResult.Success).data.files.size)
        val text = "文".repeat(400_000)
        val chapter = """{"title":"chapter","blocks":[{"type":"text","value":"$text"}]}"""
        server.enqueue(MockResponse().setChunkedBody(chapter, 8192))
        val book = repo.getBookChapter("book", 0)
        assertEquals(text, (book as NetworkResult.Success).data.blocks.single().value)
    }
}
