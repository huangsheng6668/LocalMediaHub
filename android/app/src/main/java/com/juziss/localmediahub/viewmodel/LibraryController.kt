package com.juziss.localmediahub.viewmodel

import com.juziss.localmediahub.data.Folder
import com.juziss.localmediahub.data.LibraryDecoration
import com.juziss.localmediahub.data.MediaFile
import com.juziss.localmediahub.data.MediaRepository
import com.juziss.localmediahub.data.ReadingStatus
import com.juziss.localmediahub.network.NetworkResult
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.FlowPreview
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.debounce
import kotlinx.coroutines.launch

internal class LibraryController(
    private val repository: MediaRepository,
    private val sharedState: BrowseSharedState,
    private val clockNanos: () -> Long = System::nanoTime,
) {
    // BrowseNavigator appends immutable pages. Only reuse a successful prefix
    // for a short interval, never after a reload, replacement or account switch.
    private data class Listing(
        val path: String,
        val system: Boolean,
        val server: Long,
        val folders: List<Folder>,
        val files: List<MediaFile>,
        val startedAt: Long,
    )

    private var previous: Listing? = null
    private var generation = 0L

    @OptIn(FlowPreview::class)
    fun startCollecting(scope: CoroutineScope) {
        scope.launch {
            combine(sharedState.rawFolders, sharedState.rawFiles) { f, l -> f to l }
                .debounce(300)
                .collectLatest { (folders, files) -> loadDecorations(folders, files) }
        }
    }

    suspend fun loadDecorations(folders: List<Folder>, files: List<MediaFile>) {
        val request = ++generation
        val now = clockNanos()
        val server = repository.serverVersion
        val path = sharedState.currentPath.value
        val system = sharedState.isSystemBrowse.value
        val prefix = previous?.takeIf {
            it.path == path && it.system == system && it.server == server &&
                now - it.startedAt < 30_000_000_000L &&
                files.size > it.files.size && folders == it.folders &&
                files.subList(0, it.files.size) == it.files
        }
        if (previous?.server != server) sharedState.libraryStates.value = emptyMap()
        val paths = buildList {
            if (prefix == null) folders.forEach { add(it.path) }
            for (i in (prefix?.files?.size ?: 0) until files.size) {
                val file = files[i]
                if (file.mediaType == "text") add(file.path)
            }
        }
        val response = if (paths.isEmpty()) emptyMap() else {
            val result = repository.fetchDecorations(paths)
            // A failed page must be fetched again with the next append.
            if (result !is NetworkResult.Success) return
            result.data.states
        }
        if (request != generation || server != repository.serverVersion ||
            path != sharedState.currentPath.value || system != sharedState.isSystemBrowse.value) return
        if (prefix == null || response.isNotEmpty()) {
            sharedState.libraryStates.value = buildMap {
                if (prefix != null) putAll(sharedState.libraryStates.value)
                for ((p, badge) in response) {
                    val status = ReadingStatus.fromRaw(badge.status) ?: continue
                    put(p, LibraryDecoration(p, status, badge.percent, badge.lastReadAt))
                }
            }
        }
        previous = Listing(path, system, server, folders, files, prefix?.startedAt ?: now)
    }

    suspend fun setStatus(path: String, status: ReadingStatus?) {
        repository.setReadingStatus(path, status?.toRaw())
        previous = null
        loadDecorations(sharedState.rawFolders.value, sharedState.rawFiles.value) // 刷新徽章
    }

    fun setStatusFilter(s: ReadingStatus?) {
        sharedState.statusFilter.value = s
    }
}
