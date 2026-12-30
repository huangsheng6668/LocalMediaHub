package com.juziss.localmediahub.viewmodel

import com.juziss.localmediahub.data.Folder
import com.juziss.localmediahub.data.LastBrowseLocation
import com.juziss.localmediahub.data.Tag
import com.juziss.localmediahub.network.NetworkResult
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Test

class HomeUiStateTest {
    private val url = "https://demo.local"
    private val offline = NetworkResult.Error("Connection timed out.")
    private val folder = Folder("电影", "/media/movies", "movies")
    private val tag = Tag("id", "纪录片")
    private val local = LastBrowseLocation("/media/books", "书籍", false)
    private val ready = HomeUiState(lastBrowseLocation = local)
        .startRefresh(url)
        .finishRefresh(
            url,
            NetworkResult.Success(listOf(folder)),
            NetworkResult.Success(listOf(tag)),
            NetworkResult.Success(mapOf("file" to listOf(tag))),
        )

    @Test
    fun failureAndRetryAreDistinctFromAnEmptyLibrary() {
        val failed = HomeUiState().startRefresh(url).finishRefresh(url, offline, offline, offline)
        assertEquals(offline, failed.libraryError)
        assertFalse(failed.isLoading)
        assertFalse(failed.showEmptyLibrary)
        assertNull(failed.libraryCount)
        assertNull(failed.collectionCount)

        val loading = failed.startRefresh(url)
        assertTrue(loading.isLoading)
        assertNull(loading.libraryError)
        assertFalse(loading.showEmptyLibrary)
        val empty = loading.finishRefresh(
            url,
            NetworkResult.Success(emptyList()),
            NetworkResult.Success(emptyList()),
            NetworkResult.Success(emptyMap()),
        )
        assertTrue(empty.showEmptyLibrary)
        assertEquals(0, empty.libraryCount)
        assertEquals(0, empty.collectionCount)
        assertFalse(empty.isLoading)
        assertNull(empty.collectionError)
    }

    @Test
    fun missingTagCountsRetainTheWholePreviousCollectionWhileFoldersUpdate() {
        val refreshed = ready.startRefresh(url).finishRefresh(
            url,
            NetworkResult.Success(emptyList()),
            NetworkResult.Success(listOf(Tag("other", "电影"))),
            offline,
        )
        assertTrue(refreshed.showEmptyLibrary)
        assertEquals(1, refreshed.collectionCount)
        assertEquals(listOf(CollectionSummary(tag, 1)), refreshed.collections)
        assertEquals(offline, refreshed.collectionError)
        assertNull(refreshed.libraryError)
    }

    @Test
    fun failedFoldersKeepPreviousLibrariesWhileCollectionsRefresh() {
        val refreshed = ready.startRefresh(url).finishRefresh(
            url,
            offline,
            NetworkResult.Success(emptyList()),
            NetworkResult.Success(emptyMap()),
        )
        assertEquals(listOf(LibrarySummary("电影", "movies")), refreshed.libraries)
        assertTrue(refreshed.collections.isEmpty())
        assertNull(refreshed.collectionError)
        assertEquals(offline, refreshed.libraryError)
    }

    @Test
    fun switchOrDisconnectDiscardsServerDataAndIgnoresLateReplies() {
        listOf("https://other.local", "").forEach { newUrl ->
            val switched = ready.startRefresh(newUrl)
            assertEquals(local, switched.lastBrowseLocation)
            assertTrue(switched.libraries.isEmpty())
            assertTrue(switched.collections.isEmpty())
            assertFalse(switched.showEmptyLibrary)
            assertEquals(newUrl.isNotEmpty(), switched.isLoading)
            assertSame(switched, switched.finishRefresh(url, offline, offline, offline))
        }
    }
}
