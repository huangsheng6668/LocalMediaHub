package com.juziss.localmediahub.viewmodel

import com.juziss.localmediahub.data.DecorationBadge
import com.juziss.localmediahub.data.DecorationsResponse
import com.juziss.localmediahub.data.MediaFile
import com.juziss.localmediahub.data.MediaRepository
import com.juziss.localmediahub.network.NetworkResult
import io.mockk.coEvery
import io.mockk.every
import io.mockk.mockk
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Test

class LibraryControllerTest {
    @Test fun onlyReuseSuccessfulConsecutivePagesForTheSameServer() = runTest {
        val repo = mockk<MediaRepository>()
        val shared = BrowseSharedState()
        var version = 0L
        var time = 0L
        val controller = LibraryController(repo, shared) { time }
        every { repo.serverVersion } answers { version }
        var fail = false
        val requests = mutableListOf<List<String>>()
        coEvery { repo.fetchDecorations(any()) } answers {
            val paths = firstArg<List<String>>()
            requests += paths
            if (fail) NetworkResult.Error("offline")
            else NetworkResult.Success(DecorationsResponse(paths.associateWith {
                DecorationBadge("reading", 0.5, 1L)
            }))
        }
        suspend fun load(vararg files: String) {
            controller.loadDecorations(emptyList(), files.map {
                MediaFile(it, it, it, 1L, "", if (it == "photo") "image" else "text", "")
            })
        }
        load("a")
        load("a", "photo")
        assertEquals(setOf("a"), shared.libraryStates.value.keys)
        fail = true
        load("a", "photo", "b")
        fail = false
        load("a", "photo", "b", "c")
        assertEquals(listOf(listOf("a"), listOf("b"), listOf("b", "c")), requests)
        assertEquals(setOf("a", "b", "c"), shared.libraryStates.value.keys)
        load("a", "photo", "b", "c") // explicit reload
        assertEquals(listOf("a", "b", "c"), requests.last())
        load("x", "photo", "b", "c", "d") // changed prefix
        assertEquals(listOf("x", "b", "c", "d"), requests.last())
        time = 30_000_000_000L
        load("x", "photo", "b", "c", "d", "e")
        assertEquals(listOf("x", "b", "c", "d", "e"), requests.last())
        version++
        fail = true
        load("x", "photo", "b", "c", "d", "e", "f")
        assertEquals(listOf("x", "b", "c", "d", "e", "f"), requests.last())
        assertEquals(emptySet<String>(), shared.libraryStates.value.keys)
    }
}
