package com.juziss.localmediahub.ui.screen

import android.net.Uri
import androidx.media3.common.C
import androidx.media3.datasource.DataSource
import androidx.media3.datasource.DataSpec
import androidx.media3.datasource.TransferListener
import androidx.media3.datasource.HttpDataSource
import java.io.IOException
import java.io.InterruptedIOException
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertSame
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

private const val URL = "http://lan.test/api/v1/media/stream?path=a.mp4"
private const val MODIFIED = "Wed, 21 Oct 2015 07:28:00 GMT"
private const val BLOCK = 64 * 1024

// An open-ended 206 response with bytes determined by absolute position.
// No actual 5 GiB array, network, wall-clock sleeps or decoder.
private class RangeUpstream : DataSource {
    val requests = mutableListOf<DataSpec>()
    var networkBytes = 0L
    var failure: IOException? = null
    var closes = 0
    var headerReads = 0
    var size = 5L shl 30
    var extra = emptyMap<String, List<String>>()
    var redirect = false
    var status = 0
    var reject = false
    var unknownLength = false
    private var current: Uri? = null
    private var cursor = 0L
    private var end = 0L
    private var headers = emptyMap<String, List<String>>()

    override fun open(dataSpec: DataSpec): Long {
        check(current == null)
        requests += dataSpec
        current = if (redirect) Uri.parse("$URL&redirect=1") else dataSpec.uri
        failure?.let { throw it }
        if (status != 0) throw HttpDataSource.InvalidResponseCodeException(
            status, null, null, emptyMap(), dataSpec, byteArrayOf(),
        )
        if (reject) throw IOException("precondition failed")
        cursor = dataSpec.position
        end = if (dataSpec.length == C.LENGTH_UNSET.toLong()) size else cursor + dataSpec.length
        headers = mapOf(
            "last-modified" to listOf(MODIFIED),
            "content-range" to listOf("bytes $cursor-${end - 1}/$size"),
            "content-length" to listOf((end - cursor).toString()),
        ) + extra
        return if (unknownLength) C.LENGTH_UNSET.toLong() else end - cursor
    }

    override fun read(buffer: ByteArray, offset: Int, length: Int): Int {
        check(current != null)
        if (length == 0) return 0
        if (cursor == end) return C.RESULT_END_OF_INPUT
        val n = minOf(length.toLong(), end - cursor).toInt()
        repeat(n) { buffer[offset + it] = ((cursor + it) % 251).toByte() }
        networkBytes += n
        cursor += n
        return n
    }

    override fun getResponseHeaders() = headers.also { headerReads++ }
    override fun getUri() = current
    override fun addTransferListener(transferListener: TransferListener) = Unit
    override fun close() {
        check(current != null)
        current = null
        closes++
    }
}

@RunWith(RobolectricTestRunner::class)
class SeekRangeDataSourceTest {
    private val network = RangeUpstream()
    private var version = 1L
    private var time = 0L
    private val source: DataSource = SeekRangeDataSource(network, { version }, { time })
    private fun spec(at: Long = 17) = DataSpec.Builder().setUri(URL).setPosition(at).build()

    private fun verifyBytes(at: Long, count: Int) {
        val bytes = ByteArray(count + 2)
        var n = 0
        while (n < count) {
            val read = source.read(bytes, n + 1, count - n)
            assertTrue("unexpected EOF at ${at + n}", read > 0)
            n += read
        }
        val expected = ByteArray(count + 2)
        repeat(count) { expected[it + 1] = ((at + it) % 251).toByte() }
        assertArrayEquals(expected, bytes)
    }

    private fun fetch(request: DataSpec, count: Int = 4) {
        try {
            source.open(request)
            verifyBytes(request.position, count)
        } finally {
            source.close()
        }
    }

    @Test fun overlappingReplayCrossesBlockAndOnlyOpensMissingSuffixOnDemand() {
        val start = spec().withAdditionalHeaders(mapOf("Icy-MetaData" to "1"))
        fetch(start, BLOCK + 7)
        val overlap = start.subrange(BLOCK - 3L)
        assertEquals(network.size - overlap.position, source.open(overlap))
        assertEquals(overlap.uri, source.uri)
        assertEquals(listOf("bytes ${overlap.position}-${network.size - 1}/${network.size}"),
            source.responseHeaders["Content-Range"])
        verifyBytes(overlap.position, 10)
        assertEquals(1, network.requests.size)
        val suffix = overlap.position + 10
        verifyBytes(suffix, 20)
        source.close()
        assertEquals(suffix, network.requests.last().position)
        assertEquals(MODIFIED, network.requests.last().httpRequestHeaders["If-Unmodified-Since"])
        assertEquals("1", network.requests.last().httpRequestHeaders["Icy-MetaData"])
        fetch(overlap.subrange(8), 22)
        assertEquals(2, network.requests.size)
        assertEquals(2, network.closes)
        assertNull(source.uri)
    }

    @Test fun oneHeaderSnapshotPerResponseAcrossReplayAndReopenAtTheCut() {
        val at = spec()
        source.open(at)
        val headers = source.responseHeaders
        assertSame(headers, source.responseHeaders)
        verifyBytes(at.position, 8)
        source.close()
        assertEquals(1, network.headerReads)

        fetch(at.subrange(2), 12) // replay six, then validate the suffix
        assertEquals(2, network.headerReads)
        fetch(at.subrange(14), 8) // exact retry at the first missing byte
        assertEquals(3, network.headerReads)
        assertEquals(listOf(17L, 25L, 31L), network.requests.map { it.position })
        network.requests.drop(1).forEach {
            assertEquals(MODIFIED, it.httpRequestHeaders["If-Unmodified-Since"])
        }
    }

    @Test fun overlappingIntervalsReplayTheirUnionAndOnlyValidateBeyondIt() {
        fetch(spec(1_000_000), 8 * BLOCK)
        fetch(spec(900_000), 3 * BLOCK)
        val networkBefore = network.networkBytes
        fetch(spec(950_000), 4 * BLOCK)
        fetch(spec(1_020_000), 4 * BLOCK)
        assertEquals(networkBefore, network.networkBytes)
        assertEquals(2, network.requests.size)

        val end = 1_000_000L + 8 * BLOCK
        fetch(spec(950_000), (end - 950_000).toInt() + 1)
        assertEquals(networkBefore + 1, network.networkBytes)
        assertEquals(end, network.requests.last().position)
        assertEquals(MODIFIED, network.requests.last().httpRequestHeaders["If-Unmodified-Since"])
    }

    @Test fun handoffPreservesLongPrefixAndAnOverlapHitKeepsTheFarthestEnd() {
        val long = spec(1_000_000)
        val short = spec(900_000)
        fetch(long, 24 * BLOCK)
        fetch(short, 6 * BLOCK)
        // Start before the full slot, cross into it and demand one more
        // byte. The handoff offset must not become a new eviction boundary.
        fetch(short.subrange(50_000), 50_000 + 24 * BLOCK + 1)
        assertEquals(long.position + 24 * BLOCK, network.requests.last().position)
        fetch(long.subrange(2L * BLOCK), 1) // both slots cover this position
        fetch(spec(4_000_000), 1) // evict the shorter slot
        fetch(long, 1)
        assertEquals(4, network.requests.size)
    }

    @Test fun handoffDoesNotBridgeAGapOrUseAnExpiredOrReplacedRange() {
        fetch(spec(201), 100)
        fetch(spec(100), 100)
        fetch(spec(150), 60)
        assertEquals(200L, network.requests.last().position)

        for (rotate in listOf(false, true)) {
            version++
            time = 0
            fetch(spec(180), 100)
            time = 11_000
            fetch(spec(100), 100)
            source.open(spec(150))
            verifyBytes(150, 50)
            if (rotate) {
                version++
                assertThrows(IOException::class.java) { source.read(ByteArray(1), 0, 1) }
            } else {
                time = 12_000
                verifyBytes(200, 1)
                assertEquals(200L, network.requests.last().position)
            }
            source.close()
        }
    }

    @Test fun evictedStorageOnlyExposesOverwrittenBytesAcrossUnevenBlockBoundaries() {
        fetch(spec(17), 24 * BLOCK)
        fetch(spec(3_000_000), BLOCK - 1)
        val at = spec(5_000_000)
        fetch(at, BLOCK + 7)
        val before = network.networkBytes
        fetch(at, BLOCK + 7)
        assertEquals(before, network.networkBytes)
        fetch(at.subrange(BLOCK - 1L), BLOCK + 19)
        assertEquals(at.position + BLOCK + 7, network.requests.last().position)
        assertEquals(before + BLOCK + 11, network.networkBytes)
        val reads = network.requests.size
        fetch(at, 2 * BLOCK + 18)
        assertEquals(reads, network.requests.size)
    }

    @Test fun expiresFromCreationAndSeparatesSourceAndCredentialIdentity() {
        val first = spec()
        fetch(first)
        time = 11_999
        fetch(first)
        assertEquals(1, network.requests.size)
        time = 12_000
        fetch(first)
        version++
        fetch(first)
        assertEquals(3, network.requests.size)
        for (changed in listOf(
            first.buildUpon().setKey("other").build(),
            first.buildUpon().setUriPositionOffset(1).build(),
            first.buildUpon().setFlags(DataSpec.FLAG_MIGHT_NOT_USE_FULL_NETWORK_SPEED).build(),
            first.withUri(Uri.parse("$URL&other=1")),
            first.withAdditionalHeaders(mapOf("Icy-MetaData" to "1")),
        )) {
            val before = network.requests.size
            fetch(changed)
            fetch(changed)
            fetch(first)
            assertEquals(before + 2, network.requests.size)
        }
    }

    @Test fun bypassesNonProgressiveAndNonReplayableRequests() {
        for (request in listOf(
            spec(0), spec().subrange(0, 4), spec().withUri(Uri.parse("$URL&transcode=true")),
            spec().withUri(Uri.parse("http://lan.test/api/v1/media/hls/segment")),
            spec().buildUpon().setFlags(DataSpec.FLAG_ALLOW_GZIP).build(),
            spec().buildUpon().setHttpMethod(DataSpec.HTTP_METHOD_POST).build(),
            spec().withAdditionalHeaders(mapOf("Authorization" to "test")),
        )) {
            val before = network.requests.size
            repeat(2) { fetch(request) }
            assertEquals(before + 2, network.requests.size)
        }
    }

    @Test fun bypassesUnvalidatedRedirectedOrNonCacheableResponses() {
        for (headers in listOf(
            mapOf("last-modified" to emptyList<String>()),
            mapOf("last-modified" to listOf(" ")),
            mapOf("Last-Modified" to listOf(MODIFIED)), // duplicate, different case
            mapOf("last-modified" to listOf(MODIFIED, MODIFIED)),
            mapOf("Content-Range" to listOf("bytes 17-${network.size - 1}/${network.size}")),
            mapOf("content-range" to listOf("bytes 0-5/6")),
            mapOf("Content-Encoding" to listOf("gzip", "br")),
            mapOf("cache-control" to listOf("private", "No-Store")),
            mapOf("Cache-Control" to listOf("no-cache")),
        )) {
            network.extra = headers
            val before = network.requests.size
            repeat(2) { fetch(spec()) }
            assertEquals(headers.toString(), before + 2, network.requests.size)
        }
        network.extra = emptyMap()
        network.redirect = true
        val before = network.requests.size
        repeat(2) { fetch(spec()) }
        assertEquals(before + 2, network.requests.size)
    }

    @Test fun unknownLengthInvalidatesOlderPrefixesForTheSameUri() {
        fetch(spec())
        network.unknownLength = true
        fetch(spec(100))
        network.unknownLength = false
        fetch(spec())
        assertEquals(listOf(17L, 100L, 17L), network.requests.map { it.position })
    }

    @Test fun cancellationAndCredentialRotationStopReplayBeforeReturningBytes() {
        fetch(spec())
        source.open(spec())
        try {
            assertThrows(InterruptedIOException::class.java) {
                Thread.currentThread().interrupt()
                source.read(ByteArray(1), 0, 1)
            }
        } finally {
            Thread.interrupted()
            source.close()
        }
        source.open(spec())
        version++
        assertThrows(IOException::class.java) { source.read(ByteArray(1), 0, 1) }
        source.close()
        fetch(spec())
        assertEquals(2, network.requests.size)
    }

    @Test fun keepsOnlyTwoRecentPrefixesAndCapsEachAtTwentyFourBlocks() {
        val limit = 24 * BLOCK
        fetch(spec(), limit + 5)
        fetch(spec(17L + limit - 1), 2)
        assertEquals(listOf(17L), network.requests.map { it.position })
        for (offset in listOf(3L, 0L, 4L, 0L, 3L)) fetch(spec(17L + (offset shl 20)))
        assertEquals(listOf(3L, 4L, 3L), network.requests.drop(1).map { (it.position - 17) shr 20 })
    }

    @Test fun spareSlotHasAHardLimitAndRemainsContiguousAcrossTheBoundary() {
        val limit = BLOCK * 24
        fetch(spec(), 2 * limit + 5)
        fetch(spec(17L + limit - 2), limit + 4)
        assertEquals(listOf(17L, 17L + 2 * limit), network.requests.map { it.position })
    }

    @Test fun aTemporaryOutagePreservesValidatedDataButAuthenticationFailureClearsIt() {
        for (status in listOf(503, 401, 403)) {
            val first = spec(980L)
            fetch(first)
            network.status = status
            assertThrows(IOException::class.java) { fetch(first.subrange(4)) }
            network.status = 0
            val count = network.requests.size
            fetch(first)
            assertEquals(count + (if (status == 503) 0 else 1), network.requests.size)
        }
    }

    @Test fun retryAfterOutageCannotJoinBytesFromAReplacementFile() {
        for (changeSize in listOf(false, true)) {
            network.extra = emptyMap()
            val first = spec(if (changeSize) 500L else 17L)
            fetch(first)
            val retry = first.subrange(4)
            network.status = 503
            assertThrows(IOException::class.java) { fetch(retry) }
            network.status = 0
            if (changeSize) network.size++ else {
                network.extra = mapOf("last-modified" to listOf("Thu, 22 Oct 2015 07:28:00 GMT"))
            }
            assertThrows(IOException::class.java) { fetch(retry) }
            assertEquals(MODIFIED, network.requests.last().httpRequestHeaders["If-Unmodified-Since"])
            val count = network.requests.size
            assertEquals(count, network.closes)
            fetch(first)
            assertEquals(count + 1, network.requests.size)
        }
    }

    @Test fun returnToPreviousKeyframeAfterRetryDoesNotRefetchItsBytes() {
        // R6 recording, trial 1. Read in blocks to mirror a continuous loader.
        val initial = 9_651_853L
        val retry = 12_043_917L
        time = 6_200
        source.open(spec(initial))
        verifyBytes(initial, 24 * BLOCK)
        time = 9_500
        verifyBytes(initial + 24 * BLOCK, (retry - initial).toInt() - 24 * BLOCK)
        source.close()
        time = 11_300
        network.status = 503
        assertThrows(IOException::class.java) { fetch(spec(retry)) }
        network.status = 0
        time = 13_520
        fetch(spec(retry), 2_336 * 1024)
        time = 18_500
        fetch(spec(8_451_055), 336 * 1024)
        time = 19_400
        fetch(spec(11_656_797), 416 * 1024)
        assertEquals(listOf(initial, retry, retry, 8_451_055L), network.requests.map { it.position })
        // A matching conditional retry at 13,520 ms revalidated the tail.
        time = 25_519
        fetch(spec(11_656_797))
        assertEquals(4, network.requests.size)
        time = 25_520
        fetch(spec(11_656_797))
        assertEquals(5, network.requests.size)
    }

    @Test fun alternatingAfterOutageKeepsTheSixthAndFinalKeyframesWarm() {
        // Device trial 1. Simulate fixed demuxer budgets for both versions.
        val base = 9_651_853L
        val retry = 12_043_917L
        time = 6_200
        source.open(spec(base))
        verifyBytes(base, 24 * BLOCK)
        time = 9_500
        verifyBytes(base + 24 * BLOCK, (retry - base).toInt() - 24 * BLOCK)
        source.close()
        time = 11_300
        network.status = 503
        assertThrows(IOException::class.java) { fetch(spec(retry)) }
        network.status = 0
        time = 13_690
        fetch(spec(retry), 2_336 * 1024)
        val keyframes = listOf(8_451_055L, 11_656_797L, 8_858_268L, 12_056_693L)
        val visits = listOf(0, 1, 0, 1, 2, 3, 2, 3, 2, 3)
        val sizes = listOf(348_256, 950_000, 696_226, 950_000, 618_807,
            679_498, 810_990, 679_498, 810_990, 810_807)
        val upstream = mutableListOf<Long>()
        val prior = network.requests.size
        visits.forEachIndexed { i, key ->
            time = 18_480L + 900L * i
            val requests = network.requests.size
            val position = keyframes[key]
            fetch(spec(position), sizes[i])
            upstream += if (network.requests.size == requests) 0L
                else position + sizes[i] - network.requests.last().position
        }
        println("Seek network bytes per step = $upstream, requests = ${network.requests.size - prior}")
        assertEquals(listOf(348_256L, 0L, 347_970L, 0L, 329_794L, 0L, 192_183L, 0L, 0L, 0L), upstream)
        assertEquals(4, network.requests.size - prior)
    }

    @Test fun interruptedSixthSuffixThenReturnToBothTargets() {
        exerciseInterruptedSuffix(contiguous = true)
    }

    @Test fun interruptedSuffixWithUnrelatedFirstSlotKeepsOriginalBoundary() {
        exerciseInterruptedSuffix(contiguous = false)
    }

    private fun exerciseInterruptedSuffix(contiguous: Boolean) {
        // A contiguous retry now covers the old interruption point. Force
        // cancellation at the actual end in both layouts, before any new byte.
        val initial = 9_651_853L
        val tail = initial + 24 * BLOCK
        time = 6_200
        if (contiguous) {
            source.open(spec(initial))
            verifyBytes(initial, 24 * BLOCK)
            time = 9_500
            verifyBytes(tail, (12_043_917 - tail).toInt())
            source.close()
        } else {
            fetch(spec(100L))
            time = 9_500
            fetch(spec(tail), (12_043_917 - tail).toInt())
        }
        time = 13_700
        fetch(spec(12_043_917L), 2_336 * 1024)
        val left = 8_858_268L
        val right = 12_056_693L
        time = 18_507
        fetch(spec(8_451_055), 328_688)
        time = 19_408
        fetch(spec(11_656_797), 946_187)
        time = 20_295
        fetch(spec(left), 329_017)
        time = 21_192
        fetch(spec(right), 609_326)
        time = 22_096
        fetch(spec(left), 658_870)
        time = 22_999
        source.open(spec(right))
        val cached = if (contiguous) 740_888 + 4 * BLOCK else 740_888
        val priorBytes = network.networkBytes
        verifyBytes(right, cached)
        assertEquals(priorBytes, network.networkBytes)
        val cancelled = HttpDataSource.HttpDataSourceException.createForIOException(
            InterruptedIOException(), spec(right + cached), HttpDataSource.HttpDataSourceException.TYPE_OPEN,
        )
        network.failure = cancelled
        try {
            assertSame(cancelled, assertThrows(IOException::class.java) { source.read(ByteArray(1), 0, 1) })
            assertEquals(right + cached, network.requests.last().position)
        } finally {
            source.close()
            network.failure = null
        }
        val start = network.networkBytes
        val requests = network.requests.size
        val perStep = listOf(346_424, 330_256, 676_688, 810_807).mapIndexed { i, bytes ->
            time += 900
            val prior = network.networkBytes
            fetch(spec(if (i % 2 == 0) left else right), bytes)
            network.networkBytes - prior
        }
        println("After cancellation: $perStep total=${network.networkBytes - start} opens=${network.requests.size - requests}")
        assertEquals(listOf(0L, 0L, 17_818L, if (contiguous) 0L else 69_919L), perStep)
        assertEquals(network.requests.size, network.closes)
    }

    @Test fun replaySixRecordedReadBudgetsAcrossTheOutage() {
        // Same absolute byte demands on every build. The final seek was
        // still open on the phone, so it has no invented byte budget here.
        val demands = listOf(
            listOf(2_392_064, 2_382_099, 328_688, 1_079_394, 658_825, 946_187, 602_571, 679_498, 810_990, 810_807, 945_166),
            listOf(2_392_064, 2_367_295, 348_256, 1_021_058, 684_128, 946_187, 628_330, 679_498, 676_688, 810_807, 945_166),
            listOf(2_375_680, 2_383_679, 348_256, 1_036_202, 684_128, 946_187, 557_081, 679_498, 676_688, 844_779, 945_166),
            listOf(2_392_064, 2_382_099, 328_688, 1_009_222, 675_406, 946_187, 613_779, 740_888, 753_970, 810_807, 984_768),
            listOf(2_392_064, 2_382_099, 328_688, 946_187, 658_825, 946_187, 582_861, 679_498, 810_990, 810_807, 945_166),
            listOf(2_408_448, 2_365_715, 328_688, 946_187, 658_825, 946_187, 582_861, 679_498, 810_990, 810_807, 945_166),
        )
        val targets = listOf(8_451_055L, 11_656_797L, 8_451_055L, 11_656_797L,
            8_858_268L, 12_056_693L, 8_858_268L, 12_056_693L, 8_858_268L)
        var total = 0L
        for ((trial, sizes) in demands.withIndex()) {
            version++
            val start = 9_651_853L
            time = 6_000
            source.open(spec(start))
            verifyBytes(start, BLOCK * 24)
            time = 9_500
            verifyBytes(start + BLOCK * 24, sizes[0] - BLOCK * 24)
            source.close()
            time = 13_500
            fetch(spec(start + sizes[0]), sizes[1])
            val prior = network.requests.size
            val bytes = targets.mapIndexed { i, at ->
                time = 18_500L + 900 * i
                val old = network.networkBytes
                fetch(spec(at), sizes[2 + i])
                network.networkBytes - old
            }
            println("Replay ${trial + 1}: $bytes opens=${network.requests.size - prior}")
            assertEquals(0L, bytes[1])
            assertEquals(0L, bytes[5])
            assertEquals(0L, bytes[7])
            assertEquals(5, network.requests.size - prior)
            total += bytes.sum()
        }
        assertEquals(8_153_876L, total)
    }

    @Test fun retrySlidesContiguousSlotsTogetherAndOnlyAsBytesArrive() {
        val start = 1_000L
        val cut = start + 36 * BLOCK
        fetch(spec(start), 36 * BLOCK)
        // The first byte above the cap rotates exactly one block. Continue
        // with unaligned reads to exercise partially filled recycled blocks.
        source.open(spec(cut))
        verifyBytes(cut, 12 * BLOCK + 1)
        verifyBytes(cut + 12 * BLOCK + 1, BLOCK - 8)
        source.close()
        fetch(spec(start + BLOCK), 48 * BLOCK - 7)
        assertEquals(2, network.requests.size)
        fetch(spec(start + BLOCK - 1), 1)
        assertEquals(3, network.requests.size)
    }

    @Test fun retryKeepsHistoryBeforeTheCutAndDoesNotMoveUnrelatedSlots() {
        val start = 100L
        val cut = start + 33 * BLOCK
        fetch(spec(start), 33 * BLOCK)
        fetch(spec(cut), 40 * BLOCK)
        // Only one block can be recycled without sacrificing the last
        // eight blocks of history in the second slot.
        fetch(spec(start + BLOCK), 48 * BLOCK)
        assertEquals(2, network.requests.size)
        fetch(spec(start + 49 * BLOCK))
        assertEquals(3, network.requests.size)
        version++
        val far = 10_000_000L
        fetch(spec(start), 24 * BLOCK)
        fetch(spec(far), 16 * BLOCK)
        fetch(spec(far + 16 * BLOCK), 24 * BLOCK)
        fetch(spec(start), 24 * BLOCK)
        fetch(spec(far), 24 * BLOCK)
        assertEquals(6, network.requests.size)
    }

    @Test fun fullIntervalRetainsTheNewSuffixForTheNextReturn() {
        // Pairs 1 and 2. A full 1.5 MiB range, then repeated 60 s seeks.
        fetch(spec(11_224_717), 24 * BLOCK)
        fetch(spec(8_858_268), 810_990)
        val right = spec(12_056_693)
        val start = network.networkBytes
        fetch(right, 810_807)
        assertEquals(69_919L, network.networkBytes - start)
        assertEquals(12_797_581L, network.requests.last().position)
        fetch(spec(8_858_268), 810_990)
        val prior = network.networkBytes
        fetch(right, 810_807)
        println("Full interval duplicate bytes=${network.networkBytes - prior}")
        assertEquals(0L, network.networkBytes - prior)
    }

    @Test fun cancellationCannotRenewOrPreserveChangedIdentityAndTimeoutStillClears() {
        val request = spec()
        fetch(request)
        time = 11_999
        network.failure = InterruptedIOException()
        assertThrows(InterruptedIOException::class.java) { fetch(request.subrange(4)) }
        network.failure = null
        fetch(request)
        assertEquals(2, network.requests.size)
        time = 12_000
        fetch(request)
        assertEquals(3, network.requests.size)
        network.failure = InterruptedIOException()
        assertThrows(InterruptedIOException::class.java) { fetch(request.subrange(4)) }
        version++
        network.failure = null
        fetch(request)
        assertEquals(5, network.requests.size)
        network.failure = java.net.SocketTimeoutException()
        assertThrows(IOException::class.java) { fetch(request.subrange(4)) }
        network.failure = null
        fetch(request)
        assertEquals(7, network.requests.size)
    }

    @Test fun recyclingMovesOnlyWholeUnusedBlocksAndKeepsTheOriginalExpiry() {
        val capacity = BLOCK * 24
        val anchor = 17L
        val other = 5_000_000L
        fetch(spec(anchor), capacity)
        fetch(spec(other))
        time = 10_000
        // Reading past capacity may only retire the first complete block.
        val target = anchor + BLOCK + 73
        fetch(spec(target), capacity + BLOCK)
        assertEquals(3, network.requests.size)
        assertEquals(anchor + capacity, network.requests.last().position)
        fetch(spec(anchor + BLOCK), capacity)
        fetch(spec(other))
        assertEquals(3, network.requests.size)
        time = 21_000
        fetch(spec(target), capacity)
        assertEquals(anchor + BLOCK + capacity, network.requests.last().position)
        time = 23_999
        fetch(spec(target))
        assertEquals(4, network.requests.size)
        time = 24_000
        fetch(spec(target))
        assertEquals(5, network.requests.size)
    }

    @Test fun failedRetryDoesNotRenewAndRevalidationHasAnAbsoluteAgeLimit() {
        fetch(spec(17))
        time = 11_990
        network.status = 503
        assertThrows(IOException::class.java) { fetch(spec(21)) }
        network.status = 0
        time = 12_000
        fetch(spec(17))
        assertEquals(3, network.requests.size)
        time = 22_000
        fetch(spec(21))
        time = 32_000
        fetch(spec(25))
        time = 35_999
        fetch(spec(17))
        assertEquals(5, network.requests.size)
        time = 36_000
        fetch(spec(17))
        assertEquals(6, network.requests.size)
    }

    @Test fun rejectedOrReplacedSuffixNeverSuppliesBytesAndInvalidatesPrefix() {
        val oldSize = network.size
        for ((i, cause) in listOf("modified", "size", "precondition", "no-store").withIndex()) {
            network.extra = emptyMap()
            network.size = oldSize
            val request = spec(17L + 100L * i)
            fetch(request)
            source.open(request)
            verifyBytes(request.position, 4)
            when (cause) {
                "modified" -> network.extra = mapOf("last-modified" to listOf("Thu, 22 Oct 2015 07:28:00 GMT"))
                "size" -> network.size++
                "precondition" -> network.reject = true
                "no-store" -> network.extra = mapOf("Cache-Control" to listOf("no-store"))
            }
            val untouched = byteArrayOf(42)
            assertThrows(IOException::class.java) { source.read(untouched, 0, 1) }
            assertArrayEquals(byteArrayOf(42), untouched)
            source.close()
            network.reject = false
            val before = network.requests.size
            fetch(request)
            assertEquals(cause, before + 1, network.requests.size)
        }
    }

    @Test fun replayAtEndOfLargeFileHonorsZeroLengthReadsAndEof() {
        val last = spec(network.size - 4)
        fetch(last)
        assertEquals(4L, source.open(last))
        verifyBytes(last.position, 4)
        assertEquals(0, source.read(ByteArray(0), 0, 0))
        assertEquals(C.RESULT_END_OF_INPUT, source.read(ByteArray(1), 0, 1))
        source.close()
        assertEquals(1, network.requests.size)
    }
}
