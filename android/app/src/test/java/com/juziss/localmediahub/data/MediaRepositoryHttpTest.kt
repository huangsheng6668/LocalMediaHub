package com.juziss.localmediahub.data

import com.google.gson.JsonParser
import com.juziss.localmediahub.ble.BleTransportFallback
import com.juziss.localmediahub.ble.TestBleFixtures
import com.juziss.localmediahub.network.NetworkResult
import com.juziss.localmediahub.network.ServerConfig
import kotlinx.coroutines.runBlocking
import okhttp3.OkHttpClient
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class MediaRepositoryHttpTest {
    private val server = MockWebServer()
    private val config = ServerConfig().apply { setBaseUrl(server.url("/").toString()) }
    private val repo = MediaRepository(
        OkHttpClient(), config, TestBleFixtures.disabledBleController(), BleTransportFallback(),
    )

    @After fun close() = server.shutdown()

    @Test fun browseEscapesSegmentsAndKeepsPagingAndRevalidation() = runBlocking {
        server.enqueue(MockResponse().setBody("""{"current_path":"here","folders":[],"files":[],"has_more":true}"""))
        val result = repo.browseFolder("/A+B/a b/", true, "name", "desc", 2, 250)
        assertTrue((result as NetworkResult.Success).data.hasMore)
        val request = server.takeRequest()
        assertEquals(
            "/api/v1/folders/A%2BB/a%20b/browse?sort=name&order=desc&page=2&page_size=250",
            request.path,
        )
        assertEquals("no-cache", request.getHeader("Cache-Control"))
    }

    @Test fun decorationsSplitAt500AndMergeInOrder() = runBlocking {
        assertEquals(NetworkResult.Success(DecorationsResponse()), repo.fetchDecorations(emptyList()))
        assertEquals(0, server.requestCount)
        for (value in listOf("one", "two")) {
            server.enqueue(MockResponse().setBody("""{"states":{},"favorites":["$value"]}"""))
        }
        val result = repo.fetchDecorations((1..501).map { "path$it" })
        assertEquals(listOf("one", "two"), (result as NetworkResult.Success).data.favorites)
        for (expected in listOf(500, 1)) {
            val request = server.takeRequest()
            assertEquals("POST", request.method)
            assertEquals("/api/v1/library/decorations", request.path)
            val paths = JsonParser.parseString(request.body.readUtf8()).asJsonObject["paths"].asJsonArray
            assertEquals(expected, paths.size())
        }
    }

    @Test fun mutationPreservesServerMessageAndStatus() = runBlocking {
        server.enqueue(MockResponse().setResponseCode(403).setBody("""{"error":"拒绝删除"}"""))
        assertEquals(NetworkResult.Error("拒绝删除", 403), repo.deletePath("a", false))
        val request = server.takeRequest()
        assertEquals("POST", request.method)
        assertEquals("/api/v1/system/delete", request.path)
    }

    @Test fun downloadKeepsRangeStatusAndTransfersBodyOwnership() = runBlocking {
        for (code in listOf(200, 206, 416)) {
            server.enqueue(MockResponse().setResponseCode(code).setBody("data"))
            val result = repo.downloadStreamResumable(repo.getMediaStreamUrl("f"), 42)
            val response = (result as NetworkResult.Success).data
            assertEquals(code, response.code)
            assertEquals("data", response.body.use { it.string() })
            assertEquals("bytes=42-", server.takeRequest().getHeader("Range"))
        }
    }
}
