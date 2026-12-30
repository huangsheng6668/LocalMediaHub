package com.juziss.localmediahub.viewmodel

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.juziss.localmediahub.data.FavoriteEntry
import com.juziss.localmediahub.data.FavoritesStore
import com.juziss.localmediahub.data.LastBrowseLocation
import com.juziss.localmediahub.data.LibrarySyncManager
import com.juziss.localmediahub.data.MediaFile
import com.juziss.localmediahub.data.MediaRepository
import com.juziss.localmediahub.data.PlaybackProgressEntry
import com.juziss.localmediahub.data.RecentActivityStore
import com.juziss.localmediahub.data.RecentMediaEntry
import com.juziss.localmediahub.data.ServerConfigStore
import com.juziss.localmediahub.network.NetworkResult
import com.juziss.localmediahub.network.ServerConfig
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharingStarted
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.launch
import javax.inject.Inject

@HiltViewModel
class HomeViewModel @Inject constructor(
    private val favoritesStore: FavoritesStore,
    private val recentActivityStore: RecentActivityStore,
    private val serverConfigStore: ServerConfigStore,
    private val serverConfig: ServerConfig,
    private val repository: MediaRepository,
    private val librarySyncManager: LibrarySyncManager,
) : ViewModel() {

    private companion object {
        /** Cap on the number of book tiles shown in the "我的书架" card. */
        const val BOOKSHELF_MAX_ITEMS: Int = 10
    }

    private val _uiState = MutableStateFlow(HomeUiState())
    val uiState: StateFlow<HomeUiState> = _uiState.asStateFlow()

    /**
     * "我的书架" tile data — the user's 10 most recently opened books.
     *
     * Source: [RecentActivityStore.getAllBookProgressFlow] (already sorted
     * by lastReadAt desc). We filter to formats the text reader supports
     * (txt/epub) and project each row into the lighter [RecentBookEntry]
     * shape that the Home composable consumes. Empty list = hide card.
     */
    val recentBooks: StateFlow<List<RecentBookEntry>> =
        recentActivityStore.getAllBookProgressFlow()
            .map { progressList ->
                progressList
                    .filter { isSupportedBookFormat(it.path) }
                    .take(BOOKSHELF_MAX_ITEMS)
                    .map { p ->
                        RecentBookEntry(
                            path = p.path,
                            title = p.path.substringAfterLast('/').substringAfterLast('\\').substringBeforeLast('.'),
                            chapterIndex = p.chapterIndex,
                            lastReadAt = p.lastReadAt,
                            format = bookFormatFromPath(p.path),
                        )
                    }
            }
            .stateIn(viewModelScope, SharingStarted.WhileSubscribed(5000), emptyList())

    private var refreshJob: Job? = null

    init {
        // Server selection is owned by the URL collector below. A late local update
        // must never switch the active server back or reset its loading state.
        viewModelScope.launch {
            combine(
                favoritesStore.favoriteFiles,
                recentActivityStore.recentMedia,
                recentActivityStore.playbackProgress,
                recentActivityStore.lastBrowseLocation,
                favoritesStore.favoriteEntries,
            ) { favs, recent, progress, loc, favEntries ->
                HomeRawInputs(favs, recent, progress, loc, favEntries)
            }.collect { raw ->
                _uiState.value = _uiState.value.copy(
                    favoriteFiles = raw.favoriteFiles.take(6),
                    recentMedia = raw.recentMedia,
                    continueWatching = filterContinueWatching(raw.playbackProgress),
                    lastBrowseLocation = raw.lastBrowseLocation,
                )
                favoriteAccessModes = raw.favoriteEntries
                    .mapNotNull { entry -> entry.file?.relativePath?.let { it to entry.isSystemBrowse } }
                    .toMap()
            }
        }

        viewModelScope.launch {
            serverConfigStore.serverUrl.distinctUntilChanged().collect { url ->
                refreshServer(url)
                if (url.isNotBlank()) librarySyncManager.ensureStarted()
            }
        }
    }

    fun refresh() = refreshServer(_uiState.value.serverLabel)

    private fun refreshServer(url: String) {
        refreshJob?.cancel()
        _uiState.value = _uiState.value.startRefresh(url)
        if (url.isBlank()) return
        serverConfig.setBaseUrl(url)
        refreshJob = viewModelScope.launch {
            val (folders, tags, fileTags) = coroutineScope {
                val libraries = async { repository.getFolders() }
                val tags = async { repository.getTags() }
                val fileTags = async { repository.getFileTags() }
                Triple(libraries.await(), tags.await(), fileTags.await())
            }
            ensureActive()
            _uiState.value = _uiState.value.finishRefresh(url, folders, tags, fileTags)
        }
    }

    fun getThumbnailUrl(entry: RecentMediaEntry): String {
        return repository.getMediaThumbnailUrl(entry.file.path, entry.file.modifiedTime)
    }

    fun getVideoStreamUrl(entry: RecentMediaEntry): String {
        return repository.getMediaStreamUrl(entry.file.path)
    }

    fun getOriginalImageUrl(entry: RecentMediaEntry): String {
        return repository.getMediaOriginalImageUrl(entry.file.path)
    }

    fun getVideoStreamUrl(entry: PlaybackProgressEntry): String {
        return repository.getMediaStreamUrl(entry.file.path)
    }

    private var favoriteAccessModes: Map<String, Boolean> = emptyMap()

    fun isFavoriteSystemBrowse(file: MediaFile): Boolean {
        return favoriteAccessModes[file.relativePath] == true
    }

    fun getFavoriteStreamUrl(file: MediaFile): String {
        return repository.getMediaStreamUrl(file.path)
    }

    private fun isSupportedBookFormat(path: String): Boolean {
        val ext = path.substringAfterLast('.', "").lowercase()
        return ext == "txt" || ext == "epub"
    }

    private fun bookFormatFromPath(path: String): String =
        path.substringAfterLast('.', "").lowercase()

    /**
     * 获取与指定媒体文件在同一目录下的所有图片文件列表。
     * 用于从首页（最近播放/收藏）打开图片时，支持左右滑动切换同目录下的其他图片。
     */
    suspend fun getSisterImages(file: MediaFile, isSystemBrowse: Boolean): List<MediaFile> {
        val parentPath = getParentPath(if (isSystemBrowse) file.path else file.relativePath)
        return try {
            if (isSystemBrowse) {
                when (val res = repository.browseSystemPath(parentPath)) {
                    is NetworkResult.Success -> {
                        val images = res.data.files.filter { it.mediaType == "image" }
                        if (images.any { it.relativePath == file.relativePath }) images else listOf(file)
                    }
                    else -> listOf(file)
                }
            } else {
                when (val res = repository.browseFolder(parentPath)) {
                    is NetworkResult.Success -> {
                        val images = res.data.files.filter { it.mediaType == "image" }
                        if (images.any { it.relativePath == file.relativePath }) images else listOf(file)
                    }
                    else -> listOf(file)
                }
            }
        } catch (e: Exception) {
            listOf(file)
        }
    }

    private fun getParentPath(path: String): String {
        val lastSlash = path.lastIndexOfAny(charArrayOf('/', '\\'))
        return if (lastSlash != -1) {
            path.substring(0, lastSlash)
        } else {
            ""
        }
    }
}

/** 过滤掉"已看完"(进度 >= 95%)的条目,只保留还会用到的续播记录。 */
internal fun filterContinueWatching(
    entries: List<PlaybackProgressEntry>,
): List<PlaybackProgressEntry> {
    return entries.filterNot { entry ->
        com.juziss.localmediahub.data.isCompleted(entry.positionMs, entry.durationMs)
    }
}

/** Snapshot of all store flows that feed HomeUiState. Internal only. */
private data class HomeRawInputs(
    val favoriteFiles: List<MediaFile> = emptyList(),
    val recentMedia: List<RecentMediaEntry> = emptyList(),
    val playbackProgress: List<PlaybackProgressEntry> = emptyList(),
    val lastBrowseLocation: LastBrowseLocation? = null,
    val favoriteEntries: List<FavoriteEntry> = emptyList(),
)
