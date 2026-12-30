package com.juziss.localmediahub.ui.component.browse

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import com.juziss.localmediahub.R
import com.juziss.localmediahub.data.Folder
import com.juziss.localmediahub.data.LibraryDecoration
import com.juziss.localmediahub.data.MediaFile
import com.juziss.localmediahub.data.Tag
import com.juziss.localmediahub.ui.component.BrowseContent
import com.juziss.localmediahub.ui.component.FolderGrid
import com.juziss.localmediahub.ui.component.SystemDrivesContent
import com.juziss.localmediahub.ui.component.TagFilterBar
import com.juziss.localmediahub.viewmodel.BrowseState
import com.juziss.localmediahub.viewmodel.BrowseItems

@Composable
internal fun BrowseStateContent(
    browseState: BrowseState,
    state: BrowseContentState,
    isSystemBrowse: Boolean,
    tags: List<Tag>,
    activeTagFilter: Tag?,
    onVideoClick: (MediaFile) -> Unit,
    onImageClick: (MediaFile, List<MediaFile>) -> Unit,
    onTextClick: (MediaFile) -> Unit,
    onToggleFavorite: (MediaFile) -> Unit,
    isFavorite: (String) -> Boolean,
    onFileLongClick: (MediaFile) -> Unit,
    onFolderLongClick: (Folder) -> Unit,
    onRetry: () -> Unit,
    onBrowseFolder: (path: String, name: String) -> Unit,
    onBrowseSystemPath: (path: String, name: String) -> Unit,
    onActiveTagFilterChange: (Tag?) -> Unit,
    onSaveScrollPosition: (String, Int) -> Unit,
    onConsumeRestoreScroll: () -> Unit,
    getScrollPosition: (String) -> Int,
    getThumbnailUrl: (MediaFile) -> String,
    innerPadding: androidx.compose.foundation.layout.PaddingValues,
    isSelected: (String) -> Boolean = { false },
    /** Task 5: forwarded to [BrowseContent.videoEnabled]. */
    videoEnabled: Boolean = true,
    /** Task 5: forwarded to [BrowseContent.onVideoDisabledClick]. */
    onVideoDisabledClick: () -> Unit = {},
    /** Paged folder browse: forwarded to the Browsed branch's [BrowseContent]. */
    onLoadMore: () -> Unit = {},
    hasMore: Boolean = false,
    loadingMore: Boolean = false,
    decorationFor: (MediaFile) -> LibraryDecoration? = { null },
    onFolderToggleFavorite: (Folder) -> Unit = {},
    items: BrowseItems,
    onResetFilters: () -> Unit,
) {
    val currentPath = state.currentPath
    val contentModifier = Modifier.fillMaxSize().padding(innerPadding)
    when (browseState) {
        BrowseState.Idle, BrowseState.Loading -> BrowseLoadingCard(modifier = contentModifier)
        is BrowseState.Error -> BrowseStateCard(
            title = stringResource(R.string.browse_error_title),
            message = browseState.message,
            modifier = contentModifier,
            actionLabel = stringResource(R.string.browse_retry),
            onAction = onRetry,
        )
        is BrowseState.RootFolders, is BrowseState.SystemDrives -> {
            val drives = (browseState as? BrowseState.SystemDrives)?.drives
            Column(contentModifier) {
                BrowseSummary(
                    counts = if (drives != null) stringResource(R.string.browse_drive_count, drives.size)
                    else stringResource(R.string.browse_root_count, items.folders.size),
                    onReset = if (items.filtered) onResetFilters else null,
                )
                when {
                    (drives ?: items.folders).isEmpty() -> BrowseStateCard(
                        title = stringResource(if (items.filtered) R.string.browse_no_matches else R.string.browse_empty_root),
                        message = stringResource(if (items.filtered) R.string.browse_no_matches_detail else R.string.browse_empty_root_detail),
                        modifier = Modifier.weight(1f),
                        actionLabel = if (items.filtered) null else stringResource(R.string.browse_retry),
                        onAction = onRetry,
                    )
                    drives != null -> SystemDrivesContent(
                        drives = drives,
                        onDriveClick = { onBrowseSystemPath(it, it) },
                        modifier = Modifier.weight(1f),
                    )
                    else -> FolderGrid(
                        folders = items.folders,
                        onFolderClick = { onBrowseFolder(it.relativePath.ifEmpty { it.name }, it.name) },
                        modifier = Modifier.weight(1f),
                    )
                }
            }
        }
        is BrowseState.Browsed, is BrowseState.SystemBrowsed, is BrowseState.TagCollection -> {
            val paged = hasMore && browseState !is BrowseState.TagCollection
            Column(contentModifier) {
                BrowseSummary(
                    counts = stringResource(
                        if (paged) R.string.browse_loaded_counts else R.string.browse_folder_counts,
                        items.folders.size, items.files.size,
                    ),
                    path = currentPath,
                    onReset = if (items.filtered) onResetFilters else null,
                )
                if (tags.isNotEmpty() && browseState is BrowseState.Browsed) {
                    TagFilterBar(
                        tags = tags,
                        activeTagFilter = activeTagFilter,
                        onTagClick = { tag ->
                            onActiveTagFilterChange(if (activeTagFilter?.id == tag.id) null else tag)
                        },
                    )
                }
                if (items.folders.isEmpty() && items.files.isEmpty()) {
                    if (loadingMore) {
                        BrowseLoadingCard(Modifier.weight(1f))
                    } else {
                        BrowseStateCard(
                            title = stringResource(when {
                                paged -> R.string.browse_no_matches_yet
                                items.filtered -> R.string.browse_no_matches
                                browseState is BrowseState.TagCollection -> R.string.browse_collection_empty
                                else -> R.string.browse_empty_directory
                            }),
                            message = stringResource(when {
                                items.filtered -> R.string.browse_no_matches_detail
                                browseState is BrowseState.TagCollection -> R.string.browse_collection_desc
                                else -> R.string.browse_empty_directory_detail
                            }),
                            modifier = Modifier.weight(1f),
                            actionLabel = if (paged) stringResource(R.string.browse_more_results) else null,
                            onAction = onLoadMore,
                        )
                    }
                } else {
                    BrowseContent(
                        folders = items.folders,
                        files = items.files,
                        onFolderClick = { folder ->
                            if (isSystemBrowse) onBrowseSystemPath(folder.path, folder.name)
                            else onBrowseFolder(folder.relativePath.ifEmpty { folder.name }, folder.name)
                        },
                        onVideoClick = onVideoClick,
                        onImageClick = { file -> onImageClick(file, items.files.filter { it.mediaType == "image" }) },
                        onTextClick = onTextClick,
                        onToggleFavorite = onToggleFavorite,
                        isFavorite = isFavorite,
                        onFileLongClick = onFileLongClick,
                        onFolderLongClick = onFolderLongClick,
                        modifier = Modifier.weight(1f),
                        state = state,
                        onSaveScrollPosition = onSaveScrollPosition,
                        onConsumeRestoreScroll = onConsumeRestoreScroll,
                        getScrollPosition = getScrollPosition,
                        getThumbnailUrl = getThumbnailUrl,
                        isSelected = isSelected,
                        videoEnabled = videoEnabled,
                        onVideoDisabledClick = onVideoDisabledClick,
                        onLoadMore = onLoadMore,
                        hasMore = paged,
                        loadingMore = loadingMore,
                        decorationFor = decorationFor,
                        onFolderToggleFavorite = onFolderToggleFavorite,
                    )
                }
            }
        }
    }
}
