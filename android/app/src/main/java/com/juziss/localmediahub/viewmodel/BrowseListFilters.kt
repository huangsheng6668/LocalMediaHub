package com.juziss.localmediahub.viewmodel

import com.juziss.localmediahub.data.Folder
import com.juziss.localmediahub.data.LibraryDecoration
import com.juziss.localmediahub.data.MediaFile
import com.juziss.localmediahub.data.ReadingStatus
import com.juziss.localmediahub.data.Tag

/**
 * 标签过滤纯函数。无激活标签时原样返回入参（保持列表引用稳定），
 * 供组合层 `remember` 缓存使用。
 */
internal fun applyTagFilter(
    files: List<MediaFile>,
    fileTags: Map<String, List<Tag>>,
    activeTag: Tag?,
): List<MediaFile> {
    if (activeTag == null) return files
    return files.filter { fileTags[it.relativePath]?.any { tag -> tag.id == activeTag.id } == true }
}

internal fun applyBrowseFilters(
    folders: List<Folder>,
    files: List<MediaFile>,
    favorites: Set<String>,
    favoritesOnly: Boolean,
    statusFilter: ReadingStatus?,
    states: Map<String, LibraryDecoration>,
    fileTags: Map<String, List<Tag>> = emptyMap(),
    activeTag: Tag? = null,
): Pair<List<Folder>, List<MediaFile>> {
    if (statusFilter == null && !favoritesOnly) {
        return folders to applyTagFilter(files, fileTags, activeTag)
    }
    val outFolders = if (statusFilter != null) emptyList() else folders.filter { it.path in favorites }
    // fileTags covers the entire library. Probe it only for visible candidates.
    val outFiles = files.filter { file ->
        (statusFilter == null || (file.mediaType == "text" &&
            (states[file.path]?.status ?: ReadingStatus.UNREAD) == statusFilter)) &&
            (!favoritesOnly || file.relativePath in favorites) &&
            (activeTag == null || fileTags[file.relativePath]?.any { it.id == activeTag.id } == true)
    }
    return outFolders to outFiles
}

/** One projection feeds the grid, its counts and batch actions. */
internal data class BrowseItems(
    val folders: List<Folder> = emptyList(),
    val files: List<MediaFile> = emptyList(),
    val filtered: Boolean = false,
)

internal fun visibleBrowseItems(
    state: BrowseState,
    favorites: Set<String>,
    favoritesOnly: Boolean,
    status: ReadingStatus?,
    decorations: Map<String, LibraryDecoration>,
    tags: Map<String, List<Tag>>,
    tag: Tag?,
): BrowseItems {
    val (folders, files) = when (state) {
        is BrowseState.Browsed -> state.result.folders to state.result.files
        is BrowseState.SystemBrowsed -> state.result.folders to state.result.files
        is BrowseState.TagCollection -> return BrowseItems(files = state.files)
        is BrowseState.RootFolders -> return BrowseItems(
            folders = if (favoritesOnly) state.folders.filter { it.path in favorites } else state.folders,
            filtered = favoritesOnly,
        )
        else -> return BrowseItems()
    }
    val (visibleFolders, visibleFiles) = applyBrowseFilters(
        folders, files, favorites, favoritesOnly, status, decorations, tags, tag,
    )
    return BrowseItems(visibleFolders, visibleFiles, favoritesOnly || status != null || tag != null)
}

internal fun useImageWaterfall(folders: List<Folder>, files: List<MediaFile>): Boolean =
    folders.isEmpty() && files.isNotEmpty() && files.all { it.mediaType == "image" }
