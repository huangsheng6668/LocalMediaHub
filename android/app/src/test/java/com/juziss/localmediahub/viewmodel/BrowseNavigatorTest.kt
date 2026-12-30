package com.juziss.localmediahub.viewmodel

import com.juziss.localmediahub.data.BrowseResult
import com.juziss.localmediahub.data.MediaRepository
import com.juziss.localmediahub.network.NetworkResult
import io.mockk.coEvery
import io.mockk.mockk
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Test

class BrowseNavigatorTest {
    private val repository = mockk<MediaRepository>()
    private val shared = BrowseSharedState()
    private val navigator = BrowseNavigator(mockk(), repository, mockk(relaxed = true), shared)

    @Test fun leavingAtTheTopRemovesAnOldScrollAnchor() {
        navigator.saveScrollPosition("photos", 40)
        navigator.saveScrollPosition("books", 3)
        navigator.saveScrollPosition("photos", 0)
        assertEquals(0, navigator.getScrollPosition("photos"))
        assertEquals(3, navigator.getScrollPosition("books"))
    }

    @Test fun latePageAfterNavigationCannotReplaceNewDirectory() = runTest {
        val photos = BrowseResult("photos", emptyList(), emptyList(), hasMore = true)
        val books = BrowseResult("books", emptyList(), emptyList())
        val started = CompletableDeferred<Unit>()
        val finishPage = CompletableDeferred<Unit>()
        coEvery { repository.browseFolder("photos", false, "name", "asc", 1, 100) } returns NetworkResult.Success(photos)
        coEvery { repository.browseFolder("books", false, "name", "asc", 1, 100) } returns NetworkResult.Success(books)
        coEvery { repository.browseFolder("photos", false, "name", "asc", 2, 100) } coAnswers {
            started.complete(Unit)
            finishPage.await()
            NetworkResult.Success(photos)
        }
        navigator.browseFolder("photos", "Photos")
        val request = launch { navigator.loadMore() }
        started.await()
        navigator.browseFolder("books", "Books")
        finishPage.complete(Unit)
        request.join()
        assertEquals(BrowseState.Browsed(books), shared.browseState.value)
        assertEquals(false, navigator.hasMore.value)
        assertEquals(false, navigator.loadingMore.value)
    }
}
