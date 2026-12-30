package com.juziss.localmediahub.ui.screen

import android.net.Uri
import android.os.SystemClock
import androidx.media3.common.C
import androidx.media3.datasource.DataSource
import androidx.media3.datasource.DataSpec
import androidx.media3.datasource.HttpDataSource
import java.io.IOException
import java.io.InterruptedIOException

// After a validated retry, retain at least a third of a slot before
// the cut. Limit forward movement to two loading checks per continuation.
private const val RETRY_HISTORY = SEEK_RANGE_BYTES / 3
private const val RETRY_ADVANCE = 2 * DIRECT_LOAD_CHECK_BYTES

/**
 * One progressive MediaPeriod reopens the same DataSource on seeks. Keep the
 * two recent range prefixes (at most 3 MiB), including bytes delivered
 * before cancellation. One long range can use the spare slot until a new
 * seek replaces the older half. No shared cache, read-ahead task or disk IO.
 * A read beyond a replayed prefix opens the suffix only when requested.
 */
internal class SeekRangeDataSource(
    private val upstream: DataSource,
    private val mediaVersion: () -> Long,
    private val now: () -> Long = SystemClock::elapsedRealtime,
) : DataSource by upstream {
    private val network = upstream as? SeekNetwork
    private val gestures = network?.gestures
    private var replayWindow: Any? = null
    private val recent = ArrayList<SeekRangePrefix>(2)
    private var generation = -1L
    private var active: SeekRangePrefix? = null
    private var keepFrom = 0L
    private var retryHead: SeekRangePrefix? = null
    private var position = 0L
    private var fetching = false
    private var headers: Map<String, List<String>>? = null

    override fun getUri(): Uri? = if (fetching) upstream.uri else active?.spec?.uri
    override fun getResponseHeaders() = headers ?: if (fetching) upstream.responseHeaders else emptyMap()

    override fun open(dataSpec: DataSpec): Long {
        gestures?.hitWindow = null
        replayWindow = null
        val cold = gestures?.takeColdSeek() == true
        val version = mediaVersion()
        val eligible = dataSpec.canReplay()
        if (version != generation || !eligible) recent.clear()
        generation = version
        keepFrom = 0L
        retryHead = null
        position = dataSpec.position
        if (!eligible) return start(dataSpec)

        val time = now()
        recent.removeAll { it.expired(time) || !it.spec.sameMedia(dataSpec) }
        val hit = recent.lastOrNull { it.covers(position) }
        if (hit != null) {
            // A short backward seek can overlap a longer, older range.
            val best = recent.first().takeIf { it.end > hit.end && it.covers(position) } ?: hit
            keepFrom = position
            activate(best)
            replayWindow = gestures?.replayWindow
            headers = mapOf(
                "Content-Range" to listOf("bytes $position-${best.length - 1}/${best.length}"),
                "Content-Length" to listOf((best.length - position).toString()),
                "Last-Modified" to listOf(best.modified),
            )
            return best.length - position
        }

        // Reopening exactly at the cut is a conditional continuation too.
        val previous = recent.lastOrNull { it.count > 0 && it.end == position }
        if (previous != null) {
            val length = resume(dataSpec, previous)
            if (previous.count == SEEK_RANGE_BYTES) {
                addPrefix(dataSpec, previous.modified, previous.length)
            } else {
                activate(previous)
                // Only slide a contiguous pair as verified overflow arrives.
                val head = recent.first()
                if (head.count == SEEK_RANGE_BYTES && head.end == previous.spec.position &&
                    head.created <= previous.created && previous.count > RETRY_HISTORY
                ) {
                    retryHead = head
                    keepFrom = minOf(position - RETRY_HISTORY, previous.spec.position + RETRY_ADVANCE)
                }
            }
            return length
        }

        // A first reverse jump well outside both known intervals can overlap
        // the first two reads. Do not split hits, continuations or retries.
        if (cold && recent.isNotEmpty() && recent.all {
                it.count > 0 && it.spec.position - position >= 512 * 1024L
            }) {
            val known = recent.last()
            network?.prepareColdSeek(ColdSeek(position, known.length, known.modified) { mediaVersion() == version })
        }
        val length = start(dataSpec)
        val total = if (length > 0 && position <= Long.MAX_VALUE - length) position + length else -1L
        val modified = if (total > 0) validatedModified(dataSpec, total) else null
        if (modified == null) {
            recent.clear()
        } else {
            recent.removeAll { it.length != total || it.modified != modified }
            addPrefix(dataSpec, modified, total)
        }
        return length
    }

    private fun activate(prefix: SeekRangePrefix) {
        recent.remove(prefix)
        recent.add(prefix)
        active = prefix
    }

    private fun addPrefix(spec: DataSpec, modified: String, total: Long) {
        // Transfer storage only after the resource and generation match.
        val evicted = if (recent.size == 2) recent.removeAt(0) else null
        active = SeekRangePrefix(spec, modified, total, now(), evicted).also(recent::add)
    }

    private fun start(spec: DataSpec): Long {
        headers = null
        fetching = true
        return try {
            upstream.open(spec)
        } catch (failure: IOException) {
            // Media3 may interrupt an old suffix open when a new seek arrives.
            // Propagate cancellation without losing either verified interval.
            // Do not refresh its TTL or treat a timeout as a cancelled open.
            val keep = when (failure) {
                is HttpDataSource.InvalidResponseCodeException -> failure.responseCode == 503
                is HttpDataSource.HttpDataSourceException ->
                    failure.type == HttpDataSource.HttpDataSourceException.TYPE_OPEN &&
                        failure.cause?.javaClass == InterruptedIOException::class.java
                else -> failure.javaClass == InterruptedIOException::class.java
            }
            if (!keep || mediaVersion() != generation) recent.clear()
            throw failure
        }
    }

    private fun resume(spec: DataSpec, prefix: SeekRangePrefix): Long {
        val next = spec.withAdditionalHeaders(mapOf("If-Unmodified-Since" to prefix.modified))
        val remaining = start(next)
        if (remaining != prefix.length - position ||
            validatedModified(next, prefix.length) != prefix.modified
        ) {
            recent.clear()
            close()
            throw IOException("Media range changed during seek")
        }
        // Both slots are for the same resource. Only conditional success can
        // renew them, and revalidate never resurrects an expired interval.
        val time = now()
        recent.forEach { it.revalidate(time) }
        return remaining
    }

    private fun validatedModified(spec: DataSpec, total: Long): String? {
        if (mediaVersion() != generation || upstream.uri != spec.uri ||
            (upstream is HttpDataSource && upstream.responseCode != 206)
        ) return null
        // Media3's OkHttpDataSource builds a fresh multimap on each call.
        val snapshot = upstream.responseHeaders
        headers = snapshot
        var modified: String? = null
        var hasRange = false
        for ((key, values) in snapshot) {
            when {
                key.equals("Last-Modified", true) -> {
                    if (modified != null) return null
                    modified = values.singleOrNull()?.takeIf { it.isNotBlank() } ?: return null
                }
                key.equals("Content-Range", true) -> {
                    if (hasRange || values.singleOrNull() != "bytes ${spec.position}-${total - 1}/$total") return null
                    hasRange = true
                }
                key.equals("Content-Encoding", true) -> return null
                key.equals("Cache-Control", true) && values.any {
                    it.contains("no-store", true) || it.contains("no-cache", true)
                } -> return null
            }
        }
        return if (hasRange) modified else null
    }

    override fun read(buffer: ByteArray, offset: Int, length: Int): Int {
        if (length == 0) return 0
        val prefix = active ?: return upstream.read(buffer, offset, length)
        if (!fetching) {
            if (Thread.currentThread().isInterrupted) throw InterruptedIOException("seek cancelled")
            if (mediaVersion() != generation) {
                recent.clear()
                throw IOException("Media session changed during seek")
            }
            if (position == prefix.length) return C.RESULT_END_OF_INPUT
            val index = position - prefix.spec.position
            if (index < prefix.count) {
                val n = prefix.read(position, buffer, offset, length)
                position += n
                if (replayWindow != null) {
                    gestures?.hitWindow = replayWindow
                    replayWindow = null
                }
                return n
            }
            // Cross an overlap or an exact boundary, never a gap. covers()
            // requires a strictly later end, so each handoff makes progress.
            val next = recent.firstOrNull { it !== prefix && it.covers(position) && !it.expired(now()) }
            if (next != null) {
                keepFrom = next.spec.position
                active = next
                return read(buffer, offset, length)
            }
            // Never join bytes from a replacement file to an old GOP.
            resume(prefix.spec.subrange(index), prefix)
        }
        val n = upstream.read(buffer, offset, length)
        if (n > 0) {
            if (position == prefix.end) {
                // Preserve the existing spare-slot path when only one range
                // is live. Never slide an unrelated interval or bridge a gap.
                val retain = if (recent.size == 2) keepFrom else prefix.spec.position
                prefix.append(buffer, offset, n, retain, retryHead)
            }
            position += n
            // Fill a spare slot once, never churn allocations on a long stream
            // and never evict a second active seek target for read-ahead.
            if (recent.size == 1 && position > prefix.end && prefix.count == SEEK_RANGE_BYTES) {
                val tail = SeekRangePrefix(prefix.spec.subrange(SEEK_RANGE_BYTES.toLong()), prefix.modified, prefix.length, now())
                val excess = (position - prefix.end).toInt()
                tail.append(buffer, offset + n - excess, excess)
                recent.add(tail)
                active = tail
            }
        }
        return n
    }

    override fun close() {
        gestures?.hitWindow = null
        replayWindow = null
        active = null
        retryHead = null
        headers = null
        if (fetching) {
            fetching = false
            upstream.close()
        }
    }
}

private fun DataSpec.canReplay(): Boolean =
    isOpenDirectRange() && httpBody == null && !isFlagSet(DataSpec.FLAG_ALLOW_GZIP) &&
        httpRequestHeaders.keys.all { it.equals("Icy-MetaData", ignoreCase = true) }

private fun DataSpec.sameMedia(other: DataSpec) =
    uri == other.uri && uriPositionOffset == other.uriPositionOffset && key == other.key &&
        flags == other.flags && httpRequestHeaders == other.httpRequestHeaders
