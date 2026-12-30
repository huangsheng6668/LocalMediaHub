package com.juziss.localmediahub.viewmodel

import android.content.Context
import com.juziss.localmediahub.data.BrowseResult
import com.juziss.localmediahub.data.MediaFile
import com.juziss.localmediahub.data.MediaRepository
import com.juziss.localmediahub.data.RecentActivityStore
import com.juziss.localmediahub.data.SystemBrowseResult
import com.juziss.localmediahub.data.Tag
import com.juziss.localmediahub.network.NetworkResult
import com.juziss.localmediahub.network.userText
import dagger.hilt.android.qualifiers.ApplicationContext
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow

/**
 * BrowseViewModel delegate responsible for navigation (loadRoots / browseFolder /
 * navigateBack / etc), sort ordering, scroll-position persistence and the URL
 * builders for media playback.
 *
 * Round 18 refactor: extracted verbatim from BrowseViewModel. Shared state
 * (browseState / currentPath / sort orders / raw folders+files / tag filter)
 * is owned by [BrowseSharedState]; this delegate reads and writes those flows
 * directly. Scroll-position bookkeeping is private to this delegate because
 * no other delegate consumes it.
 *
 * Navigation entry points that previously wrapped their body in
 * `viewModelScope.launch { ... }` are now `suspend fun`s — the caller
 * (BrowseViewModel) supplies the coroutine scope. This keeps the delegate
 * free of Android lifecycle dependencies.
 */
internal class BrowseNavigator(
    @ApplicationContext private val appContext: Context,
    private val repository: MediaRepository,
    private val recentActivityStore: RecentActivityStore,
    private val sharedState: BrowseSharedState,
) {

    // ── Scroll position persistence ──────────────────────────
    private val _scrollPositions = mutableMapOf<String, Int>()
    private val _restoreScrollTo = MutableStateFlow<String?>(null)
    val restoreScrollTo: StateFlow<String?> = _restoreScrollTo.asStateFlow()

    // ── Paged folder browse (load-more) ──────────────────────
    // Folder listings are now server-sorted + paginated (see
    // /api/v1/folders/*/browse sort/order/page/page_size). Pages are appended
    // verbatim — the client must NOT re-sort them locally, or the page
    // composition (e.g. size-desc) would scramble. System-browse and tag
    // collections keep the legacy client-side BrowseSorter path.
    private val _hasMore = MutableStateFlow(false)
    val hasMore: StateFlow<Boolean> = _hasMore.asStateFlow()
    private val _loadingMore = MutableStateFlow(false)
    val loadingMore: StateFlow<Boolean> = _loadingMore.asStateFlow()
    private var nextPage = 1
    private var listingVersion = 0L

    private companion object {
        const val BROWSE_PAGE_SIZE = 100
    }

    /** Maps the client SortOrder to the server's sort/order query params. */
    private fun SortOrder.serverParams(): Pair<String, String> = when (this) {
        SortOrder.NAME_ASC -> "name" to "asc"
        SortOrder.NAME_DESC -> "name" to "desc"
        SortOrder.NUMERIC_ASC -> "numeric" to "asc"
        SortOrder.NUMERIC_DESC -> "numeric" to "desc"
        SortOrder.SIZE_ASC -> "size" to "asc"
        SortOrder.SIZE_DESC -> "size" to "desc"
        SortOrder.TIME_ASC -> "time" to "asc"
        SortOrder.TIME_DESC -> "time" to "desc"
    }

    private fun resetPaging() {
        listingVersion++
        _restoreScrollTo.value = null
        _hasMore.value = false
        _loadingMore.value = false
        nextPage = 1
    }

    fun saveScrollPosition(path: String, index: Int) {
        if (index > 0) _scrollPositions[path] = index else _scrollPositions.remove(path)
    }

    fun getScrollPosition(path: String): Int = _scrollPositions[path] ?: 0

    fun consumeRestoreScroll() {
        _restoreScrollTo.value = null
    }

    /** Load root folders. */
    suspend fun loadRoots() {
        resetPaging()
        sharedState.browseState.value = BrowseState.Loading
        sharedState.isSystemBrowse.value = false
        sharedState.activeTagFilter.value = null
        when (val result = repository.getFolders()) {
            is NetworkResult.Success -> {
                sharedState.browseState.value = BrowseState.RootFolders(result.data)
                sharedState.currentPath.value = ""
                sharedState.pathStack.value = emptyList()
            }
            is NetworkResult.Error -> {
                sharedState.browseState.value = BrowseState.Error(result.userText(appContext))
            }
            is NetworkResult.Loading -> {}
        }
    }

    /** Load system drives (full filesystem browse mode). */
    suspend fun loadSystemDrives() {
        resetPaging()
        sharedState.browseState.value = BrowseState.Loading
        sharedState.isSystemBrowse.value = true
        sharedState.activeTagFilter.value = null
        when (val result = repository.getSystemDrives()) {
            is NetworkResult.Success -> {
                val drives = result.data
                sharedState.browseState.value = BrowseState.SystemDrives(drives)
                sharedState.currentPath.value = ""
                sharedState.pathStack.value = emptyList()
            }
            is NetworkResult.Error -> {
                sharedState.browseState.value = BrowseState.Error(result.userText(appContext))
            }
            is NetworkResult.Loading -> {}
        }
    }

    /** Browse a system path (absolute path, any drive). */
    suspend fun browseSystemPath(absolutePath: String, folderName: String) {
        sharedState.browseState.value = BrowseState.Loading
        sharedState.pathStack.value = sharedState.pathStack.value + sharedState.currentPath.value
        sharedState.currentPath.value = absolutePath
        sharedState.isSystemBrowse.value = true

        // System directories are now server-sorted + paged exactly like
        // folder browse (page 1 reset; append further pages via loadMore).
        resetPaging()
        val (sort, order) = sharedState.fileSortOrder.value.serverParams()
        when (val result = repository.browseSystemPath(
            absolutePath,
            sort = sort,
            order = order,
            page = 1,
            pageSize = BROWSE_PAGE_SIZE,
        )) {
            is NetworkResult.Success -> {
                recentActivityStore.saveLastBrowseLocation(
                    path = absolutePath,
                    title = folderName,
                    isSystemBrowse = true,
                )
                _hasMore.value = result.data.hasMore
                nextPage = 2
                applySystemResult(result.data, serverSortedFiles = true)
            }
            is NetworkResult.Error -> sharedState.emitBrowseError(result.userText(appContext))
            is NetworkResult.Loading -> {}
        }
    }

    /** Browse into a specific folder (page 1 of the server-sorted listing). */
    suspend fun browseFolder(relativePath: String, folderName: String) {
        sharedState.browseState.value = BrowseState.Loading
        sharedState.pathStack.value = sharedState.pathStack.value + sharedState.currentPath.value
        sharedState.currentPath.value = relativePath

        resetPaging()
        val (sort, order) = sharedState.fileSortOrder.value.serverParams()
        when (val result = repository.browseFolder(
            relativePath,
            sort = sort,
            order = order,
            page = 1,
            pageSize = BROWSE_PAGE_SIZE,
        )) {
            is NetworkResult.Success -> {
                recentActivityStore.saveLastBrowseLocation(
                    path = relativePath,
                    title = folderName,
                    isSystemBrowse = false,
                )
                _hasMore.value = result.data.hasMore
                nextPage = 2
                applyFolderResult(result.data, serverSortedFiles = true)
            }
            is NetworkResult.Error -> sharedState.emitBrowseError(result.userText(appContext))
            is NetworkResult.Loading -> {}
        }
    }

    /** Go back to previous path level. */
    suspend fun navigateBack() {
        val stack = sharedState.pathStack.value
        if (stack.isEmpty()) {
            if (sharedState.browseState.value is BrowseState.TagCollection) {
                loadRoots()
                return
            }
            if (sharedState.isSystemBrowse.value) {
                loadSystemDrives()
            } else {
                loadRoots()
            }
            return
        }
        val previousPath = stack.last()
        sharedState.pathStack.value = stack.dropLast(1)

        // The departing grid must never record its position under the parent path.
        sharedState.browseState.value = BrowseState.Loading
        sharedState.currentPath.value = previousPath

        if (previousPath.isEmpty()) {
            if (sharedState.isSystemBrowse.value) {
                loadSystemDrives()
            } else {
                loadRoots()
            }
        } else if (sharedState.isSystemBrowse.value) {
            resetPaging()
            val (sort, order) = sharedState.fileSortOrder.value.serverParams()
            when (val result = repository.browseSystemPath(
                previousPath,
                sort = sort,
                order = order,
                page = 1,
                pageSize = BROWSE_PAGE_SIZE,
            )) {
                is NetworkResult.Success -> {
                    _hasMore.value = result.data.hasMore
                    nextPage = 2
                    applySystemResult(result.data, serverSortedFiles = true)
                    _restoreScrollTo.value = previousPath
                }
                is NetworkResult.Error -> sharedState.emitBrowseError(result.userText(appContext))
                is NetworkResult.Loading -> {}
            }
        } else {
            resetPaging()
            val (sort, order) = sharedState.fileSortOrder.value.serverParams()
            when (val result = repository.browseFolder(
                previousPath,
                sort = sort,
                order = order,
                page = 1,
                pageSize = BROWSE_PAGE_SIZE,
            )) {
                is NetworkResult.Success -> {
                    _hasMore.value = result.data.hasMore
                    nextPage = 2
                    applyFolderResult(result.data, serverSortedFiles = true)
                    _restoreScrollTo.value = previousPath
                }
                is NetworkResult.Error -> sharedState.emitBrowseError(result.userText(appContext))
                is NetworkResult.Loading -> {}
            }
        }
    }

    fun canGoBack(): Boolean = sharedState.pathStack.value.isNotEmpty()

    /**
     * Appends the next page of the currently browsed directory — both the
     * shared-library folder listings and system-browse directories are
     * server-sorted + paged. No-op unless the current state is a browsed
     * listing with more pages left.
     */
    suspend fun loadMore() {
        if (_loadingMore.value || !_hasMore.value) return
        val path = sharedState.currentPath.value
        if (path.isEmpty()) return
        // Ignore late pages after navigation or a sort change, including a return
        // to the same path while a previous request is still in flight.
        val version = listingVersion
        _loadingMore.value = true
        val (sort, order) = sharedState.fileSortOrder.value.serverParams()

        if (sharedState.isSystemBrowse.value) {
            val state = sharedState.browseState.value as? BrowseState.SystemBrowsed ?: run {
                _loadingMore.value = false
                return
            }
            val result = repository.browseSystemPath(
                path,
                sort = sort,
                order = order,
                page = nextPage,
                pageSize = BROWSE_PAGE_SIZE,
            )
            if (version != listingVersion) return
            when (result) {
                is NetworkResult.Success -> {
                    val accumulated = sharedState.rawFiles.value + result.data.files
                    sharedState.rawFiles.value = accumulated
                    _hasMore.value = result.data.hasMore
                    nextPage++
                    sharedState.browseState.value = BrowseState.SystemBrowsed(
                        SystemBrowseResult(
                            currentPath = state.result.currentPath,
                            drives = state.result.drives,
                            folders = state.result.folders,
                            files = accumulated,
                        )
                    )
                }
                is NetworkResult.Error -> {
                    // Keep the pages already loaded; scrolling again retries.
                }
                is NetworkResult.Loading -> {}
            }
            _loadingMore.value = false
            return
        }

        val state = sharedState.browseState.value as? BrowseState.Browsed ?: run {
            _loadingMore.value = false
            return
        }
        val result = repository.browseFolder(
            path,
            sort = sort,
            order = order,
            page = nextPage,
            pageSize = BROWSE_PAGE_SIZE,
        )
        if (version != listingVersion) return
        when (result) {
            is NetworkResult.Success -> {
                // Pages arrive already server-sorted — append verbatim so the
                // accumulated list keeps the server's global order.
                val accumulated = sharedState.rawFiles.value + result.data.files
                sharedState.rawFiles.value = accumulated
                _hasMore.value = result.data.hasMore
                nextPage++
                sharedState.browseState.value = BrowseState.Browsed(
                    state.result.copy(files = accumulated)
                )
            }
            is NetworkResult.Error -> {
                // Keep the pages already loaded; scrolling again retries.
            }
            is NetworkResult.Loading -> {}
        }
        _loadingMore.value = false
    }

    suspend fun setFolderSortOrder(order: SortOrder) {
        sharedState.folderSortOrder.value = order
        val rawFolders = sharedState.rawFolders.value
        if (rawFolders.isEmpty()) return
        val sortedFolders = withContext(Dispatchers.Default) {
            BrowseSorter.sortFolders(rawFolders, sharedState.folderSortOrder.value)
        }
        when (val state = sharedState.browseState.value) {
            is BrowseState.Browsed -> {
                sharedState.browseState.value = BrowseState.Browsed(
                    state.result.copy(folders = sortedFolders)
                )
            }
            is BrowseState.SystemBrowsed -> {
                sharedState.browseState.value = BrowseState.SystemBrowsed(SystemBrowseResult(
                    currentPath = state.result.currentPath,
                    drives = state.result.drives,
                    folders = sortedFolders,
                    files = state.result.files,
                ))
            }
            else -> {}
        }
    }

    suspend fun setFileSortOrder(order: SortOrder) {
        sharedState.fileSortOrder.value = order
        val state = sharedState.browseState.value
        // Folder AND system directories are server-sorted + paged: a new
        // order must re-fetch page 1 with the new key — re-sorting the
        // already-loaded partial page client-side would scramble the page
        // composition. Drives/root views and tag collections keep the legacy
        // client-side BrowseSorter path.
        if (sharedState.currentPath.value.isNotEmpty() &&
            (state is BrowseState.Browsed || state is BrowseState.SystemBrowsed)
        ) {
            refreshCurrentDirectory()
            return
        }
        val rawFiles = sharedState.rawFiles.value
        if (rawFiles.isEmpty()) return
        val sortedFiles = withContext(Dispatchers.Default) {
            BrowseSorter.sortFiles(rawFiles, sharedState.fileSortOrder.value)
        }
        when (val state = sharedState.browseState.value) {
            is BrowseState.Browsed -> {
                sharedState.browseState.value = BrowseState.Browsed(
                    state.result.copy(files = sortedFiles)
                )
            }
            is BrowseState.SystemBrowsed -> {
                sharedState.browseState.value = BrowseState.SystemBrowsed(SystemBrowseResult(
                    currentPath = state.result.currentPath,
                    drives = state.result.drives,
                    folders = state.result.folders,
                    files = sortedFiles,
                ))
            }
            is BrowseState.TagCollection -> {
                sharedState.browseState.value = BrowseState.TagCollection(
                    title = state.title,
                    files = sortedFiles,
                )
            }
            else -> {}
        }
    }

    /** 成功的文件夹浏览结果：存 raw、（按模式）排序、emit Browsed。 */
    private suspend fun applyFolderResult(data: BrowseResult, serverSortedFiles: Boolean = false) {
        sharedState.rawFolders.value = data.folders
        sharedState.rawFiles.value = data.files
        val sortedFolders = withContext(Dispatchers.Default) {
            BrowseSorter.sortFolders(data.folders, sharedState.folderSortOrder.value)
        }
        val sortedFiles = if (serverSortedFiles) {
            // Paged mode: the server already ordered this page; appending
            // pages preserves the global order. Re-sorting here would break
            // size/time/numeric compositions across page boundaries.
            data.files
        } else {
            withContext(Dispatchers.Default) {
                BrowseSorter.sortFiles(data.files, sharedState.fileSortOrder.value)
            }
        }
        sharedState.browseState.value = BrowseState.Browsed(
            data.copy(folders = sortedFolders, files = sortedFiles)
        )
    }

    /** 成功的系统浏览结果：存 raw、（按模式）排序、emit SystemBrowsed。 */
    private suspend fun applySystemResult(data: SystemBrowseResult, serverSortedFiles: Boolean = false) {
        sharedState.rawFolders.value = data.folders
        sharedState.rawFiles.value = data.files
        val sortedFolders = withContext(Dispatchers.Default) {
            BrowseSorter.sortFolders(data.folders, sharedState.folderSortOrder.value)
        }
        val sortedFiles = if (serverSortedFiles) {
            // Paged mode: the server already ordered this page (same contract
            // as applyFolderResult).
            data.files
        } else {
            withContext(Dispatchers.Default) {
                BrowseSorter.sortFiles(data.files, sharedState.fileSortOrder.value)
            }
        }
        sharedState.browseState.value = BrowseState.SystemBrowsed(
            SystemBrowseResult(
                currentPath = data.currentPath,
                drives = data.drives,
                folders = sortedFolders,
                files = sortedFiles,
            )
        )
    }

    fun getVideoStreamUrl(file: MediaFile): String {
        return repository.getMediaStreamUrl(file.path)
    }

    fun getThumbnailUrl(file: MediaFile): String {
        return repository.getMediaThumbnailUrl(file.path, file.modifiedTime)
    }

    fun getOriginalImageUrl(file: MediaFile): String {
        return repository.getMediaOriginalImageUrl(file.path)
    }

    suspend fun refreshCurrentDirectory(forceNetwork: Boolean = false) {
        val path = sharedState.currentPath.value
        val state = sharedState.browseState.value
        if (state is BrowseState.TagCollection) {
            val tag = sharedState.activeTagFilter.value
            if (tag != null) {
                openCollection(tag)
            }
            return
        }

        if (sharedState.isSystemBrowse.value) {
            if (path.isEmpty()) {
                loadSystemDrives()
            } else {
                resetPaging()
                val (sort, order) = sharedState.fileSortOrder.value.serverParams()
                when (val result = repository.browseSystemPath(
                    path,
                    forceNetwork = forceNetwork,
                    sort = sort,
                    order = order,
                    page = 1,
                    pageSize = BROWSE_PAGE_SIZE,
                )) {
                    is NetworkResult.Success -> {
                        _hasMore.value = result.data.hasMore
                        nextPage = 2
                        applySystemResult(result.data, serverSortedFiles = true)
                    }
                    is NetworkResult.Error -> sharedState.emitBrowseError(result.userText(appContext))
                    is NetworkResult.Loading -> {}
                }
            }
        } else {
            if (path.isEmpty()) {
                loadRoots()
            } else {
                resetPaging()
                val (sort, order) = sharedState.fileSortOrder.value.serverParams()
                when (val result = repository.browseFolder(
                    path,
                    forceNetwork = forceNetwork,
                    sort = sort,
                    order = order,
                    page = 1,
                    pageSize = BROWSE_PAGE_SIZE,
                )) {
                    is NetworkResult.Success -> {
                        _hasMore.value = result.data.hasMore
                        nextPage = 2
                        applyFolderResult(result.data, serverSortedFiles = true)
                    }
                    is NetworkResult.Error -> sharedState.emitBrowseError(result.userText(appContext))
                    is NetworkResult.Loading -> {}
                }
            }
        }
    }

    /** Mirrors BrowseViewModel.openCollection so refreshCurrentDirectory can
     *  re-enter a tag collection. Kept verbatim from BrowseViewModel except for
     *  sharedState substitutions. */
    suspend fun openCollection(tag: Tag) {
        resetPaging()
        sharedState.browseState.value = BrowseState.Loading
        sharedState.showFavoritesOnly.value = false
        sharedState.activeTagFilter.value = tag
        sharedState.currentPath.value = ""
        sharedState.pathStack.value = emptyList()
        sharedState.isSystemBrowse.value = false

        when (val result = repository.getTaggedMedia(tag.id)) {
            is NetworkResult.Success -> {
                sharedState.rawFolders.value = emptyList()
                sharedState.rawFiles.value = result.data
                val sortedFiles = withContext(Dispatchers.Default) {
                    BrowseSorter.sortFiles(result.data, sharedState.fileSortOrder.value)
                }
                sharedState.browseState.value = BrowseState.TagCollection(
                    title = tag.name,
                    files = sortedFiles,
                )
            }
            is NetworkResult.Error -> {
                sharedState.browseState.value = BrowseState.Error(result.userText(appContext))
            }
            is NetworkResult.Loading -> {}
        }
    }
}
