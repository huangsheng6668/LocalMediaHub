package com.juziss.localmediahub.ui.screen

import android.content.Context
import androidx.media3.common.MediaItem
import androidx.media3.datasource.DataSource
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import androidx.media3.exoplayer.source.MediaSource
import androidx.media3.exoplayer.source.ProgressiveMediaSource

/**
 * The default 1 MiB check can fall beyond an entire cached seek prefix.
 * Check the buffer sooner without changing the size of HTTP requests. Local
 * files and transcode fallback still go through the regular type selection.
 */
internal const val DIRECT_LOAD_CHECK_BYTES = 128 * 1024

internal class PlaybackSources(context: Context, data: DataSource.Factory, policy: PlaybackRetryPolicy) {
    val standard = DefaultMediaSourceFactory(context)
        .setDataSourceFactory(data)
        .setLoadErrorHandlingPolicy(policy)
    private val progressive = ProgressiveMediaSource.Factory(data)
        .setContinueLoadingCheckIntervalBytes(DIRECT_LOAD_CHECK_BYTES)
        .setLoadErrorHandlingPolicy(policy)

    fun create(item: MediaItem): MediaSource {
        val config = item.localConfiguration
        val uri = config?.uri
        val direct = uri != null && (uri.scheme == "http" || uri.scheme == "https") &&
            uri.path?.endsWith("/media/stream") == true && config.mimeType == null &&
            uri.getQueryParameter("transcode") != "true"
        return if (direct) progressive.createMediaSource(item) else standard.createMediaSource(item)
    }
}
