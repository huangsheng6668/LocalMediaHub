package com.juziss.localmediahub.data

import com.google.gson.reflect.TypeToken
import com.juziss.localmediahub.ble.BleProtocol
import com.juziss.localmediahub.network.MediaHttp
import com.juziss.localmediahub.network.NetworkResult
import com.juziss.localmediahub.network.mapSuccess
import java.net.URLEncoder
import okhttp3.ResponseBody

/** Catalog reads, file operations and media URLs. Only the supported reads can use BLE. */
internal class CatalogApi(private val http: MediaHttp, private val transport: MediaFailover) {
    suspend fun getFolders(): NetworkResult<List<Folder>> =
        transport.get("folders", object : TypeToken<List<Folder>>() {}.type, BleProtocol.ENDPOINT_FOLDERS)

    suspend fun browseFolder(
        relativePath: String, forceNetwork: Boolean, sort: String?, order: String?, page: Int, pageSize: Int,
    ): NetworkResult<BrowseResult> {
        val route = normalizeRoutePath(relativePath)
        val query = browseQuery(null, sort, order, page, pageSize)
        return transport.get(
            "folders/${encodePathSegments(route)}/browse$query", BrowseResult::class.java,
            BleProtocol.ENDPOINT_BROWSE_FOLDER, route, forceNetwork,
        )
    }

    suspend fun browseSystemPath(
        path: String, forceNetwork: Boolean, sort: String?, order: String?, page: Int, pageSize: Int,
    ): NetworkResult<SystemBrowseResult> =
        http.get("system/browse" + browseQuery(path, sort, order, page, pageSize),
            SystemBrowseResult::class.java, forceNetwork)

    private fun browseQuery(path: String?, sort: String?, order: String?, page: Int, pageSize: Int): String =
        buildList {
            if (path != null) add("path=${URLEncoder.encode(path, "UTF-8")}")
            if (!sort.isNullOrEmpty()) add("sort=${URLEncoder.encode(sort, "UTF-8")}")
            if (!order.isNullOrEmpty()) add("order=${URLEncoder.encode(order, "UTF-8")}")
            if (page > 0) add("page=$page")
            if (pageSize > 0) add("page_size=$pageSize")
        }.joinToString("&").let { if (it.isEmpty()) "" else "?$it" }

    suspend fun getFolderFilesRecursive(relativePath: String): NetworkResult<List<MediaFile>> =
        http.get("folders/${encodePathSegments(normalizeRoutePath(relativePath))}/files",
            object : TypeToken<List<MediaFile>>() {}.type)

    suspend fun downloadFolderZip(relativePath: String): NetworkResult<ResponseBody> =
        http.stream(http.url("folders/${encodePathSegments(normalizeRoutePath(relativePath))}/download")) { body, _ -> body }

    suspend fun search(query: String, currentPath: String): NetworkResult<SearchResult> {
        val q = URLEncoder.encode(query, "UTF-8")
        val p = if (currentPath.isNotEmpty()) "&path=${URLEncoder.encode(currentPath, "UTF-8")}" else ""
        return http.get("search?q=$q$p", SearchResult::class.java)
    }

    suspend fun getSystemDrives(): NetworkResult<List<String>> =
        http.get("system/drives", object : TypeToken<List<String>>() {}.type)

    suspend fun deletePath(path: String, recursive: Boolean): NetworkResult<String> =
        http.empty("system/delete", "POST", mapOf("path" to path, "recursive" to recursive))
            .mapSuccess { "Deleted successfully" }

    suspend fun getBookInfo(path: String): NetworkResult<Book> =
        transport.get("books/info?path=${URLEncoder.encode(path, "UTF-8")}",
            Book::class.java, BleProtocol.ENDPOINT_BOOK_INFO, path)

    suspend fun downloadBookInfoSidecar(path: String): NetworkResult<ResponseBody> =
        http.stream(http.url("books/info?path=${URLEncoder.encode(path, "UTF-8")}")) { body, _ -> body }

    fun mediaUrl(endpoint: String, path: String, mtime: String = ""): String = buildString {
        append(http.url("media/$endpoint?path="))
        append(URLEncoder.encode(path, "UTF-8"))
        // Coil keys its thumbnail cache by URL. Replaced files need distinct URLs.
        if (mtime.isNotEmpty()) {
            append("&mtime=")
            append(URLEncoder.encode(mtime, "UTF-8"))
        }
    }
}

internal fun normalizeRoutePath(path: String): String = path.replace('\\', '/').trim('/')

/** Encode each segment individually. In a URL path, literal plus and space are distinct. */
internal fun encodePathSegments(path: String): String =
    path.split("/").joinToString("/") { segment ->
        URLEncoder.encode(segment, "UTF-8").replace("+", "%20")
    }
