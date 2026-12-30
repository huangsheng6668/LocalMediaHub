package com.juziss.localmediahub.data

import com.google.gson.reflect.TypeToken
import com.juziss.localmediahub.network.MediaHttp
import com.juziss.localmediahub.network.NetworkResult
import com.juziss.localmediahub.network.mapSuccess
import java.net.URLEncoder

/** Tags, favorites and reading state use HTTP exclusively. */
internal class LibraryApi(private val http: MediaHttp) {
    private val statusType = object : TypeToken<Map<String, String>>() {}.type

    suspend fun getTags(): NetworkResult<List<Tag>> =
        http.get("tags", object : TypeToken<List<Tag>>() {}.type)

    suspend fun createTag(name: String, color: String): NetworkResult<Tag> =
        http.post("tags", TagCreateRequest(name, color), Tag::class.java)

    suspend fun deleteTag(tagId: String): NetworkResult<Unit> =
        http.empty("tags/$tagId", "DELETE")

    private fun tagFileRoute(tagId: String, filePath: String) =
        "tags/$tagId/files/${encodePathSegments(normalizeRoutePath(filePath))}"

    suspend fun tagFile(tagId: String, filePath: String): NetworkResult<Map<String, String>> =
        http.post(tagFileRoute(tagId, filePath), emptyMap<String, String>(), statusType)

    suspend fun untagFile(tagId: String, filePath: String): NetworkResult<Map<String, String>> =
        http.empty(tagFileRoute(tagId, filePath), "DELETE").status()

    suspend fun getTaggedMedia(tagId: String): NetworkResult<List<MediaFile>> =
        http.get("tags/$tagId/media", object : TypeToken<List<MediaFile>>() {}.type)

    suspend fun getFileTags(paths: List<String>): NetworkResult<Map<String, List<Tag>>> {
        val route = if (paths.isEmpty()) "tags/file-tags" else paths.joinToString("&", "tags/file-tags?") {
            "path=${URLEncoder.encode(it, "UTF-8")}"
        }
        return http.get(route, object : TypeToken<Map<String, List<Tag>>>() {}.type)
    }

    suspend fun reportReadingState(
        path: String, chapterIndex: Int, paraIndex: Int, percent: Double, finished: Boolean,
        lastReadAt: Long, readSecondsDelta: Long,
    ): NetworkResult<Map<String, Any>> =
        http.post(
            "library/states",
            mapOf(
                "path" to path,
                "chapter_index" to chapterIndex,
                "para_index" to paraIndex,
                "percent" to percent,
                "finished" to finished,
                "last_read_at" to lastReadAt,
                "read_seconds_delta" to readSecondsDelta,
            ),
            object : TypeToken<Map<String, Any>>() {}.type,
        )

    suspend fun getStatsSummary(): NetworkResult<StatsSummaryResponse> =
        http.get("library/stats/summary", StatsSummaryResponse::class.java)

    suspend fun getReadingState(path: String): NetworkResult<ReadingStateResponse> =
        http.get("library/states?path=${URLEncoder.encode(path, "UTF-8")}", ReadingStateResponse::class.java)

    suspend fun setReadingStatus(path: String, status: String?): NetworkResult<Map<String, String>> =
        http.empty("library/states/status", "PUT", mapOf("path" to path, "status" to status)).status()

    suspend fun fetchDecorations(paths: List<String>): NetworkResult<DecorationsResponse> {
        if (paths.isEmpty()) return NetworkResult.Success(DecorationsResponse())
        val states = mutableMapOf<String, DecorationBadge>()
        val favorites = mutableListOf<String>()
        // Keep only a view of the current request rather than copying every
        // path into batches before the first network response.
        for (start in paths.indices step 500) {
            val chunk = paths.subList(start, minOf(start + 500, paths.size))
            val result = http.post<DecorationsResponse>(
                "library/decorations", mapOf("paths" to chunk), DecorationsResponse::class.java,
            )
            when (result) {
                is NetworkResult.Success -> {
                    states.putAll(result.data.states)
                    favorites.addAll(result.data.favorites)
                }
                is NetworkResult.Error -> return result
                NetworkResult.Loading -> return NetworkResult.Loading
            }
        }
        return NetworkResult.Success(DecorationsResponse(states, favorites))
    }

    suspend fun listServerFavorites(): NetworkResult<List<ServerFavorite>> =
        http.get("library/favorites", object : TypeToken<List<ServerFavorite>>() {}.type)

    suspend fun pushServerFavorite(rec: Map<String, Any?>): NetworkResult<Map<String, String>> =
        http.post("library/favorites", rec, statusType)

    suspend fun removeServerFavorite(path: String): NetworkResult<Map<String, String>> =
        http.empty("library/favorites?path=${URLEncoder.encode(path, "UTF-8")}", "DELETE").status()

    private fun NetworkResult<Unit>.status() = mapSuccess { mapOf("status" to "ok") }
}
