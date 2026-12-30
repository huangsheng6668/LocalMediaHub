package com.juziss.localmediahub.data

import com.google.gson.Gson
import com.juziss.localmediahub.ble.BleController
import com.juziss.localmediahub.ble.BleTransportFallback
import com.juziss.localmediahub.network.MediaHttp
import com.juziss.localmediahub.network.NetworkResult
import com.juziss.localmediahub.network.ServerConfig
import javax.inject.Inject
import kotlinx.coroutines.CoroutineScope
import okhttp3.OkHttpClient
import okhttp3.ResponseBody

/** Hilt entry point retained for existing ViewModels, synchronization jobs and downloads. */
class MediaRepository @Inject constructor(
    http: OkHttpClient,
    private val serverConfig: ServerConfig,
    private val bleController: BleController,
    bleTransportFallback: BleTransportFallback,
) {
    private val requests = MediaHttp(http, serverConfig)
    private val transport = MediaFailover(requests, bleController, bleTransportFallback)
    private val catalog = CatalogApi(requests, transport)
    private val library = LibraryApi(requests)
    private val chapters = ChapterSource(transport, ::chapterKey)

    val isBleDegraded = transport.isBleDegraded
    val bleDegradedEvents = transport.bleDegradedEvents
    internal val chapterServerVersion: Long get() = serverConfig.mediaVersion
    internal val chapterLinkVersion: Long get() = bleController.linkVersion

    /** DownloadWorker owns and closes the body, including a 416 range response. */
    class DownloadResponse(val body: ResponseBody, val code: Int)

    /**
     * Zero-touch pairing grant from POST /api/v1/pair:
     *  - [token]: the HTTP bearer token (present only when server.token is set)
     *  - [bleToken]: the DEDICATED BLE handshake key (present only when the
     *    server configured ble.token; the server.token fallback needs no
     *    separate distribution and is omitted)
     */
    data class LanPairGrant(val token: String?, val bleToken: String?) {
        companion object {
            private val gson = Gson()

            /** Parses the pairing body; null on unparseable/empty responses. */
            fun parse(body: String): LanPairGrant? = try {
                @Suppress("UNCHECKED_CAST")
                val map = gson.fromJson(body, Map::class.java) as? Map<String, Any>
                    ?: return null
                LanPairGrant(
                    token = map["token"] as? String,
                    bleToken = map["ble_token"] as? String,
                )
            } catch (_: Exception) {
                null
            }
        }
    }

    suspend fun downloadStreamResumable(url: String, offset: Long): NetworkResult<DownloadResponse> =
        requests.stream(url, offset, ::DownloadResponse)

    suspend fun getFolders(): NetworkResult<List<Folder>> =
        catalog.getFolders()

    suspend fun browseFolder(
        relativePath: String,
        forceNetwork: Boolean = false,
        sort: String? = null,
        order: String? = null,
        page: Int = 0,
        pageSize: Int = 0,
    ): NetworkResult<BrowseResult> =
        catalog.browseFolder(relativePath, forceNetwork, sort, order, page, pageSize)

    suspend fun getFolderFilesRecursive(relativePath: String): NetworkResult<List<MediaFile>> =
        catalog.getFolderFilesRecursive(relativePath)

    suspend fun downloadFolderZip(relativePath: String): NetworkResult<ResponseBody> =
        catalog.downloadFolderZip(relativePath)

    suspend fun search(query: String, currentPath: String = ""): NetworkResult<SearchResult> =
        catalog.search(query, currentPath)

    suspend fun getSystemDrives(): NetworkResult<List<String>> =
        catalog.getSystemDrives()

    suspend fun browseSystemPath(
        path: String,
        forceNetwork: Boolean = false,
        sort: String? = null,
        order: String? = null,
        page: Int = 0,
        pageSize: Int = 0,
    ): NetworkResult<SystemBrowseResult> =
        catalog.browseSystemPath(path, forceNetwork, sort, order, page, pageSize)

    suspend fun healthCheck(): NetworkResult<Map<String, String>> =
        requests.health()

    suspend fun tryLanPairing(): LanPairGrant? =
        requests.pairing()?.let(LanPairGrant::parse)

    /** Probe a candidate before committing it to the active authenticated session. */
    internal suspend fun healthCheck(candidate: String) = requests.health(candidate)

    internal suspend fun tryLanPairing(candidate: String): LanPairGrant? =
        requests.pairing(candidate)?.let(LanPairGrant::parse)

    suspend fun getTags(): NetworkResult<List<Tag>> =
        library.getTags()

    suspend fun createTag(name: String, color: String = "#808080"): NetworkResult<Tag> =
        library.createTag(name, color)

    suspend fun deleteTag(tagId: String): NetworkResult<Unit> =
        library.deleteTag(tagId)

    suspend fun tagFile(tagId: String, filePath: String): NetworkResult<Map<String, String>> =
        library.tagFile(tagId, filePath)

    suspend fun untagFile(tagId: String, filePath: String): NetworkResult<Map<String, String>> =
        library.untagFile(tagId, filePath)

    suspend fun getTaggedMedia(tagId: String): NetworkResult<List<MediaFile>> =
        library.getTaggedMedia(tagId)

    suspend fun getFileTags(paths: List<String> = emptyList()): NetworkResult<Map<String, List<Tag>>> =
        library.getFileTags(paths)

    suspend fun deletePath(path: String, recursive: Boolean): NetworkResult<String> =
        catalog.deletePath(path, recursive)

    suspend fun reportReadingState(
        path: String,
        chapterIndex: Int,
        paraIndex: Int,
        percent: Double,
        finished: Boolean,
        lastReadAt: Long,
        readSecondsDelta: Long = 0,
    ): NetworkResult<Map<String, Any>> =
        library.reportReadingState(path, chapterIndex, paraIndex, percent, finished, lastReadAt, readSecondsDelta)

    suspend fun getStatsSummary(): NetworkResult<StatsSummaryResponse> =
        library.getStatsSummary()

    suspend fun getReadingState(path: String): NetworkResult<ReadingStateResponse> =
        library.getReadingState(path)

    suspend fun setReadingStatus(path: String, status: String?): NetworkResult<Map<String, String>> =
        library.setReadingStatus(path, status)

    suspend fun fetchDecorations(paths: List<String>): NetworkResult<DecorationsResponse> =
        library.fetchDecorations(paths)

    suspend fun listServerFavorites(): NetworkResult<List<ServerFavorite>> =
        library.listServerFavorites()

    suspend fun pushServerFavorite(rec: Map<String, Any?>): NetworkResult<Map<String, String>> =
        library.pushServerFavorite(rec)

    suspend fun removeServerFavorite(path: String): NetworkResult<Map<String, String>> =
        library.removeServerFavorite(path)

    suspend fun getBookInfo(path: String): NetworkResult<Book> =
        catalog.getBookInfo(path)

    suspend fun getBookChapter(
        path: String,
        index: Int,
        onAppend: ((List<Block>) -> Unit)? = null,
        appendScope: CoroutineScope? = null,
    ): NetworkResult<BookChapterContent> =
        chapters.chapter(path, index, onAppend, appendScope)

    suspend fun downloadBookInfoSidecar(path: String): NetworkResult<ResponseBody> =
        catalog.downloadBookInfoSidecar(path)

    fun getMediaStreamUrl(absolutePath: String): String =
        catalog.mediaUrl("stream", absolutePath)

    fun getMediaThumbnailUrl(absolutePath: String, mtime: String = ""): String =
        catalog.mediaUrl("thumbnail", absolutePath, mtime)

    fun getMediaOriginalImageUrl(absolutePath: String): String =
        catalog.mediaUrl("original", absolutePath)
}
