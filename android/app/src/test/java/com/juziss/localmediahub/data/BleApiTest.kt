package com.juziss.localmediahub.data

import com.juziss.localmediahub.network.AuthInterceptor
import com.juziss.localmediahub.network.NetworkResult
import com.juziss.localmediahub.network.ServerConfig
import kotlinx.coroutines.runBlocking
import okhttp3.OkHttpClient
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

/**
 * Task 8: BleApi MockWebServer tests.
 *
 * Adapted from the plan: the real [NetworkResult] sealed type (see
 * `network/NetworkResult.kt`) uses `Success(data)` and `Error(message, code?)`,
 * so tests read `.data` (not `.value` as the plan draft assumed).
 */
class BleApiTest {

    private lateinit var server: MockWebServer
    private lateinit var api: BleApi
    private lateinit var serverConfig: ServerConfig

    @Before
    fun setUp() {
        server = MockWebServer()
        server.start()
        serverConfig = ServerConfig().apply {
            setBaseUrl(server.url("/").toString().trimEnd('/'))
            setToken("test-token")
        }
        api = BleApi(OkHttpClient.Builder().addInterceptor(AuthInterceptor(serverConfig)).build(), serverConfig)
    }

    @After
    fun tearDown() {
        server.shutdown()
    }

    @Test
    fun scan_parsesDevices() = runBlocking {
        server.enqueue(
            MockResponse().setBody(
                """{"devices":[{"id":"AA:BB","name":"Pixel","rssi":-45}]}""",
            ),
        )
        val result = api.scan()
        assertTrue("expected Success, got $result", result is NetworkResult.Success)
        val devices = (result as NetworkResult.Success).data
        assertEquals(1, devices.size)
        assertEquals("AA:BB", devices[0].id)
        assertEquals("Pixel", devices[0].name)
        assertEquals(-45, devices[0].rssi)
    }

    @Test
    fun scan_errorOnUnavailable() = runBlocking {
        server.enqueue(
            MockResponse().setBody("""{"devices":[],"error":"ble unavailable"}"""),
        )
        val result = api.scan()
        assertTrue("expected Error, got $result", result is NetworkResult.Error)
        assertEquals("ble unavailable", (result as NetworkResult.Error).message)
    }

    @Test
    fun connect_returnsTrue() = runBlocking {
        server.enqueue(MockResponse().setBody("""{"connected":true}"""))
        val result = api.connect("AA:BB")
        assertTrue("expected Success, got $result", result is NetworkResult.Success)
        assertTrue((result as NetworkResult.Success).data)
    }

    @Test
    fun send_returnsEcho() = runBlocking {
        server.enqueue(MockResponse().setBody("""{"echo":"pong"}"""))
        val result = api.send("ping")
        assertTrue("expected Success, got $result", result is NetworkResult.Success)
        assertEquals("pong", (result as NetworkResult.Success).data)
    }

    @Test
    fun send_nullEchoOnError() = runBlocking {
        server.enqueue(MockResponse().setBody("""{"echo":null,"error":"timeout"}"""))
        val result = api.send("ping")
        assertTrue("expected Error, got $result", result is NetworkResult.Error)
        assertEquals("timeout", (result as NetworkResult.Error).message)
    }

    @Test
    fun usesSharedAuthAndSendsNoHeaderInOpenMode() = runBlocking {
        server.enqueue(MockResponse().setBody("""{"connected":true}"""))
        api.connect("abc")
        val connect = server.takeRequest()
        assertEquals("Bearer test-token", connect.getHeader("Authorization"))
        assertEquals("no-cache, no-store", connect.getHeader("Cache-Control"))
        assertEquals("""{"id":"abc"}""", connect.body.readUtf8())
        serverConfig.setToken("")
        server.enqueue(MockResponse().setBody("""{"echo":null}"""))
        assertNull((api.send("hi") as NetworkResult.Success).data)
        assertNull(server.takeRequest().getHeader("Authorization"))
    }

    @Test
    fun scanLimitsRepliesAndPreservesHttpErrors() = runBlocking {
        server.enqueue(MockResponse().setBody("""{"devices":[],"padding":"${"x".repeat(1024 * 1024)}"}"""))
        assertTrue(api.scan() is NetworkResult.Error)
        server.enqueue(MockResponse().setResponseCode(403))
        assertEquals(403, (api.scan() as NetworkResult.Error).code)
        server.enqueue(MockResponse().setBody("""{"devices":[null,{},{"ID":"abc","Name":"A","RSSI":-15}]}"""))
        assertEquals(listOf(BleDevice("abc", "A", -15)), (api.scan() as NetworkResult.Success).data)
    }

    @Test
    fun scanDiscardsResponsesFromAPreviousConnection() = runBlocking {
        server.enqueue(MockResponse().setBody("""{"devices":[{"id":"old"}]}"""))
        val client = OkHttpClient.Builder().addInterceptor {
            it.proceed(it.request()).also { serverConfig.setToken("new-token") }
        }.build()
        assertTrue(BleApi(client, serverConfig).scan() is NetworkResult.Error)
    }
}
