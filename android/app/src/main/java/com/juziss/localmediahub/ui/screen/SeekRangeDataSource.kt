package com.juziss.localmediahub.ui.screen

import android.net.Uri
import android.os.SystemClock
import androidx.media3.common.C
import androidx.media3.datasource.DataSource
import androidx.media3.datasource.DataSpec
import androidx.media3.datasource.HttpDataSource
import java.io.IOException
import java.io.InterruptedIOException

private const val BLOCK_SIZE = 64 * 1024
private const val PREFIX_LIMIT = 24 * BLOCK_SIZE
// After a validated retry, retain at least a third of a slot before
// the cut. Limit forward movement to two loading checks per continuation.
private const val RETRY_HISTORY = PREFIX_LIMIT / 3
private const val RETRY_ADVANCE = 2 * DIRECT_LOAD_CHECK_BYTES
private const val RETENTION_MS = 12_000L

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
    private class Prefix(var spec: DataSpec, val modified: String, val length: Long, val created: Long) {
        private val blocks = ArrayList<ByteArray>()
        private var validatedAt = created
        // Replaying bytes must never keep them alive indefinitely. Even with
        // a matching (second-resolution) server timestamp, cap age at 24 s.
        fun expired(time: Long) = time - validatedAt >= RETENTION_MS || time - created >= 2 * RETENTION_MS

        fun revalidate(time: Long) {
            if (!expired(time)) validatedAt = time
        }

        var count = 0
            private set

        val end: Long get() = spec.position + count

        // Slide two contiguous full slots as one window. A block moving
        // into the older slot inherits its earlier expiry, never a new TTL.
        private fun rotate(first: ByteArray): ByteArray {
            spec = spec.subrange(BLOCK_SIZE.toLong())
            val old = blocks.removeAt(0)
            blocks.add(first)
            return old
        }

        fun append(
            buffer: ByteArray, offset: Int, size: Int, keepFrom: Long = spec.position,
            retryHead: Prefix? = null,
        ) {
            var copied = 0
            while (copied < size) {
                // A later seek can start deep inside a full interval. Recycle
                // only whole blocks preceding that seek, only as new verified
                // bytes arrive. Sequential playback cannot move its own start.
                if (count == PREFIX_LIMIT) {
                    if (keepFrom - spec.position < BLOCK_SIZE) break
                    val spare = retryHead?.rotate(blocks.first()) ?: blocks.first()
                    rotate(spare)
                    count -= BLOCK_SIZE
                } else if (count % BLOCK_SIZE == 0) {
                    blocks.add(ByteArray(BLOCK_SIZE))
                }
                val index = count % BLOCK_SIZE
                val n = minOf(size - copied, BLOCK_SIZE - index)
                buffer.copyInto(blocks.last(), index, offset + copied, offset + copied + n)
                count += n
                copied += n
            }
        }

        fun read(position: Long, buffer: ByteArray, offset: Int, size: Int): Int {
            val index = (position - spec.position).toInt()
            val start = index % BLOCK_SIZE
            val n = minOf(size, count - index, BLOCK_SIZE - start)
            blocks[index / BLOCK_SIZE].copyInto(buffer, offset, start, start + n)
            return n
        }
    }

    private val recent = ArrayList<Prefix>(2)
    private var generation = -1L
    private var active: Prefix? = null
    private var keepFrom = 0L
    private var retryHead: Prefix? = null
    private var position = 0L
    private var fetching = false
    private var replayHeaders: Map<String, List<String>> = emptyMap()

    override fun getUri(): Uri? = if (fetching) upstream.uri else active?.spec?.uri
    override fun getResponseHeaders() = if (fetching) upstream.responseHeaders else replayHeaders

    override fun open(dataSpec: DataSpec): Long {
        val version = mediaVersion()
        val eligible = dataSpec.canReplay()
        if (version != generation || !eligible) recent.clear()
        generation = version
        keepFrom = 0L
        retryHead = null
        position = dataSpec.position
        if (eligible) {
            val time = now()
            recent.removeAll { it.expired(time) || !it.spec.sameMedia(dataSpec) }
            val hit = recent.lastOrNull { position - it.spec.position in 0L until it.count.toLong() }
            if (hit != null) {
                keepFrom = position
                recent.remove(hit)
                recent.add(hit)
                active = hit
                replayHeaders = mapOf(
                    "Content-Range" to listOf("bytes $position-${hit.length - 1}/${hit.length}"),
                    "Content-Length" to listOf((hit.length - position).toString()),
                    "Last-Modified" to listOf(hit.modified),
                )
                return hit.length - position
            }
        }
        // Media3 can reopen at the first unread byte after an outage. This
        // needs the same validator as a continuation during replay.
        val previous = recent.lastOrNull { it.count > 0 && it.end == position }
        val length = if (previous == null) start(dataSpec) else resume(dataSpec, previous)
        if (length <= 0 || position > Long.MAX_VALUE - length) {
            recent.clear()
        } else if (eligible) {
            val modified = upstream.header("Last-Modified")
            val total = position + length
            if (modified != null && upstream.validRange(dataSpec, total, modified)) {
                recent.removeAll { it.length != total || it.modified != modified }
                // A retry at the first unread byte continues the same interval.
                // Keep both sides of the cut available to a later demuxer seek.
                if (previous != null && previous.count < PREFIX_LIMIT) {
                    recent.remove(previous)
                    recent.add(previous)
                    active = previous
                    // A validated retry at the unread byte can fill the second
                    // slot well before the next seek. Only slide a contiguous
                    // pair, and only as verified overflow actually arrives.
                    val head = recent.first()
                    if (head.count == PREFIX_LIMIT && head.end == previous.spec.position &&
                        head.created <= previous.created && previous.count > RETRY_HISTORY
                    ) {
                        retryHead = head
                        keepFrom = minOf(position - RETRY_HISTORY, previous.spec.position + RETRY_ADVANCE)
                    }
                } else {
                    if (recent.size == 2) recent.removeAt(0)
                    active = Prefix(dataSpec, modified, total, now()).also(recent::add)
                }
            } else {
                recent.clear()
            }
        }
        return length
    }

    private fun start(spec: DataSpec): Long {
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

    private fun resume(spec: DataSpec, prefix: Prefix): Long {
        val next = spec.withAdditionalHeaders(mapOf("If-Unmodified-Since" to prefix.modified))
        val remaining = start(next)
        if (remaining != prefix.length - position || mediaVersion() != generation ||
            !upstream.validRange(next, prefix.length, prefix.modified)
        ) {
            recent.clear()
            close()
            throw IOException("Media range changed during seek")
        }
        // Only a successful conditional continuation confirms the resource
        // for both recent ranges. No renewal on cache hits or transient 503s.
        val time = now()
        for (entry in recent) {
            if (entry.length == prefix.length && entry.modified == prefix.modified &&
                entry.spec.sameMedia(prefix.spec)
            ) entry.revalidate(time)
        }
        return remaining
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
                return n
            }
            // A single extractor read may straddle the two retained blocks.
            val adjacent = recent.firstOrNull { it !== prefix && it.spec.position == position && it.count > 0 }
            if (adjacent != null) {
                active = adjacent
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
            if (recent.size == 1 && position > prefix.end && prefix.count == PREFIX_LIMIT) {
                val tail = Prefix(prefix.spec.subrange(PREFIX_LIMIT.toLong()), prefix.modified, prefix.length, now())
                val excess = (position - prefix.end).toInt()
                tail.append(buffer, offset + n - excess, excess)
                recent.add(tail)
                active = tail
            }
        }
        return n
    }

    override fun close() {
        active = null
        retryHead = null
        replayHeaders = emptyMap()
        if (fetching) {
            fetching = false
            upstream.close()
        }
    }
}

private fun DataSpec.canReplay(): Boolean =
    httpMethod == DataSpec.HTTP_METHOD_GET && httpBody == null && position > 0 &&
        length == C.LENGTH_UNSET.toLong() && uri.path?.endsWith("/media/stream") == true &&
        uri.getQueryParameter("transcode") != "true" && !isFlagSet(DataSpec.FLAG_ALLOW_GZIP) &&
        httpRequestHeaders.keys.all { it.equals("Icy-MetaData", ignoreCase = true) }

private fun DataSpec.sameMedia(other: DataSpec) =
    uri == other.uri && uriPositionOffset == other.uriPositionOffset && key == other.key &&
        flags == other.flags && httpRequestHeaders == other.httpRequestHeaders

private fun DataSource.header(name: String) =
    responseHeaders.entries.firstOrNull { it.key.equals(name, true) }?.value?.singleOrNull()

private fun DataSource.validRange(spec: DataSpec, total: Long, modified: String): Boolean =
    (this !is HttpDataSource || responseCode == 206) &&
        uri == spec.uri && header("Last-Modified") == modified && modified.isNotBlank() &&
        header("Content-Range") == "bytes ${spec.position}-${total - 1}/$total" &&
        responseHeaders.keys.none { it.equals("Content-Encoding", true) } &&
        responseHeaders.none { (key, values) -> key.equals("Cache-Control", true) &&
            values.any { it.contains("no-store", true) || it.contains("no-cache", true) } }
