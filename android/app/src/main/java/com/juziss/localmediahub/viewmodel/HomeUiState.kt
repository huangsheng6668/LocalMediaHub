package com.juziss.localmediahub.viewmodel

import com.juziss.localmediahub.data.BookProgress
import com.juziss.localmediahub.data.Folder
import com.juziss.localmediahub.data.LastBrowseLocation
import com.juziss.localmediahub.data.MediaFile
import com.juziss.localmediahub.data.PlaybackProgressEntry
import com.juziss.localmediahub.data.RecentMediaEntry
import com.juziss.localmediahub.data.Tag
import com.juziss.localmediahub.network.NetworkResult

data class LibrarySummary(
    val name: String,
    val path: String,
)

data class CollectionSummary(
    val tag: Tag,
    val itemCount: Int,
)

/**
 * Bookshelf tile shown on the Home screen. Derived from [BookProgress] rows
 * in RecentActivityStore: one entry per book the user has opened in the
 * text reader, filtered to formats the reader actually supports (txt/epub)
 * and capped to the 10 most recently read titles.
 */
data class RecentBookEntry(
    val path: String,
    val title: String,
    val chapterIndex: Int,
    val lastReadAt: Long,
    val format: String,
)

data class HomeUiState(
    val isLoading: Boolean = true,
    val libraries: List<LibrarySummary> = emptyList(),
    val continueWatching: List<PlaybackProgressEntry> = emptyList(),
    val recentMedia: List<RecentMediaEntry> = emptyList(),
    val favoriteFiles: List<MediaFile> = emptyList(),
    val collections: List<CollectionSummary> = emptyList(),
    val lastBrowseLocation: LastBrowseLocation? = null,
    val serverLabel: String = "",
    val libraryError: NetworkResult.Error? = null,
    val collectionError: NetworkResult.Error? = null,
) {
    // An unknown section is shown with a dash. Only a successful response can establish zero.
    val libraryCount: Int? get() = knownCount(libraries, libraryError)
    val collectionCount: Int? get() = knownCount(collections, collectionError)
    val showEmptyLibrary: Boolean get() = libraryCount == 0

    private fun knownCount(items: List<*>, error: NetworkResult.Error?) =
        items.size.takeIf { items.isNotEmpty() || (serverLabel.isNotBlank() && !isLoading && error == null) }

    // Keep locally stored activity and favorites. Only retain remote sections for the same server.
    internal fun startRefresh(url: String): HomeUiState = copy(
        serverLabel = url,
        isLoading = url.isNotBlank(),
        libraries = if (url.isNotBlank() && url == serverLabel) libraries else emptyList(),
        collections = if (url.isNotBlank() && url == serverLabel) collections else emptyList(),
        libraryError = null,
        collectionError = null,
    )

    internal fun finishRefresh(
        url: String,
        folders: NetworkResult<List<Folder>>,
        tags: NetworkResult<List<Tag>>,
        fileTags: NetworkResult<Map<String, List<Tag>>>,
    ): HomeUiState {
        if (url != serverLabel || url.isBlank()) return this
        if (folders is NetworkResult.Loading || tags is NetworkResult.Loading || fileTags is NetworkResult.Loading) {
            return this
        }

        // Names and counts must come from the same refresh. Missing counts do not mean zero.
        val updatedCollections = if (tags is NetworkResult.Success && fileTags is NetworkResult.Success) {
            val counts = fileTags.data.values.asSequence().flatten().groupingBy { it.id }.eachCount()
            tags.data.map { CollectionSummary(it, counts[it.id] ?: 0) }
                .sortedByDescending { it.itemCount }
        } else {
            collections
        }
        return copy(
            isLoading = false,
            libraries = if (folders is NetworkResult.Success) {
                folders.data.map { folder ->
                    LibrarySummary(
                        name = folder.name.ifBlank { folder.path },
                        path = folder.relativePath.ifBlank { folder.path },
                    )
                }
            } else {
                libraries
            },
            collections = updatedCollections,
            libraryError = folders as? NetworkResult.Error,
            collectionError = (tags as? NetworkResult.Error) ?: (fileTags as? NetworkResult.Error),
        )
    }
}
