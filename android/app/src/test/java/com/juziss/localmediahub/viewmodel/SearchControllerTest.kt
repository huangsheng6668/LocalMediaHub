package com.juziss.localmediahub.viewmodel

import com.juziss.localmediahub.data.MediaRepository
import com.juziss.localmediahub.data.SearchResult
import com.juziss.localmediahub.network.NetworkResult
import io.mockk.coEvery
import io.mockk.coVerify
import io.mockk.mockk
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.delay
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.withContext
import org.junit.Assert.assertEquals
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class SearchControllerTest {
    private val repository = mockk<MediaRepository>()
    private val shared = BrowseSharedState().apply { currentPath.value = "books" }
    private val controller = SearchController(repository, shared)
    private fun result(query: String) = SearchResult(query, emptyList(), emptyList())

    @Test fun typingThenSubmittingSkipsDelayWithoutDuplicateRequests() = runTest {
        coEvery { repository.search("abc", "books") } returns NetworkResult.Success(result("abc"))
        controller.updateSearchQuery("a", this)
        advanceTimeBy(200)
        controller.updateSearchQuery(" abc ", this)
        advanceTimeBy(200)
        coVerify(exactly = 0) { repository.search(any(), any()) }
        controller.search(this)
        runCurrent()
        assertEquals(SearchState.Results(result("abc")), controller.searchState.value)
        advanceUntilIdle()
        coVerify(exactly = 1) { repository.search(any(), any()) }
    }

    @Test fun cancelledTransportCannotReplaceNewResults() = runTest {
        coEvery { repository.search("first", "books") } coAnswers {
            withContext(NonCancellable) { delay(700) }
            NetworkResult.Success(result("first"))
        }
        coEvery { repository.search("second", "books") } returns NetworkResult.Success(result("second"))
        controller.updateSearchQuery("first", this)
        advanceTimeBy(301)
        assertEquals(SearchState.Loading, controller.searchState.value)
        controller.updateSearchQuery("second", this)
        advanceUntilIdle()
        assertEquals(SearchState.Results(result("second")), controller.searchState.value)
    }

    @Test fun clearCancelsPendingSearchAndRetryReusesQuery() = runTest {
        coEvery { repository.search("abc", "books") } returnsMany listOf(
            NetworkResult.Error("offline"), NetworkResult.Success(result("abc")),
        )
        controller.updateSearchQuery("unused", this)
        controller.clearSearch()
        advanceUntilIdle()
        assertEquals(SearchState.Idle, controller.searchState.value)
        assertEquals("", controller.searchQuery.value)
        controller.updateSearchQuery("abc", this)
        advanceUntilIdle()
        assertEquals(SearchState.Error("offline"), controller.searchState.value)
        controller.search(this)
        advanceUntilIdle()
        assertEquals(SearchState.Results(result("abc")), controller.searchState.value)
        coVerify(exactly = 2) { repository.search(any(), any()) }
    }
}
