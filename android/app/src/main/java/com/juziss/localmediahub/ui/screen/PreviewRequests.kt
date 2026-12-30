package com.juziss.localmediahub.ui.screen

import android.content.Context
import androidx.compose.ui.unit.IntSize
import coil3.request.CachePolicy
import coil3.request.ImageRequest
import coil3.size.Scale
import com.juziss.localmediahub.data.MediaFile
import java.util.UUID

internal val MediaFile.previewPath: String get() = path.ifBlank { relativePath }

internal fun adjacentImages(index: Int, size: Int, visible: List<Int>): List<Int> =
    listOf(index + 1, index - 1).filter { it in 0 until size && it !in visible }

/**
 * Use the application's bounded Coil memory cache for one open gallery. A new
 * gallery receives its own namespace, so reconnecting to the same URL cannot
 * reuse the previous session's private original. Never persist these originals.
 */
internal class PreviewRequests(private val context: Context, private val size: IntSize) {
    private val session = UUID.randomUUID().toString()

    fun build(file: MediaFile, url: String, retry: Boolean = false): ImageRequest =
        ImageRequest.Builder(context)
            .data(url)
            .size(size.width, size.height)
            .scale(Scale.FIT)
            .memoryCacheKeyExtra("preview", session)
            .memoryCacheKeyExtra("revision", "${file.modifiedTime}:${file.size}")
            .memoryCachePolicy(if (retry) CachePolicy.WRITE_ONLY else CachePolicy.ENABLED)
            .diskCachePolicy(CachePolicy.DISABLED)
            .build()
}
