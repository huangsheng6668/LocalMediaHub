package com.juziss.localmediahub.ui.screen

import android.net.Uri
import androidx.compose.ui.unit.IntSize
import androidx.media3.common.C
import androidx.media3.common.PlaybackException
import androidx.media3.datasource.DataSpec
import androidx.media3.datasource.HttpDataSource
import androidx.media3.exoplayer.source.LoadEventInfo
import androidx.media3.exoplayer.source.MediaLoadData
import androidx.media3.exoplayer.upstream.LoadErrorHandlingPolicy
import androidx.test.core.app.ApplicationProvider
import coil3.request.CachePolicy
import com.juziss.localmediahub.R
import com.juziss.localmediahub.data.MediaFile
import java.io.InterruptedIOException
import java.net.SocketTimeoutException
import javax.net.ssl.SSLHandshakeException
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

@RunWith(RobolectricTestRunner::class)
class MediaRecoveryTest {
    private val url = "http://example.test/api/v1/media/stream?path=video"
    private val spec get() = DataSpec(Uri.parse(url))
    private fun httpError(status: Int, after: String? = null) =
        HttpDataSource.InvalidResponseCodeException(
            status, null, null, after?.let { mapOf("Retry-After" to listOf(it)) } ?: emptyMap(),
            spec, byteArrayOf(),
        )

    @Test
    fun retriesAreBoundedAndRespectRetryAfter() {
        val timeout = SocketTimeoutException()
        assertEquals(800L, playbackRetryDelayMs(timeout, 1, false))
        assertEquals(2_000L, playbackRetryDelayMs(timeout, 2, false))
        assertEquals(C.TIME_UNSET, playbackRetryDelayMs(timeout, 3, false))
        assertEquals(5_000L, playbackRetryDelayMs(httpError(503, "5"), 1, false))
        assertEquals(C.TIME_UNSET, playbackRetryDelayMs(httpError(503, "120"), 1, false))
    }

    @Test
    fun permanentErrorsLocalFilesAndCancellationNeverRetry() {
        listOf(400, 401, 403, 404, 416, 429).forEach {
            assertEquals(C.TIME_UNSET, playbackRetryDelayMs(httpError(it), 1, false))
        }
        assertEquals(C.TIME_UNSET, playbackRetryDelayMs(SocketTimeoutException(), 1, true))
        assertEquals(C.TIME_UNSET, playbackRetryDelayMs(SSLHandshakeException("certificate"), 1, false))
        assertEquals(C.TIME_UNSET, playbackRetryDelayMs(InterruptedIOException(), 1, false))
    }

    @Test
    fun overlappingHlsLoadsKeepTheirOwnRecoveryState() = runTest {
        val policy = PlaybackRetryPolicy(local = false)
        fun load(id: Long) = LoadErrorHandlingPolicy.LoadErrorInfo(
            LoadEventInfo(id, spec, 0L), MediaLoadData(C.DATA_TYPE_MEDIA), SocketTimeoutException(), 1,
        )
        policy.getRetryDelayMsFor(load(1))
        policy.getRetryDelayMsFor(load(2))
        policy.onLoadTaskConcluded(1)
        assertTrue(policy.reconnecting.first())
        policy.onLoadTaskConcluded(2)
        assertFalse(policy.reconnecting.first())
    }

    @Test
    fun credentialFailureAndMissingVideoGiveSpecificFeedback() {
        fun failure(code: Int) = PlaybackException("request", httpError(code), PlaybackException.ERROR_CODE_IO_BAD_HTTP_STATUS)
        assertEquals(R.string.player_auth_error, playbackFailureReason(failure(401), false, true))
        assertEquals(R.string.player_missing_file, playbackFailureReason(failure(404), false, false))
        assertEquals(R.string.player_network_error, playbackFailureReason(failure(404), false, true))
    }

    @Test
    fun galleryKeysRespectRevisionsAndDoNotCrossSessions() {
        val photo = MediaFile("photo.png", "/photo.png", "photo.png", 10, "v1", "image", "png")
        fun session() = PreviewRequests(ApplicationProvider.getApplicationContext(), IntSize(480, 800))
        val gallery = session()
        val original = gallery.build(photo, url)
        assertEquals(CachePolicy.DISABLED, original.diskCachePolicy)
        assertEquals(original.memoryCacheKeyExtras, gallery.build(photo, url).memoryCacheKeyExtras)
        assertNotEquals(original.memoryCacheKeyExtras, gallery.build(photo.copy(modifiedTime = "v2"), url).memoryCacheKeyExtras)
        assertNotEquals(original.memoryCacheKeyExtras, session().build(photo, url).memoryCacheKeyExtras)
        assertEquals(CachePolicy.WRITE_ONLY, gallery.build(photo, url, retry = true).memoryCachePolicy)
    }

    @Test
    fun neighborsExcludeVisibleImagesAndOutOfBoundsRequests() {
        assertEquals(emptyList<Int>(), adjacentImages(0, 1, listOf(0)))
        assertEquals(listOf(1), adjacentImages(0, 4, listOf(0)))
        assertEquals(listOf(3, 1), adjacentImages(2, 4, listOf(2)))
        assertEquals(listOf(1), adjacentImages(2, 4, listOf(2, 3)))
        assertEquals(listOf(2), adjacentImages(3, 4, listOf(3)))
    }
}
