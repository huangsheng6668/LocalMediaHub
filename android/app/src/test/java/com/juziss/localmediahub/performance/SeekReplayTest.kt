package com.juziss.localmediahub.performance

import android.net.Uri
import androidx.media3.datasource.DataSource
import androidx.media3.datasource.DataSpec
import androidx.media3.datasource.TransferListener
import com.juziss.localmediahub.ui.component.SeekState
import com.juziss.localmediahub.ui.screen.DIRECT_LOAD_CHECK_BYTES
import com.juziss.localmediahub.ui.screen.DirectTransfer
import com.juziss.localmediahub.ui.screen.SeekLoadControl
import com.juziss.localmediahub.ui.screen.SeekRangeDataSource
import com.juziss.localmediahub.ui.screen.seekTarget
import java.io.InterruptedIOException
import java.util.Arrays
import okhttp3.OkHttpClient
import okhttp3.Request
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

/** Historical inputs only. Device playback and frame times are never simulated as test outcomes. */
@RunWith(RobolectricTestRunner::class)
class SeekReplayTest {
    private val baseline = System.getenv("LMH_SEEK_BASELINE") == "1"
    private fun table(name: String) = checkNotNull(javaClass.getResourceAsStream("/seek/$name.csv"))
        .bufferedReader().use { file -> file.readLines().drop(1).map { line -> line.split(',') } }

    private data class Release(val step: Int, val up: Long?, val base: Long, val expected: Long?, val target: Long)
    private data class Demand(val step: Int, val open: Long, val offset: Int, val length: Int)
    private data class Checkpoint(val offset: Int, val consumed: Int, val ptsUs: Long)
    private val releases = table("gestures").groupBy({ it[0].toInt() }) {
        Release(it[1].toInt(), it[3].toLongOrNull(), it[4].toLong(), it[5].toLongOrNull(), it[6].toLong())
    }
    private val demands = table("reads").groupBy({ it[0].toInt() }) {
        Demand(it[1].toInt(), it[2].toLong(), it[3].toInt(), it[4].toInt())
    }
    private val checkpoints = table("checkpoints").groupBy({ it[0].toLong() }) {
        Checkpoint(it[1].toInt(), it[2].toInt(), it[3].toLong())
    }.toSortedMap()
    private fun points(target: Long) = checkpoints.getValue(checkpoints.keys.last { it <= target })

    @Test fun gesturesAndByteOffsets() {
        assertEquals(128 * 1024, DIRECT_LOAD_CHECK_BYTES)
        assertEquals((1..60).toList(), releases.keys.toList())
        assertEquals((19..60).toList(), demands.keys.toList())
        for ((run, steps) in releases) {
            assertEquals((1..10).toList(), steps.map { it.step })
            for (s in steps) {
                assertEquals(run > 6, s.up != null && s.expected != null)
                val delta = if (s.step % 2 == 0) 16_000L else -16_000L
                val aim = SeekState(false, delta, s.base).seekTarget(84_000L)
                if (s.expected != null) assertTrue(kotlin.math.abs(aim - s.expected) <= 100L)
                assertTrue("run $run step ${s.step}", kotlin.math.abs(aim - s.target) <= 100L)
            }
            val reads = demands[run] ?: continue
            assertEquals((-1..9).toList(), reads.map { it.step })
            for (read in reads.drop(2)) {
                val s = steps[read.step - 1]
                assertEquals(points(s.target).first().offset, read.offset)
                assertTrue(read.open in s.up!! until steps[read.step].up!!)
            }
        }
    }

    private val movie by lazy { ByteArray(16_874_672) { (it * 31 + it / 257 + it / 65537).toByte() } }
    private val scratch = ByteArray(16_384)
    private val url = "http://localhost/api/v1/media/stream?path=movie.mp4"
    private val call by lazy { OkHttpClient().newCall(Request.Builder().url(url).build()) }

    // The unexecuted Call only exposes the same in-flight flag as a long 206.
    // Charge time for delivered bytes, never for a hit. A new release cuts the
    // previous demand even if the headers have not arrived yet.
    private inner class Link : DataSource {
        var timeUs = 0L
        var stopUs = Long.MAX_VALUE
        var delayMs = 0
        var rate = 500 // bytes/ms
        var requests = 0
        var headers = 0
        var bytes = 0
        val policy = SeekLoadControl { timeUs / 1000 }
        val cache = SeekRangeDataSource(this, { 0L }) { timeUs / 1000 }
        private var position = 0
        private var start = 0
        private var active: DirectTransfer.Response? = null
        override fun addTransferListener(listener: TransferListener) {}
        override fun getUri(): Uri = Uri.parse(url)
        override fun getResponseHeaders(): Map<String, List<String>> {
            headers++
            return mapOf("Last-Modified" to listOf("Tue, 14 Nov 2023 22:13:20 GMT"),
                "Content-Range" to listOf("bytes $start-${movie.lastIndex}/${movie.size}"))
        }
        override fun open(dataSpec: DataSpec): Long {
            requests++
            start = dataSpec.position.toInt()
            position = start
            timeUs = minOf(stopUs, timeUs + delayMs * 1000L)
            if (timeUs >= stopUs) throw InterruptedIOException("superseded during open")
            active = policy.transfer.opened(call)
            return (movie.size - start).toLong()
        }
        override fun close() {
            active?.let(policy.transfer::closed)
            active = null
        }
        override fun read(buffer: ByteArray, offset: Int, length: Int): Int {
            val n = if (stopUs == Long.MAX_VALUE) length else minOf(length, ((stopUs - timeUs) * rate / 1000).toInt())
            if (n == 0) return -1
            movie.copyInto(buffer, offset, position, position + n)
            position += n
            bytes += n
            timeUs += (1000L * n + rate - 1) / rate
            return n
        }
        fun begin(offset: Int) {
            val spec = DataSpec.Builder().setUri(url).setPosition(offset.toLong()).build()
            assertEquals((movie.size - offset).toLong(), cache.open(spec))
        }
        fun consume(at: Int, count: Int): Boolean {
            var done = 0
            while (done < count) {
                val n = cache.read(scratch, 0, minOf(scratch.size, count - done))
                if (n == -1) return false
                check(n > 0 && Arrays.equals(scratch, 0, n, movie, at + done, at + done + n))
                done += n
            }
            return true
        }
        fun replay(d: Demand) {
            timeUs = d.open * 1000
            begin(d.offset)
            try {
                check(consume(d.offset, d.length))
            } finally {
                cache.close()
            }
        }
    }

    // Count actual distinct 64 KiB payloads reachable at close. No hooks or
    // counters in the production read loop. Does not measure whole-heap usage.
    private class Blocks {
        private val slots = SeekRangeDataSource::class.java.getDeclaredField("recent").apply { isAccessible = true }
        val seen = hashSetOf<ByteArray>()
        fun observe(cache: SeekRangeDataSource) {
            var count = 0
            for (prefix in slots.get(cache) as List<*>) {
                val field = prefix!!.javaClass.getDeclaredField("blocks").apply { isAccessible = true }
                for (block in field.get(prefix) as Iterable<*>) {
                    check((block as ByteArray).size == 65_536)
                    seen.add(block)
                    count++
                }
            }
            check(count <= 48)
        }
    }

    @Test fun closedReads() {
        var verified = 0L
        var total = 0L
        var requests = 0
        var headers = 0
        var blocks = 0
        val network = LongArray(9)
        for (reads in demands.values) {
            val link = Link()
            val storage = Blocks()
            for (d in reads) {
                val before = link.bytes
                link.replay(d)
                storage.observe(link.cache)
                if (d.step > 0) network[d.step - 1] += (link.bytes - before).toLong()
                verified += d.length
            }
            total += link.bytes
            requests += link.requests
            headers += link.headers
            blocks += storage.seen.size
        }
        reportWorkload("seek-history", "requests" to requests, "headers" to headers, "blocks" to blocks,
            "networkBytes" to total, "verifiedBytes" to verified, "replayBytes" to verified - total,
            "stepNetworkBytes" to network)
        assertEquals(473_780_103L, verified)
        assertTrue(requests <= 285 && total <= 253_766_296L)
        for (step in listOf(2, 4, 6, 8)) assertEquals(0L, network[step - 1])
        if (!baseline) {
            assertEquals(requests, headers)
            assertTrue(blocks <= 42 * 48)
        }
    }

    @Test fun disjointRangesReuseStorage() {
        val link = Link()
        val storage = Blocks()
        repeat(100) { i ->
            link.replay(Demand(i, 1200L * i, 1_000_000 + i % 3 * 3_000_000, 524_288))
            storage.observe(link.cache)
        }
        reportWorkload("seek-churn", "requests" to link.requests, "headers" to link.headers,
            "blocks" to storage.seen.size, "networkBytes" to link.bytes)
        assertEquals(100, link.requests)
        assertEquals(if (baseline) 800 else 16, storage.seen.size)
    }

    @Test fun pacingAcrossActualReleaseWindows() {
        // Do not trade coverage for traffic. Guard the two independently.
        data class Budget(val delay: Int, val rate: Int, val opens: Int, val bytes: Long, val covered: Int, val short: Int)
        for (budget in listOf(
            Budget(300, 250, 210, 31_494_000L, 297, 6),
            Budget(180, 500, 170, 51_286_185L, 336, 0),
            Budget(50, 1250, 89, 51_164_400L, 378, 0),
        )) {
            val (delay, rate) = budget
            val network = LongArray(9)
            val starts = IntArray(9)
            var requests = 0
            var shortAtEnd = 0
            var late = 0
            for ((run, input) in demands) {
                val link = Link()
                // Same initial bytes on each profile. Thereafter the live
                // cache, not the recorded hit ratio, feeds the next seek.
                input.take(2).forEach(link::replay)
                link.delayMs = delay
                link.rate = rate
                for ((s, next) in releases.getValue(run).zipWithNext()) {
                    val index = s.step - 1
                    link.timeUs = s.up!! * 1000
                    link.stopUs = next.up!! * 1000
                    link.policy.onGestureSeek(true)
                    val before = link.bytes
                    val opens = link.requests
                    val points = points(s.target)
                    var consumed = 0
                    var startUs: Long? = null
                    var coverage = 0L
                    try {
                        link.begin(points.first().offset)
                        for (point in points) {
                            if (!link.consume(point.offset + consumed, point.consumed - consumed)) break
                            consumed = point.consumed
                            coverage = point.ptsUs - s.target * 1000
                            if (startUs == null && coverage >= 250_000L && link.timeUs < link.stopUs) {
                                startUs = link.timeUs
                                starts[index]++
                            }
                            // One common drain model on both builds. No device
                            // play times, frame callbacks or simulated decoder.
                            while (link.timeUs < link.stopUs) {
                                val ahead = coverage - (link.timeUs - (startUs ?: link.timeUs))
                                if (!link.policy.deferReadAhead(ahead, 1f)) break
                                check(ahead >= 1_300_000L)
                                link.timeUs = minOf(link.timeUs + 10_000L, link.stopUs)
                            }
                            if (link.timeUs == link.stopUs) break
                        }
                    } catch (cancelled: InterruptedIOException) {
                        if (link.timeUs != link.stopUs) throw cancelled
                    } finally {
                        link.cache.close()
                    }
                    check(link.stopUs - link.timeUs < 10) { "packet fixture exhausted" }
                    if (startUs != null && coverage < link.stopUs - startUs) shortAtEnd++
                    network[index] += (link.bytes - before).toLong()
                    requests += link.requests - opens
                    if (link.requests != opens && link.bytes == before) late++
                }
            }
            reportWorkload("seek-window", "delayMs" to delay, "bytesPerMs" to rate, "requests" to requests,
                "networkBytes" to network.sum(), "stepNetworkBytes" to network, "emptyRequests" to late,
                "covered" to starts.sum(), "stepCovered" to starts, "shortAtEnd" to shortAtEnd)
            assertEquals("empty opens at $rate B/ms", 0, late)
            assertTrue("range budget at $rate B/ms", requests <= budget.opens && network.sum() <= budget.bytes)
            assertTrue("coverage at $rate B/ms", starts.sum() >= budget.covered && shortAtEnd <= budget.short)
            for (step in listOf(2, 4, 6, 8)) {
                assertEquals(0L, network[step - 1])
                assertEquals(42, starts[step - 1])
            }
        }
    }
}
