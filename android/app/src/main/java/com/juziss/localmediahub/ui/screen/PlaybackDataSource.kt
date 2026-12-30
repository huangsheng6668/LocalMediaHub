package com.juziss.localmediahub.ui.screen

import androidx.media3.datasource.DataSource
import androidx.media3.datasource.okhttp.OkHttpDataSource
import java.util.concurrent.TimeUnit
import okhttp3.OkHttpClient

internal fun playbackDataSourceFactory(client: OkHttpClient): DataSource.Factory {
    val okClient = client.newBuilder()
        .cache(null) // Disable cache to prevent locking and disk thrashing on video streaming range requests
        // Bound stalled reads. HLS playlist generation can wait up to
        // 30 s for a transcode slot and 8 s for the first fragment.
        .readTimeout(15, TimeUnit.SECONDS)
        .addInterceptor { chain ->
            val request = chain.request()
            val source = if (request.url.encodedPath.endsWith("/hls/playlist")) {
                chain.withReadTimeout(45, TimeUnit.SECONDS)
            } else {
                chain
            }
            source.proceed(request)
        }
        .build()
    return OkHttpDataSource.Factory(okClient).setUserAgent("LocalMediaHub")
}
