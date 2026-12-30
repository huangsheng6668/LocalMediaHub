package com.juziss.localmediahub.ui.screen

import androidx.media3.datasource.DataSource
import androidx.media3.datasource.DataSpec
import androidx.media3.datasource.HttpDataSource
import androidx.media3.datasource.okhttp.OkHttpDataSource
import java.util.concurrent.TimeUnit
import okhttp3.OkHttpClient

internal fun playbackDataSourceFactory(
    client: OkHttpClient,
    link: PlaybackLink,
    mediaVersion: () -> Long = { 0L },
): DataSource.Factory {
    val network = playbackNetworkFactory(client, link)
    return DataSource.Factory { SeekRangeDataSource(network.createDataSource(), mediaVersion) }
}

// The unbuffered transport is also the control in the repeated-range workload.
internal fun playbackNetworkFactory(client: OkHttpClient, link: PlaybackLink): DataSource.Factory {
    val okClient = client.newBuilder()
        .cache(null) // Do not use the REST disk cache for streaming ranges.
        .readTimeout(15, TimeUnit.SECONDS)
        .addInterceptor { chain ->
            val request = chain.request()
            val source = when {
                // HLS may wait for a transcode slot plus the first fragment.
                request.url.encodedPath.endsWith("/hls/playlist") -> chain.withReadTimeout(45, TimeUnit.SECONDS)
                // Direct Range reads can resume at the exact failed byte.
                // Bound silence, not total time: slow transfers can keep moving.
                request.url.encodedPath.endsWith("/media/stream") -> chain
                    .withReadTimeout(5, TimeUnit.SECONDS)
                else -> chain
            }
            source.proceed(request)
        }
        .build()
    val upstream = OkHttpDataSource.Factory(okClient).setUserAgent("LocalMediaHub")
    return DataSource.Factory {
        val source = upstream.createDataSource()
        object : HttpDataSource by source {
            // Kotlin delegation skips this Java default method (empty headers).
            override fun getResponseHeaders() = source.responseHeaders

            override fun open(dataSpec: DataSpec): Long {
                link.awaitNetwork()
                return source.open(dataSpec)
            }
        }
    }
}
