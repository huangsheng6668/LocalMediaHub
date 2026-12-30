package com.juziss.localmediahub.viewmodel

import com.juziss.localmediahub.data.MediaRepository
import com.juziss.localmediahub.network.NetworkResult
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch

/** One job owns the debounce and the subsequent search, including IME submission. */
internal class SearchController(
    private val repository: MediaRepository,
    private val sharedState: BrowseSharedState,
) {
    private val _searchQuery = MutableStateFlow("")
    val searchQuery: StateFlow<String> = _searchQuery.asStateFlow()

    private val _searchState = MutableStateFlow<SearchState>(SearchState.Idle)
    val searchState: StateFlow<SearchState> = _searchState.asStateFlow()
    private var searchJob: Job? = null

    fun updateSearchQuery(query: String, scope: CoroutineScope) {
        if (query == _searchQuery.value) return
        searchJob?.cancel()
        _searchState.value = SearchState.Idle
        _searchQuery.value = query
        if (query.isNotBlank()) startSearch(scope, debounce = true)
    }

    fun search(scope: CoroutineScope) {
        if (_searchQuery.value.isBlank() || _searchState.value is SearchState.Loading) return
        startSearch(scope, debounce = false)
    }

    private fun startSearch(scope: CoroutineScope, debounce: Boolean) {
        searchJob?.cancel()
        val query = _searchQuery.value.trim()
        val path = sharedState.currentPath.value
        searchJob = scope.launch {
            if (debounce) delay(300)
            if (path != sharedState.currentPath.value) return@launch
            _searchState.value = SearchState.Loading
            val result = repository.search(query, path)
            // A blocking transport can finish after cancellation.
            if (!isActive) return@launch
            if (path != sharedState.currentPath.value) {
                clearSearch()
                return@launch
            }
            _searchState.value = when (result) {
                is NetworkResult.Success -> SearchState.Results(result.data)
                is NetworkResult.Error -> SearchState.Error(result.message, result.userMessageRes)
                NetworkResult.Loading -> SearchState.Loading
            }
        }
    }

    fun clearSearch() {
        searchJob?.cancel()
        _searchQuery.value = ""
        _searchState.value = SearchState.Idle
    }
}
